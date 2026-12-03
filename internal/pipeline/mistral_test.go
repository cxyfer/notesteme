package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

type fakeMistral struct {
	mu      sync.Mutex
	noKey   bool
	baseURL string
	model   string
	timing  string
	lang    string
	err     error
	billedS float64
	maxDurS float64
	audios  []string
	hints   []string
	bias    [][]string
}

func (f *fakeMistral) Configured(context.Context) (bool, error) { return !f.noKey, nil }
func (f *fakeMistral) Endpoint() (string, string) {
	b, m := f.baseURL, f.model
	if b == "" {
		b = mistral.DefaultBaseURL
	}
	if m == "" {
		m = mistral.DefaultModel
	}
	return b, m
}
func (f *fakeMistral) TimingGranularity() string {
	if f.timing != "" {
		return f.timing
	}
	return mistral.DefaultTiming
}
func (f *fakeMistral) MaxFileBytes() int64 { return mistral.MaxFileBytes }
func (f *fakeMistral) MaxDurationS() float64 {
	if f.maxDurS > 0 {
		return f.maxDurS
	}
	return mistral.MaxDurationS
}

func (f *fakeMistral) Transcribe(ctx context.Context, audioPath, langHint string, opts ...mistral.Option) (*mistral.Result, error) {
	if f.noKey {
		return nil, &errclass.Error{Class: errclass.ClassNeedsAction, Source: "voxtral", Err: mistral.ErrNoKey}
	}
	m, expectS := mistral.MeterOf(opts...)
	if m.Before != nil {
		if err := m.Before(ctx, expectS); err != nil {
			return nil, err
		}
	}
	var bias []string
	// 解析 WithContextBias
	f.mu.Lock()
	f.audios = append(f.audios, audioPath)
	f.hints = append(f.hints, langHint)
	f.bias = append(f.bias, bias)
	err := f.err
	f.mu.Unlock()

	if m.After != nil {
		b := mistral.Billing{Outcome: mistral.OutcomeOK, DurationS: f.billedS}
		if err != nil && !errors.Is(err, errclass.ErrNoResult) {
			b = mistral.Billing{Outcome: mistral.OutcomeHTTPError}
		}
		m.After(ctx, b)
	}
	if err != nil {
		return nil, err
	}
	return &mistral.Result{
		Lang: f.lang,
		Cues: []subtitle.Cue{
			{Index: 1, StartMS: 0, EndMS: 2000, Text: "hello", Timing: subtitle.TimingSource},
			{Index: 2, StartMS: 2000, EndMS: 4000, Text: "world", Timing: subtitle.TimingSource},
		},
		DurationS: f.billedS,
	}, nil
}

func newMistralRig(t *testing.T, id string, mods ...func(*Deps)) (*rig, *fakeMistral) {
	t.Helper()
	mc := &fakeMistral{lang: "en", billedS: 4}
	fm, tool := newFakeMedia(t)
	allMods := append([]func(*Deps){func(d *Deps) {
		d.Mistral = map[string]Mistral{id: mc}
		d.Media = tool
	}}, mods...)
	r := newRig(t, allMods...)
	r.fm = fm
	return r, mc
}

