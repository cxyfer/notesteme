package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source/youtube"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/worker"
)

// prfBatchConfig 是 newPrfBatchRig 的選項。
type prfBatchConfig struct {
	regular  *prfLLM
	batch    *prfLLM
	chunk    map[string]any
	retries  int
	priority queue.Priority
	sources  []string
	drafts   []string
	api      func(*fakeBatchAPI)
}

// prfBatchRig 是 proofread 設 batch: auto 的 rig：影音已有 corrected（en）與 translated（zh-Hant-TW）。
// 計價同 newTrnBatchRig：輸入 $1／MTok，一般 API 每個請求 10000 token 時 $0.01，batch 半價 $0.005。
type prfBatchRig struct {
	*batchRig
	regular *recLLM
}

func newPrfBatchRig(t *testing.T, c prfBatchConfig) *prfBatchRig {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	st, err := store.Open(ctx, dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := cost.New(clk, nil, cost.Options{})
	err = st.Tx(ctx, func(r *store.Repo) error {
		for unit, usd := range map[cost.Unit]float64{cost.UnitInputMTok: 1, cost.UnitOutputMTok: 0} {
			if _, err := svc.PutPrice(ctx, r, map[string]any{"provider": "anthropic", "model": "m", "unit_type": string(unit), "usd_per_unit": usd}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.regular == nil {
		c.regular = &prfLLM{}
	}
	if c.batch == nil {
		c.batch = &prfLLM{}
	}
	regular := &recLLM{inner: usageLLM{c.regular}}
	api := &fakeBatchAPI{client: c.batch, state: llm.BatchInProgress}
	if c.api != nil {
		c.api(api)
	}
	yt := &fakeYT{cues: 4, info: youtube.Info{ID: "abc123xxxxx", Title: "T", Language: "en", ChannelID: "UC1", Channel: "ch"}}
	q := queue.New(st, clk, "w1")
	q.Control().SetCap(queue.ResourceLLM, 1)
	reg := llm.NewRegistry(nil, clk)
	reg.Env = map[string]string{llm.KeyEnvVar("anthropic"): "k"}
	reg.NewClient = func(llm.ProviderConfig, string) llm.Client { return regular }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p := New(Deps{
		Store: st, Clock: clk, DataDir: dir, Log: log, YouTube: yt, Wake: q.Wake, Version: "test",
		Prompts: fakeStagePrompts{kind: StageProofread, body: "校對 {{source_lang}} -> {{target_lang}}。{{glossary}}"},
		LLM:     reg, SponsorBlock: &fakeSponsor{}, Cost: svc,
	})
	p.SetBatchAPI(func(context.Context, string) (BatchAPI, error) { return api, nil })
	r := &rig{t: t, p: p, st: st, clk: clk, w: worker.New(q, p, clk, log), yt: yt, dir: dir}
	it := r.ingest(watch, nil, "normalize")
	r.run()
	sources := c.sources
	if len(sources) == 0 {
		sources = []string{"We store events in a log.", "Then we read them back."}
	}
	drafts := c.drafts
	if len(drafts) == 0 {
		drafts = []string{"我們把事件儲存在日誌裡。", "接著我們再把它們讀回來。"}
	}
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", sources...)
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", drafts...)

	l := map[string]any{"max_validation_retries": c.retries}
	if c.chunk != nil {
		l["chunk"] = c.chunk
	}
	over := map[string]any{
		"stages": map[string]any{
			StageProofread: map[string]any{
				"executor": "api", "provider": "anthropic", "model": "m",
				"prompt": "proofread-default", "reflect": true, "batch": "auto",
			},
		},
		"llm": l,
	}
	prio := c.priority
	if prio == 0 {
		prio = queue.PrioritySubscription
	}
	if _, err := p.Rerun(ctx, it.ID, RerunRequest{From: StageProofread, Overrides: over, Priority: prio}); err != nil {
		t.Fatal(err)
	}
	r.run()
	return &prfBatchRig{batchRig: &batchRig{rig: r, api: api, svc: svc, it: it}, regular: regular}
}

func (b *prfBatchRig) regularRequests() []llm.Request {
	b.regular.mu.Lock()
	defer b.regular.mu.Unlock()
	return slices.Clone(b.regular.reqs)
}

func (b *prfBatchRig) proofread() ([]string, bool, []provChunk, string, string) {
	b.t.Helper()
	st := latestStage(b.t, b.rig, b.it.ID, StageProofread)
	if st.Status != store.StatusDone {
		b.t.Fatalf("proofread = %+v", st)
	}
	tr, err := b.p.Cues(context.Background(), b.it.ID, CuesQuery{Lang: "zh-Hant-TW", Variant: string(subtitle.VariantProofread), ToMS: -1})
	if err != nil {
		b.t.Fatal(err)
	}
	art, err := b.st.Read().Artifact(context.Background(), st.ArtifactID)
	if err != nil {
		b.t.Fatal(err)
	}
	var prov struct {
		Batch  bool        `json:"batch"`
		Chunks []provChunk `json:"chunks"`
	}
	if err := json.Unmarshal(art.Provenance, &prov); err != nil {
		b.t.Fatal(err)
	}
	return cueTexts(tr), prov.Batch, prov.Chunks, string(art.Provenance), st.Message
}

func (b *prfBatchRig) costOutcomes() map[string]int {
	out := map[string]int{}
	for _, r := range b.costRows() {
		key := r.Outcome
		if strings.Contains(r.UnitPriceJSON, `"batch":true`) {
			key = "batch/" + key
		}
		out[key]++
	}
	return out
}

// BATCH-R1～R4、R6、R8：proofread 的 chunk 送成一個 batch（同一輪的兩個 chunk 在同一個 batch），等待時不送一般 API；
// 結束後以 batch 半價結算，來源紀錄記頂層 batch: true 與 chunks.<n>.mode: batch。
func TestBatchProofreadSubmitAndComplete(t *testing.T) {
	b := newPrfBatchRig(t, prfBatchConfig{
		retries: 1,
		chunk:   map[string]any{"max_tokens": 1, "overlap_cues": 0, "context_cues": 1},
	})
	if st := latestStage(t, b.rig, b.it.ID, StageProofread); st.Status != store.StatusWaiting || !strings.HasPrefix(st.Message, "已送出 Batch API") {
		t.Fatalf("proofread = %+v", st)
	}
	if len(b.api.submitted) != 1 || len(b.api.submitted[0]) != 2 || len(b.regularRequests()) != 0 {
		t.Fatalf("batch = %d 個（%d 個請求），一般 API %d", len(b.api.submitted), b.api.requests(), len(b.regularRequests()))
	}
	if b.reserved() <= 0 {
		t.Errorf("送出前要以 batch 單價預留（BATCH-R7）：%v", b.reserved())
	}
	b.api.state = llm.BatchEnded
	if _, done := b.poll(); !done {
		t.Fatal("batch 結束後不再輪詢")
	}
	texts, viaBatch, chunks, _, _ := b.proofread()
	if !viaBatch || reasons(chunks) != "batch:,batch:" || chunks[0].BatchID != "ext_1" || chunks[0].SubmittedAt == nil || chunks[0].EndedAt == nil {
		t.Fatalf("來源紀錄 = %v %+v", viaBatch, chunks)
	}
	if !strings.Contains(texts[0], "（精修）") || !strings.Contains(texts[1], "（精修）") {
		t.Errorf("校對結果 = %q", texts)
	}
	rows := b.costRows()
	if len(rows) != 2 || b.reserved() != 0 {
		t.Fatalf("帳本筆數 = %d reserved=%v", len(rows), b.reserved())
	}
	for _, r := range rows {
		if r.Stage != StageProofread || r.State != store.CostActual || cost.Outcome(r.Outcome) != cost.OutcomeOK || r.USD != 0.005 ||
			!strings.Contains(r.UnitPriceJSON, `"batch":true`) || !strings.Contains(r.UnitPriceJSON, `"batch_discount":0.5`) {
			t.Errorf("半價結算紀錄不符 = %+v", r)
		}
	}
	if len(b.regularRequests()) != 0 {
		t.Errorf("一般 API 收到 %d 個請求", len(b.regularRequests()))
	}
}

// BATCH-R2：proofread 在 batch 中的請求與一般 API 的請求完全相同（同一份 runOptions）。
func TestBatchProofreadRequestMatchesRegular(t *testing.T) {
	b := newPrfBatchRig(t, prfBatchConfig{retries: 1})
	m := newPrfBatchRig(t, prfBatchConfig{retries: 1, priority: queue.PriorityManual})
	if len(m.api.submitted) != 0 {
		t.Fatal("手動重跑不用 batch")
	}
	regular := m.regularRequests()
	if len(b.api.submitted) != 1 || len(b.api.submitted[0]) != 1 || len(regular) != 1 {
		t.Fatalf("batch %d、一般 API %d", len(b.api.submitted), len(regular))
	}
	got, want := b.api.submitted[0][0].Request, regular[0]
	if got.Model != want.Model || got.MaxTokens != want.MaxTokens || got.Data != want.Data || got.Retry != want.Retry ||
		!reflect.DeepEqual(got.Fixed, want.Fixed) || got.Spec.Stage != want.Spec.Stage || !reflect.DeepEqual(got.Spec.Schema, want.Spec.Schema) ||
		got.Spec.OutputRules != want.Spec.OutputRules {
		t.Fatalf("batch 的請求與一般 API 不同：\nbatch   %+v\nregular %+v", got, want)
	}
}

// BATCH-R4、LLM-R5：proofread 的 batch 結果沒有通過驗證且還有重試額度時改走一般 API，第一次請求即附上錯誤說明並扣減重試次數。
func TestBatchProofreadInvalidFallsBackWithRetry(t *testing.T) {
	b := newPrfBatchRig(t, prfBatchConfig{
		retries: 1,
		batch: &prfLLM{
			answer: func(int, llm.Request) llm.Response {
				return llm.Response{Output: []byte(`{"cues":[{"i":1,"reflection":"ok","text":"我們將事件寫入日誌。"},{"i":2,"reflection":"空","text":""}]}`)}
			},
		},
	})
	b.api.state = llm.BatchEnded
	b.poll()
	reqs := b.regularRequests()
	if len(reqs) != 1 || reqs[0].Retry == "" {
		t.Fatalf("一般 API 應只送一次並附上驗證錯誤：%+v", reqs)
	}
	_, viaBatch, chunks, _, _ := b.proofread()
	if viaBatch || reasons(chunks) != "api:invalid_output" {
		t.Errorf("來源紀錄 = %v %s", viaBatch, reasons(chunks))
	}
	if got := b.costOutcomes(); got["batch/invalid_output"] != 1 || got["ok"] != 1 || len(got) != 2 {
		t.Errorf("帳本 = %v", got)
	}
}

// BATCH-R4、LLM-R5：max_validation_retries 為 0 時不送一般 API，就地執行 collectProofreadChunk 只退回未通過驗證的句子至初譯 Draft。
func TestBatchProofreadInvalidWithoutRetriesFallsBackToDraft(t *testing.T) {
	b := newPrfBatchRig(t, prfBatchConfig{
		retries: 0,
		batch: &prfLLM{
			answer: func(int, llm.Request) llm.Response {
				return llm.Response{Output: []byte(`{"cues":[{"i":1,"reflection":"潤飾第一句","text":"我們將事件儲存在日誌中。"},{"i":2,"reflection":"空","text":""}]}`)}
			},
		},
	})
	b.api.state = llm.BatchEnded
	b.poll()
	if n := len(b.regularRequests()); n != 0 {
		t.Fatalf("一般 API 收到 %d 個請求", n)
	}
	texts, viaBatch, chunks, prov, _ := b.proofread()
	if !slices.Equal(texts, []string{"我們將事件儲存在日誌中。", "接著我們再把它們讀回來。"}) {
		t.Errorf("校對結果（第 2 句應退回初譯而非原文）= %q", texts)
	}
	if !viaBatch || reasons(chunks) != "batch:" || !strings.Contains(prov, `"fallbacks":[{"cue":2`) {
		t.Errorf("來源紀錄 = %v %s：%s", viaBatch, reasons(chunks), prov)
	}
	if got := b.costOutcomes(); got["batch/invalid_output"] != 1 || len(got) != 1 || b.reserved() != 0 {
		t.Errorf("帳本 = %v reserved=%v", got, b.reserved())
	}
}

// BATCH-R11：results_url 在其他主機時不取用、改走一般 API（batch_failed），並在步驟完成且無其他訊息時附上提醒。
func TestBatchProofreadForeignResultsNotice(t *testing.T) {
	b := newPrfBatchRig(t, prfBatchConfig{
		retries: 1,
		api: func(f *fakeBatchAPI) {
			f.resultsErr = llm.ErrForeignResults
		},
	})
	b.api.state = llm.BatchEnded
	b.poll()
	_, viaBatch, chunks, _, msg := b.proofread()
	if viaBatch || reasons(chunks) != "api:batch_failed" || msg != noticeForeignResults {
		t.Fatalf("來源紀錄 = %v %s，訊息 %q（預期 %q）", viaBatch, reasons(chunks), msg, noticeForeignResults)
	}
	if len(b.regularRequests()) != 1 {
		t.Errorf("一般 API 收到 %d 個請求", len(b.regularRequests()))
	}
}
