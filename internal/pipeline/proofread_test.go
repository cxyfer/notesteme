package pipeline

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

type prfLLM struct {
	reqs   []llm.Request
	answer func(n int, req llm.Request) llm.Response
}

func (f *prfLLM) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	f.reqs = append(f.reqs, req)
	if f.answer != nil {
		return f.answer(len(f.reqs), req), nil
	}
	var data struct {
		Cues []llm.ProofreadCue `json:"cues"`
	}
	raw := req.Data[len(llm.DataOpen) : len(req.Data)-len(llm.DataClose)]
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return llm.Response{}, err
	}
	out := make([]map[string]any, len(data.Cues))
	for i, c := range data.Cues {
		out[i] = map[string]any{
			"i":          c.I,
			"reflection": "潤飾語氣與詞彙一致。",
			"text":       strings.ReplaceAll(c.Draft, "提示詞快取", "提示快取") + "（精修）",
		}
	}
	b, _ := json.Marshal(map[string]any{"cues": out})
	return llm.Response{Output: b}, nil
}

func TestProofreadStageEndToEndAndFallbackToDraft(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	r, it := newTrnRig(t, fake, nil, "We use Prompt Caching.", "This makes it much faster.")
	if _, err := r.p.PutGlossary(ctx, "global", "default", []string{"[zh-Hant] Prompt Caching => 提示快取"}); err != nil {
		t.Fatal(err)
	}

	// 1. 先產出初譯（translated）。
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們使用提示詞快取。", "這讓它變得更快了。")

	// 2. 掛上 proofread 假 provider 並執行（先驗證一筆失敗重試用盡退回至 draft）。
	prf := &prfLLM{
		answer: func(_ int, req llm.Request) llm.Response {
			// 第一句符合詞彙表、第二句刻意給空字串（會重試用盡並退回至該句初譯 draft，不可退回英文原文）。
			b := []byte(`{"cues":[{"i":1,"reflection":"使用正確譯名","text":"我們在這裡使用了提示快取。"},{"i":2,"reflection":"空","text":""}]}`)
			return llm.Response{Output: b}
		},
	}
	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return prf }
	r.p.prompts = fakeStagePrompts{kind: StageProofread, body: "校對 {{source_lang}} -> {{target_lang}}。{{glossary}}"}

	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From: StageProofread,
		Overrides: stagesOver(StageProofread, map[string]any{
			"executor": "api", "provider": "anthropic", "model": "m", "reflect": true,
		}),
	}); err != nil {
		t.Fatal(err)
	}
	r.run()

	st := latestStage(t, r, it.ID, StageProofread)
	if st.Status != store.StatusDone {
		t.Fatalf("proofread stage = %+v", st)
	}
	// 第一句採潤飾結果、第二句退回「初譯」而非英文原文。
	tr, err := r.p.Cues(ctx, it.ID, CuesQuery{Lang: "zh-Hant-TW", Variant: string(subtitle.VariantProofread), ToMS: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := cueTexts(tr); !slices.Equal(got, []string{"我們在這裡使用了提示快取。", "這讓它變得更快了。"}) {
		t.Errorf("校對與退回初譯結果不符：%q", got)
	}
	if tr.Cues[0].Reflection != "使用正確譯名" || tr.Cues[1].Reflection != "" {
		t.Errorf("校對反思保留不符預期：got[0]=%q, got[1]=%q", tr.Cues[0].Reflection, tr.Cues[1].Reflection)
	}

	// 3. 若改為全部成功並再從 proofread 重跑，應命中目標快取不重複呼叫 LLM。
	prf.reqs = nil
	prf.answer = nil
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From: StageProofread,
		Overrides: stagesOver(StageProofread, map[string]any{
			"executor": "api", "provider": "anthropic", "model": "m", "reflect": true,
		}),
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if len(prf.reqs) != 1 {
		t.Fatalf("第一次重跑應發 1 個請求：%d", len(prf.reqs))
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From: StageProofread,
		Overrides: stagesOver(StageProofread, map[string]any{
			"executor": "api", "provider": "anthropic", "model": "m", "reflect": true,
		}),
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if len(prf.reqs) != 1 {
		t.Fatalf("第二次同設定重跑應命中快取，預期請求數仍為 1，實際 %d", len(prf.reqs))
	}

	// 4. 關掉 proofread 重跑時，應撤下舊 VariantProofread 讓 PickVariant 回到 translated。
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From:      StageProofread,
		Overrides: stagesOver(StageProofread, map[string]any{"executor": "off"}),
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	arts, err := r.st.Read().CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range arts {
		if a.Variant == string(subtitle.VariantProofread) {
			t.Errorf("proofread 停用後應撤下現行 VariantProofread：%v", a)
		}
	}
}

type fakeStagePrompts struct {
	kind, body string
}

func (f fakeStagePrompts) ResolvePrompt(_ context.Context, ref string) (ResolvedPrompt, error) {
	id, _ := splitPromptRef(ref)
	return ResolvedPrompt{ID: id, Kind: f.kind, Version: 1, SHA256: "sha-" + f.kind, Body: f.body}, nil
}

func TestReflectOutputCacheKeyInvalidation(t *testing.T) {
	ctx := context.Background()
	r, it := newTrnRig(t, &trnLLM{}, nil, "We use Prompt Caching.")
	seedVariant(t, r, it, subtitle.VariantNormalized, "en", "We use Prompt Caching.")
	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return &trnReflectiveClient{} }
	r.p.prompts = fakeStagePrompts{kind: StageTranslate, body: "譯 {{source_lang}} -> {{target_lang}}"}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From: StageTranslate,
		Overrides: map[string]any{
			"language": map[string]any{"targets": []string{"zh-Hant-TW"}},
			"stages": map[string]any{
				"segment":   map[string]any{"executor": "off"},
				"correct":   map[string]any{"executor": "off"},
				"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "reflect": true},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	trnRun := latestStage(t, r, it.ID, StageTranslate)
	trnSnap, err := r.st.Read().Snapshot(ctx, trnRun.ConfigSnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	trnEff, err := ParseEffective(trnSnap)
	if err != nil {
		t.Fatal(err)
	}
	tb, err := r.p.trnPrepare(ctx, it, trnEff, "")
	if err != nil {
		t.Fatal(err)
	}
	tj, err := r.p.trnJobFor(ctx, tb, trnTarget{Lang: "zh-Hant-TW", Kind: TargetTranslate})
	if err != nil {
		t.Fatal(err)
	}
	legacyTrnSHA := paramsSHA(map[string]any{
		"chunk": tb.settings.Chunk, "glossary": "", "stage": tb.extras, "target": "zh-Hant-TW", "mode": llm.ModeTranslate,
		"reflect": true, "ratio": tb.ratio, "similarity": tj.opts.MinSimilarity, "max_group": llm.MaxGroupCues,
	})
	if tj.paramsSHA == legacyTrnSHA {
		t.Errorf("translate reflect=true 的 paramsSHA 必須區分過去捨棄 reflection 的快取鍵：%s", tj.paramsSHA)
	}

	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return &prfLLM{} }
	r.p.prompts = fakeStagePrompts{kind: StageProofread, body: "校 {{source_lang}} -> {{target_lang}}"}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{
		From:      StageProofread,
		Overrides: stagesOver(StageProofread, map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "reflect": true}),
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	prfRun := latestStage(t, r, it.ID, StageProofread)
	prfSnap, err := r.st.Read().Snapshot(ctx, prfRun.ConfigSnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	prfEff, err := ParseEffective(prfSnap)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := r.p.prfPrepare(ctx, it, prfEff, "")
	if err != nil {
		t.Fatal(err)
	}
	tgs := r.p.prfTargets(ctx, pb)
	if len(tgs) != 1 {
		t.Fatalf("prfTargets = %+v", tgs)
	}
	pj, err := r.p.prfJobFor(ctx, pb, tgs[0])
	if err != nil {
		t.Fatal(err)
	}
	legacyPrfSHA := paramsSHA(map[string]any{
		"chunk": pb.settings.Chunk, "glossary": "", "stage": pb.extras, "target": tgs[0].Lang,
		"reflect": true, "include_non_llm": pb.includeNonLLM, "min_similarity": pb.minSimilarity,
		"ratio": pb.ratio, "draft_sha": tgs[0].DraftSHA,
	})
	if pj.paramsSHA == legacyPrfSHA {
		t.Errorf("proofread reflect=true 的 paramsSHA 必須區分過去捨棄 reflection 的快取鍵：%s", pj.paramsSHA)
	}
}