func TestMistralTranscribesAndSetsASRMetadata(t *testing.T) {
	r, mc := newMistralRig(t, "voxtral")
	r.yt.info.Language = "" // 讓 ASR 回報原文語言
	ctx := context.Background()
	it := r.ingest(watch, fallbackOverride("voxtral"), StageTranscript)
	r.run()

	if st := r.stage(it, StageTranscript); st.Status != store.StatusDone {
		t.Fatalf("transcript = %+v", st)
	}
	if r.transcriptClass(it) != queue.ResourceASR {
		t.Errorf("資源類別應為 asr，實際 %s", r.transcriptClass(it))
	}
	if len(mc.audios) != 1 {
		t.Fatalf("預期呼叫 1 次，實際 %d", len(mc.audios))
	}
	gotItem, err := r.st.Read().ItemByID(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotItem.OriginalLang != "en" || gotItem.LangSource != langSourceASR {
		t.Errorf("原文語言 = %q (%q)，預期 en (asr)", gotItem.OriginalLang, gotItem.LangSource)
	}

	d, err := r.p.Item(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Sources) == 0 || d.Sources[len(d.Sources)-1].SourceID != "voxtral" || d.Sources[len(d.Sources)-1].State != "used" {
		t.Errorf("sources = %+v", d.Sources)
	}
}

func TestMistralMissingKeyIsNotConfiguredAndBlocksWhenOnlySource(t *testing.T) {
	r, mc := newMistralRig(t, "voxtral")
	mc.noKey = true
	it := r.ingest(watch, fallbackOverride("voxtral"), StageTranscript)
	r.run()

	st := r.stage(it, StageTranscript)
	if st.Status != store.StatusBlocked || st.BlockReason != "needs_action" {
		t.Fatalf("transcript = %+v，預期 blocked(needs_action)", st)
	}
	if len(mc.audios) != 0 {
		t.Errorf("沒有 key 時不應下載並轉錄：%v", mc.audios)
	}
}

func TestMistralChunksWhenExceedingMaxDuration(t *testing.T) {
	fm, tool := newFakeMedia(t)
	fm.prepSize = 10 * miB // 檔案大小低於 MaxFileBytes，但長度超過 MaxDurationS
	fm.duration = 120
	mc := &fakeMistral{lang: "en", maxDurS: 50, billedS: 60}

	dir := t.TempDir()
	in := filepath.Join(dir, "audio.m4a")
	if err := os.WriteFile(in, []byte("AUDIO"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := transcribeASRClient(context.Background(), tool, mistralASR{mc: mc}, in, dir, "en", 120)
	if err != nil {
		t.Fatal(err)
	}
	if len(mc.audios) < 3 {
		t.Errorf("超過 MaxDurationS 應切塊（至少 3 塊），實際呼叫 %d 次", len(mc.audios))
	}
	if len(res.Cues) == 0 || res.Lang != "en" {
		t.Errorf("res = %+v", res)
	}
}

func TestMistralParamsAndEstimateAndMetering(t *testing.T) {
	// 1. 詞彙表與模型變動影響快取參數（context_bias）。
	mc := &fakeMistral{model: "voxtral-mini-transcribe-3"}
	f := mistralFetcher(Deps{}, "voxtral", mc)
	if !f.supportsGlossary {
		t.Fatal("Mistral 應支援詞彙提示")
	}
	p1, _ := f.params(store.Item{OriginalLang: "en"}, Language{}).(map[string]any)
	if _, ok := p1["context_bias"]; ok {
		t.Errorf("沒有詞彙表不該有 context_bias：%v", p1)
	}
	p2, _ := f.params(store.Item{OriginalLang: "en"}, Language{Glossary: []string{"KRaft", "Voxtral"}}).(map[string]any)
	if !slices.Equal(p2["context_bias"].([]string), []string{"KRaft", "Voxtral"}) {
		t.Errorf("context_bias = %v", p2["context_bias"])
	}

	// 2. Estimate 使用自訂 Mistral provider 與 price override 計算 ASRUSD。
	r, _ := newMistralRig(t, "voxtral", func(d *Deps) {
		d.Cost = cost.New(d.Clock, nil, cost.Options{})
	})
	ctx := context.Background()
	dur := 1800
	r.yt.info.DurationS = &dur
	r.yt.info.Tracks = nil

	if err := r.st.Write().UpsertPriceOverride(ctx, store.PriceOverride{
		Provider: "voxtral", Model: "voxtral-mini-transcribe-3", UnitType: cost.UnitAudioHour, USDPerUnit: 0.20,
		CheckedAt: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	est, err := r.p.Estimate(ctx, IngestRequest{URL: watch, Overrides: fallbackOverride("voxtral")})
	if err != nil || len(est.Items) != 1 {
		t.Fatalf("est = %+v, err=%v", est, err)
	}
	if est.Items[0].ExpectedSource == nil || *est.Items[0].ExpectedSource != "voxtral" {
		t.Fatalf("ExpectedSource = %v", est.Items[0].ExpectedSource)
	}
	if est.Items[0].ASRUSD == nil || *est.Items[0].ASRUSD != 0.1 {
		t.Errorf("ASRUSD = %v，預期 0.1", est.Items[0].ASRUSD)
	}

	// 3. 實際執行會寫入 cost_ledger。
	it := r.ingest(watch, fallbackOverride("voxtral"), StageTranscript)
	r.run()
	rows, err := r.st.Read().ItemCostRows(ctx, it.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("cost rows = %+v, err=%v", rows, err)
	}
	if rows[0].Provider != "voxtral" || rows[0].Model != "voxtral-mini-transcribe-3" || rows[0].UnitType != cost.UnitAudioHour || rows[0].State != "actual" {
		t.Errorf("cost row = %+v", rows[0])
	}

	// 4. Rerun 估算也認得 Mistral provider。
	re, err := r.p.EstimateRerun(ctx, it.ID, StageTranscript, "")
	if err != nil {
		t.Fatal(err)
	}
	if re.Priced != 1 || re.Unknown != 0 || re.USD == 0 {
		t.Errorf("EstimateRerun = %+v", re)
	}

	// 5. Provenance JSON 可正常寫入並標示 source=voxtral, timing=segment。
	arts, err := r.st.Read().CurrentArtifacts(ctx, it.ID, StageTranscript)
	if err != nil || len(arts) == 0 {
		t.Fatalf("artifacts = %+v, err=%v", arts, err)
	}
	var prov struct {
		Source string `json:"source"`
		Timing string `json:"timing"`
	}
	if err := json.Unmarshal(arts[0].Provenance, &prov); err != nil || prov.Source != "voxtral" || prov.Timing != "segment" {
		t.Errorf("provenance = %s (%v)", arts[0].Provenance, err)
	}
}
