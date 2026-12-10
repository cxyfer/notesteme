package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/store"
)

func TestPolicyErrorKind(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want PolicyKind
	}{
		{"too_many_redirects", fmt.Errorf("wrap: %w", netguard.ErrTooManyRedirects), PolicyTooManyRedirects},
		{"too_large", fmt.Errorf("wrap: %w", netguard.ErrTooLarge), PolicyResponseTooLarge},
		{"unsupported_scheme", fmt.Errorf("wrap: %w", netguard.ErrUnsupportedScheme), PolicyUnsupportedScheme},
		{"blocked_ip", fmt.Errorf("wrap: %w", netguard.ErrBlockedAddress), PolicyBlockedAddress},
		{"fallback_other", errors.New("other"), PolicyBlockedAddress},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pe := &PolicyError{Msg: "blocked", Err: tc.err}
			if got := pe.Kind(); got != tc.want {
				t.Errorf("Kind() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := asPolicyError(errors.New("plain")); got != nil {
		t.Errorf("非防護錯誤不應回傳 PolicyError：%v", got)
	}
	if got := asPolicyError(fmt.Errorf("fetch: %w", netguard.ErrTooLarge)); got == nil || got.Kind() != PolicyResponseTooLarge {
		t.Errorf("asPolicyError(ErrTooLarge) = %+v", got)
	}
}

func TestStageRunSnapshotRetainedAndUsesProvider(t *testing.T) {
	// pending 且在 until_stage 之後、無活躍任務的步驟不會被派工，不計入 provider 引用。
	if stageRunSnapshotRetained(store.ActiveStageRunSnapshot{
		Stage: StageNote, Status: store.StatusPending, HasActiveTask: false, UntilStage: StageTranscript,
	}) {
		t.Error("until_stage 之後且無活躍任務的 pending 步驟應略過")
	}
	// 有活躍任務或位於 until_stage 之內的步驟必須保留。
	if !stageRunSnapshotRetained(store.ActiveStageRunSnapshot{
		Stage: StageNote, Status: store.StatusPending, HasActiveTask: true, UntilStage: StageTranscript,
	}) {
		t.Error("有活躍任務的步驟應保留")
	}
	if !stageRunSnapshotRetained(store.ActiveStageRunSnapshot{
		Stage: StageTranscript, Status: store.StatusPending, HasActiveTask: false, UntilStage: StageTranscript,
	}) {
		t.Error("位於 until_stage 之內的步驟應保留")
	}

	eff, err := BuildEffective(map[string]any{
		"language": map[string]any{"fallback": []any{"groq"}},
		"agent":    map[string]any{"enabled": true, "on_timeout": "api"},
		"stages": map[string]any{
			StageCorrect:   map[string]any{"executor": ExecutorAPI, "provider": "anthropic"},
			StageTranslate: map[string]any{"executor": ExecutorAgent, "provider": "openai", "model": "gpt-4o-mini"},
			StageProofread: map[string]any{"executor": ExecutorAgent, "provider": "openai", "model": ""},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stageUsesProviderInEffective(eff, StageTranscript, "asr", "groq") {
		t.Error("transcript 應偵測 ASR fallback")
	}
	if stageUsesProviderInEffective(eff, StageNote, "asr", "groq") {
		t.Error("非 transcript 步驟不應計入 ASR fallback")
	}
	if !stageUsesProviderInEffective(eff, StageCorrect, "llm", "anthropic") {
		t.Error("api 執行器應計入 LLM provider")
	}
	if !stageUsesProviderInEffective(eff, StageTranslate, "llm", "openai") {
		t.Error("可轉 API（具備 model）的 agent 執行器應計入 LLM provider")
	}
	if stageUsesProviderInEffective(eff, StageProofread, "llm", "openai") {
		t.Error("未設定 model 的 agent 執行器不可轉 API，不應計入 LLM provider")
	}
	if stageUsesProviderInEffective(eff, StageMetadata, "llm", "anthropic") {
		t.Error("非 LLM 步驟不應計入 LLM provider")
	}
	if layerUsesProvider(nil, "llm", "anthropic") {
		t.Error("空層不應命中")
	}
}

func TestProviderUsersInAcrossLayers(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()

	// 設定 Global、Profile、Channel 與 Item 四層引用。
	w := r.st.Write()
	if err := w.SetSetting(ctx, settingKey("language"), `{"fallback":["groq"]}`); err != nil {
		t.Fatal(err)
	}
	if err := w.SetSetting(ctx, settingKey("stages"), `{"correct":{"provider":"anthropic"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.CreateProfile(ctx, "custom", `{"stages":{"note":{"executor":"api","provider":"anthropic"}}}`, "sha1"); err != nil {
		t.Fatal(err)
	}
	chID, err := w.UpsertChannel(ctx, store.Channel{Platform: "youtube", ExternalID: "UCprov", Title: "Prov"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SetChannelOverrides(ctx, chID, `{"stages":{"translate":{"executor":"api","provider":"anthropic"}}}`); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.Ingest(ctx, IngestRequest{
		URL:       watch,
		Overrides: map[string]any{"stages": map[string]any{"correct": map[string]any{"executor": ExecutorAPI, "provider": "anthropic"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	it := res[0].Item

	users, err := r.p.ProviderUsersIn(ctx, r.st.Read(), "llm", "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"settings", "profile:custom", "channel:youtube:UCprov", "item:yt:" + it.ExternalID} {
		if !slices.Contains(users, want) {
			t.Errorf("ProviderUsersIn(llm, anthropic) = %v, 缺少 %q", users, want)
		}
	}

	asrUsers, err := r.p.ProviderUsersIn(ctx, r.st.Read(), "asr", "groq")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(asrUsers, "settings") {
		t.Errorf("ProviderUsersIn(asr, groq) = %v, 缺少 settings", asrUsers)
	}
}

func TestValidateLLMTypeChangeIn(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()

	// 未跨越 gemini 邊界的型別變更應直接放行。
	if err := r.p.ValidateLLMTypeChangeIn(ctx, r.st.Read(), "anthropic", llm.TypeAnthropic, llm.TypeOpenAI); err != nil {
		t.Fatalf("非 gemini 邊界變更不應失敗：%v", err)
	}

	// 建立一個使用 custom-llm 跑 correct（非 gemini note）的 profile，改為 gemini 應被拒絕。
	w := r.st.Write()
	if _, err := w.CreateProfile(ctx, "p-cor", `{"stages":{"correct":{"executor":"api","provider":"custom-llm"}}}`, "sha-cor"); err != nil {
		t.Fatal(err)
	}
	var inv *InvalidError
	err := r.p.ValidateLLMTypeChangeIn(ctx, r.st.Read(), "custom-llm", llm.TypeOpenAI, llm.TypeGemini)
	if !errors.As(err, &inv) || len(inv.Fields) == 0 || inv.Fields[0].Path != "type" {
		t.Fatalf("非 note 步驟切到 gemini 應回 type 欄位錯誤，實際：%v", err)
	}

	// 建立一個在 channel 覆寫以 engine: gemini 呼叫 note 的設定，把 gem-llm 切離 gemini 應被拒絕。
	chID, err := w.UpsertChannel(ctx, store.Channel{Platform: "youtube", ExternalID: "UCgem", Title: "Gem"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SetChannelOverrides(ctx, chID, `{"stages":{"note":{"executor":"api","engine":"gemini","provider":"gem-llm"}}}`); err != nil {
		t.Fatal(err)
	}
	inv = nil
	err = r.p.ValidateLLMTypeChangeIn(ctx, r.st.Read(), "gem-llm", llm.TypeGemini, llm.TypeOpenAI)
	if !errors.As(err, &inv) || len(inv.Fields) == 0 || inv.Fields[0].Path != "type" {
		t.Fatalf("gemini note provider 切離 gemini 應回 type 欄位錯誤，實際：%v", err)
	}

	// 無任何地方引用的 provider 自由切換應通過。
	if err := r.p.ValidateLLMTypeChangeIn(ctx, r.st.Read(), "unused-llm", llm.TypeOpenAI, llm.TypeGemini); err != nil {
		t.Fatalf("未使用的 provider 應允許切換：%v", err)
	}
}

func TestEffectiveStageProvidersAndArtifactVersions(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()

	res, err := r.p.Ingest(ctx, IngestRequest{
		URL:       watch,
		Overrides: map[string]any{"stages": map[string]any{"correct": map[string]any{"executor": ExecutorAPI, "provider": "openai", "model": "gpt-4o-mini"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	it := res[0].Item

	effRes, err := r.p.EffectiveStageProviders(ctx, it.ID, "")
	if err != nil {
		t.Fatalf("EffectiveStageProviders: %v", err)
	}
	if effRes.Profile != BuiltinProfileName {
		t.Errorf("Profile = %q, want %q", effRes.Profile, BuiltinProfileName)
	}
	if got := effRes.Stages[StageCorrect]; got.Provider != "openai" || got.Model != "gpt-4o-mini" {
		t.Errorf("correct stage = %+v", got)
	}

	if _, err := r.p.EffectiveStageProviders(ctx, it.ID, "no-such-profile"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("指定不存在 profile 應回 ErrProfileNotFound，實際：%v", err)
	}
	if _, err := r.p.EffectiveStageProviders(ctx, "missing-item", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("不存在影音應回 store.ErrNotFound，實際：%v", err)
	}

	// 寫入兩版筆記產出（v1 被 v2 取代），驗證 ItemArtifacts、ArtifactWithItem 與 NoteVersion。
	writeNote := func(id, md string) store.Artifact {
		t.Helper()
		raw, _ := json.Marshal(noteDoc{Markdown: md})
		rel := filepath.ToSlash(filepath.Join("artifacts", it.ID, id+".json"))
		abs := filepath.Join(r.p.dataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		a, err := r.st.Write().InsertArtifact(ctx, store.NewArtifact{
			ID:         id,
			ItemID:     it.ID,
			Kind:       "note",
			Variant:    "default",
			Lang:       "zh-Hant",
			Format:     "json",
			Path:       rel,
			SHA256:     sha256Hex(raw),
			Size:       int64(len(raw)),
			Provenance: json.RawMessage(`{"stage":"note","executor":"api"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a1 := writeNote("note-v1", "# v1")
	a2 := writeNote("note-v2", "# v2")

	vs, err := r.p.ItemArtifacts(ctx, it.ID)
	if err != nil {
		t.Fatalf("ItemArtifacts: %v", err)
	}
	if len(vs) != 2 || vs[0].ID != a2.ID || !vs[0].Current || vs[1].ID != a1.ID || vs[1].Current {
		t.Fatalf("ItemArtifacts 版本順序或現行標記異常：%+v", vs)
	}

	gotItem, gotArt, err := r.p.ArtifactWithItem(ctx, a2.ID)
	if err != nil || gotItem.ID != it.ID || gotArt.ID != a2.ID {
		t.Fatalf("ArtifactWithItem = (%+v, %+v, %v)", gotItem, gotArt, err)
	}
	if _, _, err := r.p.ArtifactWithItem(ctx, "no-such-artifact"); !errors.Is(err, ErrArtifactNotFound) {
		t.Errorf("不存在產出應回 ErrArtifactNotFound，實際：%v", err)
	}

	md, err := r.p.NoteVersion(ctx, a2)
	if err != nil || md != "# v2" {
		t.Fatalf("NoteVersion = %q, %v", md, err)
	}

	// 竄改磁碟檔案應觸發 SHA-256 損毀偵測並回傳 *CorruptArtifactError。
	if err := os.WriteFile(filepath.Join(r.p.dataDir, filepath.FromSlash(a1.Path)), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	var corrupt *CorruptArtifactError
	if _, err := r.p.NoteVersion(ctx, a1); !errors.As(err, &corrupt) {
		t.Fatalf("竄改後應回傳 *CorruptArtifactError，實際：%v", err)
	}

	// 移進垃圾桶後 ItemArtifacts、ArtifactWithItem 與 EffectiveStageProviders 皆應回 *InTrashError。
	if _, _, err := r.st.Write().TrashItem(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	var inTrash *InTrashError
	if _, err := r.p.ItemArtifacts(ctx, it.ID); !errors.As(err, &inTrash) {
		t.Errorf("垃圾桶影音 ItemArtifacts 應回 *InTrashError，實際：%v", err)
	}
	if _, _, err := r.p.ArtifactWithItem(ctx, a2.ID); !errors.As(err, &inTrash) {
		t.Errorf("垃圾桶影音 ArtifactWithItem 應回 *InTrashError，實際：%v", err)
	}
	if _, err := r.p.EffectiveStageProviders(ctx, it.ID, ""); !errors.As(err, &inTrash) {
		t.Errorf("垃圾桶影音 EffectiveStageProviders 應回 *InTrashError，實際：%v", err)
	}
}
