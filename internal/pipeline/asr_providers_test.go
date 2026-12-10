package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source/cmdasr"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

func TestOpenAICompatibleASRWiringCacheEstimateAndShadowing(t *testing.T) {
	ctx := context.Background()
	fm, tool := newFakeMedia(t)
	custom := &fakeGroq{
		lang:    "en",
		baseURL: "https://speaches.local/v1",
		model:   "faster-whisper-small",
	}
	// 同時放上內建 supadata 與 groq，驗證同名 openai-compatible provider 會優先。
	r := newRig(t, func(d *Deps) {
		d.Cost = cost.New(d.Clock, nil, cost.Options{})
		d.Media = tool
		d.Supadata = &fakeSupadata{}
		d.Groq = &fakeGroq{noKey: true}
		d.OpenAICompat = map[string]Groq{
			"speaches": custom,
			"supadata": custom,
		}
	})
	r.fm = fm
	dur := 1800
	r.yt.info.DurationS = &dur
	r.yt.info.Tracks = nil

	// 1. 歸類為 ResourceASR（包含 shadowing supadata）。
	if !r.p.transcriptNeedsASR("youtube", Language{Fallback: []string{"speaches"}}, nil, "") {
		t.Fatal("speaches 應歸類為 ASR")
	}
	if !r.p.transcriptNeedsASR("local", Language{Fallback: []string{"supadata"}}, nil, "") {
		t.Fatal("shadowing supadata 的 openai-compatible 應歸類為 ASR")
	}

	// 2. 自訂 base_url 無覆寫單價時，Estimate 回報 unknown (ASRUSD == nil)。
	estNil, err := r.p.Estimate(ctx, IngestRequest{URL: watch, Overrides: fallbackOverride("speaches")})
	if err != nil || len(estNil.Items) != 1 {
		t.Fatalf("estNil = %+v, err=%v", estNil, err)
	}
	if estNil.Items[0].ExpectedSource == nil || *estNil.Items[0].ExpectedSource != "speaches" {
		t.Fatalf("ExpectedSource = %v", estNil.Items[0].ExpectedSource)
	}
	if estNil.Items[0].ASRUSD != nil {
		t.Errorf("無覆寫單價的自訂 base_url 應為 nil，實際 %v", *estNil.Items[0].ASRUSD)
	}

	// 3. 設定 price_override 後，Estimate 與 EstimateRerun 使用該單價。
	if err := r.st.Write().UpsertPriceOverride(ctx, store.PriceOverride{
		Provider: "speaches", Model: "faster-whisper-small", UnitType: string(cost.UnitAudioHour), USDPerUnit: 0.12,
		CheckedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	estPriced, err := r.p.Estimate(ctx, IngestRequest{URL: watch, Overrides: fallbackOverride("speaches")})
	if err != nil || estPriced.Items[0].ASRUSD == nil || *estPriced.Items[0].ASRUSD != 0.06 {
		t.Fatalf("estPriced = %+v, err=%v", estPriced, err)
	}

	// 4. 實際執行經過 ffmpeg 前處理、寫入 cost_ledger、並可用 EstimateRerun 估算。
	it := r.ingest(watch, fallbackOverride("speaches"), StageTranscript)
	r.run()
	if st := r.stage(it, StageTranscript); st.Status != store.StatusDone {
		t.Fatalf("transcript = %+v", st)
	}
	if got := r.transcriptClass(it); got != queue.ResourceASR {
		t.Errorf("資源類別 = %s，預期 %s", got, queue.ResourceASR)
	}
	if custom.calls() != 1 || filepath.Base(custom.audios[0]) != "prepared.ogg" {
		t.Errorf("應透過前處理呼叫 1 次，calls=%d audios=%v", custom.calls(), custom.audios)
	}
	re, err := r.p.EstimateRerun(ctx, it.ID, StageTranscript, "")
	wantUSD, _ := cost.FromUSD(0.06)
	if err != nil || re.Priced != 1 || re.Unknown != 0 || re.USD != wantUSD {
		t.Errorf("EstimateRerun = %+v, err=%v", re, err)
	}

	// 5. 參數放入 asr_providers 命名空間：改變 model 後快取鍵必須改變（不會命中舊快取）。
	runs1, err := r.st.Read().StageRunsByItem(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	run1 := latestRuns(runs1)[StageTranscript]
	custom.model = "faster-whisper-large"
	if err := r.rerunTranscript(it, fallbackOverride("speaches")); err != nil {
		t.Fatal(err)
	}
	r.run()
	runs2, err := r.st.Read().StageRunsByItem(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	run2 := latestRuns(runs2)[StageTranscript]
	if run1.CacheKey == run2.CacheKey || custom.calls() != 2 {
		t.Errorf("改 model 後應重算快取鍵並重新執行：k1=%s k2=%s calls=%d", run1.CacheKey, run2.CacheKey, custom.calls())
	}
}

type fakeCmdRunner struct {
	payload string
	calls   int
}

func (f *fakeCmdRunner) Run(_ context.Context, c toolexec.Cmd) (toolexec.Result, error) {
	f.calls++
	// 寫入 <out>/<stem>.json
	stem := ""
	for i := 0; i+1 < len(c.Args); i++ {
		if c.Args[i] == "--stem" {
			stem = c.Args[i+1]
		}
	}
	if err := os.WriteFile(filepath.Join(c.Dir, stem+".json"), []byte(f.payload), 0o600); err != nil {
		return toolexec.Result{}, err
	}
	return toolexec.Result{}, nil
}

func TestCommandASRWiringEstimateZeroCostAndShadowing(t *testing.T) {
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), "whisperx")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmdRunner := &fakeCmdRunner{
		payload: `{
			"language": "en",
			"duration": 6,
			"segments": [
				{"start": 0, "end": 3, "text": "Hello", "words": [{"word":"Hello","start":0,"end":3}]},
				{"start": 3, "end": 6, "text": "world", "words": [{"word":"world","start":3,"end":6}]}
			]
		}`,
	}
	cmdClient := &cmdasr.Client{
		Provider: config.ASRProvider{
			ID:      "whisperx",
			Type:    config.ASRTypeCommand,
			Command: []string{bin, "{audio}", "--stem", "{stem}", "--output_dir", "{out}"},
			Output:  config.ASROutput{Format: "whisperx-json", Path: "{out}/{stem}.json"},
		},
		Runner: cmdRunner,
	}
	shadowGroq := &cmdasr.Client{
		Provider: config.ASRProvider{
			ID:      "groq",
			Type:    config.ASRTypeCommand,
			Command: []string{bin, "{audio}", "--stem", "{stem}", "--output_dir", "{out}"},
			Output:  config.ASROutput{Format: "whisperx-json", Path: "{out}/{stem}.json"},
		},
		Runner: cmdRunner,
	}

	r := newRig(t, func(d *Deps) {
		d.Cost = cost.New(d.Clock, nil, cost.Options{})
		// 刻意不設定 d.Media，驗證 command ASR 不依賴 ffmpeg；並放上未設 key 的內建 groq 測試覆寫。
		d.Groq = &fakeGroq{noKey: true}
		d.CommandASR = map[string]CommandASR{
			"whisperx": cmdClient,
			"groq":     shadowGroq,
		}
	})
	dur := 600
	r.yt.info.DurationS = &dur
	r.yt.info.Tracks = nil

	// 1. ResourceASR 與 Estimate / shadowing ($0)。
	if !r.p.transcriptNeedsASR("youtube", Language{Fallback: []string{"whisperx"}}, nil, "") {
		t.Fatal("command ASR 應歸類為 ASR")
	}
	for _, id := range []string{"whisperx", "groq"} {
		est, err := r.p.Estimate(ctx, IngestRequest{URL: watch, Overrides: fallbackOverride(id)})
		if err != nil || len(est.Items) != 1 {
			t.Fatalf("%s est = %+v, err=%v", id, est, err)
		}
		if est.Items[0].ExpectedSource == nil || *est.Items[0].ExpectedSource != id {
			t.Errorf("%s ExpectedSource = %v", id, est.Items[0].ExpectedSource)
		}
		if est.Items[0].ASRUSD == nil || *est.Items[0].ASRUSD != 0 {
			t.Errorf("%s command ASR 應免費 ($0)，實際 %v", id, est.Items[0].ASRUSD)
		}
	}

	// 2. 執行轉錄：不走 ffmpeg 前處理，寫入 word timing 來源紀錄，且不寫入 cost_ledger。
	it := r.ingest(watch, fallbackOverride("whisperx"), StageTranscript)
	r.run()
	if st := r.stage(it, StageTranscript); st.Status != store.StatusDone {
		t.Fatalf("transcript = %+v", st)
	}
	if got := r.transcriptClass(it); got != queue.ResourceASR {
		t.Errorf("資源類別 = %s，預期 %s", got, queue.ResourceASR)
	}
	if cmdRunner.calls != 1 {
		t.Errorf("calls = %d, want 1", cmdRunner.calls)
	}
	arts, err := r.st.Read().CurrentArtifacts(ctx, it.ID, StageTranscript)
	if err != nil || len(arts) == 0 {
		t.Fatalf("artifacts = %+v, err=%v", arts, err)
	}
	var prov struct {
		Source string `json:"source"`
		Timing string `json:"timing"`
	}
	if err := json.Unmarshal(arts[0].Provenance, &prov); err != nil || prov.Source != "whisperx" || prov.Timing != "word" {
		t.Errorf("provenance = %s (%v)", arts[0].Provenance, err)
	}
	rows, err := r.st.Read().ItemCostRows(ctx, it.ID)
	if err != nil || len(rows) != 0 {
		t.Errorf("command ASR 不應產生付費紀錄：%v (%v)", rows, err)
	}

	// 3. EstimateRerun（包含 shadowing groq）也是 $0。
	re, err := r.p.EstimateRerun(ctx, it.ID, StageTranscript, "")
	if err != nil || re != (RerunEstimate{}) {
		t.Errorf("EstimateRerun = %+v, err=%v", re, err)
	}

	r.yt.info.ID = "cmdshadow01"
	itShadow := r.ingest("https://www.youtube.com/watch?v=cmdshadow01", fallbackOverride("groq"), StageTranscript)
	r.run()
	if st := r.stage(itShadow, StageTranscript); st.Status != store.StatusDone {
		t.Fatalf("shadowed groq transcript = %+v", st)
	}
	reShadow, err := r.p.EstimateRerun(ctx, itShadow.ID, StageTranscript, "")
	if err != nil || reShadow != (RerunEstimate{}) {
		t.Errorf("shadowed groq command EstimateRerun = %+v, err=%v", reShadow, err)
	}

	// 4. 找不到指令時應回報 blocked (needs_action, 修改設定檔)，而非誤判為沒設 API key。
	rMissing := newRig(t, func(d *Deps) {
		d.CommandASR = map[string]CommandASR{
			"broken": &cmdasr.Client{
				Provider: config.ASRProvider{
					ID:      "broken",
					Type:    config.ASRTypeCommand,
					Command: []string{"no-such-binary-xyz", "{audio}"},
					Output:  config.ASROutput{Format: "srt", Path: "{out}/{stem}.srt"},
				},
				Runner:   cmdRunner,
				LookPath: func(string) (string, error) { return "", os.ErrNotExist },
			},
		}
	})
	rMissing.yt.info.Tracks = nil
	itMissing := rMissing.ingest(watch, fallbackOverride("broken"), StageTranscript)
	rMissing.run()
	stMissing := rMissing.stage(itMissing, StageTranscript)
	if stMissing.Status != store.StatusBlocked || stMissing.BlockReason != "needs_action" || !slices.Equal(stMissing.Actions, []string{cmdasr.ActionEditConfig}) {
		t.Errorf("missing command binary = %+v", stMissing)
	}

	// 5. command ASR 的環境變數（allowlist）或執行檔改變時，快取鍵必須改變，不得沿用舊結果。
	itCache := r.ingest("https://www.youtube.com/watch?v=cmdcache001", fallbackOverride("whisperx"), StageTranscript)
	r.run()
	runsCache1, err := r.st.Read().StageRunsByItem(ctx, itCache.ID)
	if err != nil {
		t.Fatal(err)
	}
	cache1 := latestRuns(runsCache1)[StageTranscript]

	// 更新 env_allowlist 中的模型變數並重跑：應重算快取鍵並重新執行。
	r.p.commandASR["whisperx"] = &cmdasr.Client{
		Provider: config.ASRProvider{
			ID:           "whisperx",
			Type:         config.ASRTypeCommand,
			Command:      []string{bin, "{audio}", "--stem", "{stem}", "--output_dir", "{out}"},
			Output:       config.ASROutput{Format: "whisperx-json", Path: "{out}/{stem}.json"},
			EnvAllowlist: []string{"WHISPER_MODEL"},
		},
		Env:    map[string]string{"WHISPER_MODEL": "large-v3"},
		Runner: cmdRunner,
	}
	r.p.fetchers = newFetchers(Deps{CommandASR: r.p.commandASR})
	if err := r.rerunTranscript(itCache, fallbackOverride("whisperx")); err != nil {
		t.Fatal(err)
	}
	r.run()
	runsCache2, err := r.st.Read().StageRunsByItem(ctx, itCache.ID)
	if err != nil {
		t.Fatal(err)
	}
	cache2 := latestRuns(runsCache2)[StageTranscript]
	if cache1.CacheKey == cache2.CacheKey {
		t.Errorf("改變 command 環境後快取鍵應不同：%s", cache1.CacheKey)
	}
}
