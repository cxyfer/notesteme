package estimate

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/podcast"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/store"
)

type fakeHost struct {
	st         *store.Store
	costSvc    *cost.Service
	lim        Limiter
	sources    SourceProbe
	probeFn    func(ctx context.Context, t source.Target, lang profile.Language) (ProbeOutcome, error)
	podCap     bool
	promptBody string
	customBase map[string]bool
}

func (f *fakeHost) ReadRepo() *store.Repo    { return f.st.Read() }
func (f *fakeHost) Cost() *cost.Service      { return f.costSvc }
func (f *fakeHost) Log() *slog.Logger        { return slog.Default() }
func (f *fakeHost) Limiter() *Limiter        { return &f.lim }
func (f *fakeHost) Sources() SourceProbe     { return f.sources }
func (f *fakeHost) CustomBase(p string) bool { return f.customBase[p] }
func (f *fakeHost) ResolveExecutor(eff profile.Effective, stage string, _ profile.StageContext) (profile.StageResolution, error) {
	cfg, err := eff.Stage(stage)
	if err != nil {
		return profile.StageResolution{}, err
	}
	skip := cfg.Executor == profile.ExecutorOff || (cfg.Executor == profile.ExecutorAPI && (cfg.Provider == "" || cfg.Model == ""))
	return profile.StageResolution{Stage: stage, Executor: cfg.Executor, Provider: cfg.Provider, Model: cfg.Model, Skip: skip}, nil
}
func (f *fakeHost) StagePromptBody(_ context.Context, _ profile.StageConfig) (string, error) {
	return f.promptBody, nil
}
func (f *fakeHost) PodcastHasCaptions(_ string, _ podcast.Episode, _ profile.Language) bool {
	return f.podCap
}
func (f *fakeHost) Probe(ctx context.Context, t source.Target, lang profile.Language) (ProbeOutcome, error) {
	if f.probeFn != nil {
		return f.probeFn(ctx, t, lang)
	}
	d := 600.0
	return ProbeOutcome{
		Title:        "Test",
		DurationS:    &d,
		StageContext: ContextFor(t.Platform, "en", false, 0, false),
	}, nil
}
func (f *fakeHost) WrapBudgetTimeout(err error) error { return err }

func openTestStore(t *testing.T, clk clock.Clock) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestDurationValidationAndHelpers(t *testing.T) {
	var it Item
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), MaxDurationS + 1} {
		v := bad
		it.SetDuration(&v)
		if it.DurationS != nil {
			t.Errorf("非法片長 %v 不應被接受", bad)
		}
	}
	if len(it.Notes) != 4 {
		t.Errorf("應有 4 則長度異常說明，實際 %d", len(it.Notes))
	}
	ok := 120.5
	it.SetDuration(&ok)
	if it.DurationS == nil || *it.DurationS != 120.5 {
		t.Fatalf("合法片長未寫入：%v", it.DurationS)
	}

	if RoundUSD(0.1+0.2) != 0.3 {
		t.Errorf("RoundUSD(0.30000000000000004) = %v", RoundUSD(0.1+0.2))
	}
	if ProviderDisplayName(groq.ID) != "Groq" || ProviderDisplayName("openai") != groq.OpenAIDisplayName || ProviderDisplayName("custom") != "custom" {
		t.Error("ProviderDisplayName 異常")
	}
	if !AsrPlatform(source.PlatformYouTube) || AsrPlatform(source.PlatformBilibili) {
		t.Error("AsrPlatform 異常")
	}
	if !SupadataPlatform(source.PlatformBilibili) || SupadataPlatform(source.PlatformPodcast) {
		t.Error("SupadataPlatform 異常")
	}
}

func TestLLMTargets(t *testing.T) {
	eff := profile.Effective{"language": map[string]any{"targets": []any{"zh-Hant", "zh-Hans", "ja"}}}
	if n := LLMTargets(eff, profile.StageContext{SourceLang: "en"}); n != 3 {
		t.Errorf("en → 3 targets = %d", n)
	}
	if n := LLMTargets(profile.Effective{"language": map[string]any{"targets": []any{"en"}}}, profile.StageContext{SourceLang: "en"}); n != 0 {
		t.Errorf("同語言應為 0，實際 %d", n)
	}
}

func TestRunFallbackAndBudget(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	st := openTestStore(t, clk)
	costSvc := cost.New(clk, nil, cost.Options{})
	eff, err := profile.BuildEffective()
	if err != nil {
		t.Fatal(err)
	}
	lang, err := eff.Language()
	if err != nil {
		t.Fatal(err)
	}
	lang.Fallback = []string{"cmd-asr", "mistral-asr", groq.ID, supadata.ID}

	// 1. command ASR 優先於其他來源
	h := &fakeHost{
		st: st, costSvc: costSvc,
		sources: SourceProbe{
			CommandASR: map[string]bool{"cmd-asr": true},
		},
	}
	res, err := Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "v1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].ExpectedSource == nil || *res.Items[0].ExpectedSource != "cmd-asr" || *res.Items[0].ASRUSD != 0 {
		t.Fatalf("command ASR 結果不符：%+v", res.Items)
	}

	// 2. Mistral 未設定 key 時跳過並記錄 note，降級至 Groq 計費
	h.sources = SourceProbe{
		Mistral: map[string]ASRSource{
			"mistral-asr": {
				CostProvider:   "mistral-asr",
				DefaultBaseURL: mistral.DefaultBaseURL,
				Endpoint:       func() (string, string) { return mistral.DefaultBaseURL, "voxtral" },
				Configured:     func(context.Context) (bool, error) { return false, nil },
			},
		},
		ASR: map[string]ASRSource{
			groq.ID: {
				CostProvider:   groq.ID,
				DefaultBaseURL: groq.DefaultBaseURL,
				Endpoint:       func() (string, string) { return groq.DefaultBaseURL, "whisper-large-v3-turbo" },
				Configured:     func(context.Context) (bool, error) { return true, nil },
			},
		},
	}
	res, err = Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "v2"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Items[0].ExpectedSource == nil || *res.Items[0].ExpectedSource != groq.ID {
		t.Fatalf("應降級至 groq：%+v", res.Items[0])
	}
	if !strings.Contains(strings.Join(res.Items[0].Notes, "\n"), "mistral-asr") {
		t.Errorf("應記錄略過 mistral-asr 原因：%v", res.Items[0].Notes)
	}

	// 3. Bilibili 略過 ASR、使用 Supadata（無內建 credit 單價 → SourceUSD 為 nil）
	h.sources.Supadata = &SupadataSource{Configured: func(context.Context) (bool, error) { return true, nil }}
	res, err = Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformBilibili, ExternalID: "BV1", Part: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Items[0].ExpectedSource == nil || *res.Items[0].ExpectedSource != supadata.ID || res.Items[0].SourceUSD != nil {
		t.Fatalf("Bilibili Supadata 估算結果不符：%+v", res.Items[0])
	}

	// 4. Podcast 估算（含平台字幕）
	d := 300.0
	h.podCap = true
	res, err = Run(ctx, h, eff, lang, nil, &PodcastRequest{
		Canonical: "https://example.com/feed.xml",
		Slug:      "demo",
		FeedLang:  "en",
		Episodes:  []podcast.Episode{{GUID: "ep-1", Title: "Ep 1", DurationS: &d}},
	})
	if err != nil || len(res.Items) != 1 || res.Items[0].ExpectedSource == nil || *res.Items[0].ExpectedSource != "podcast-transcript" {
		t.Fatalf("Podcast 估算不符：res=%+v err=%v", res, err)
	}

	// 5. 多部影音全失敗時記錄 allFailed
	h.probeFn = func(context.Context, source.Target, profile.Language) (ProbeOutcome, error) {
		return ProbeOutcome{}, errors.New("probe boom")
	}
	res, err = Run(ctx, h, eff, lang, []source.Target{
		{Platform: source.PlatformYouTube, ExternalID: "a"},
		{Platform: source.PlatformYouTube, ExternalID: "b"},
	}, nil)
	if err != nil {
		t.Fatalf("多部失敗不應回傳頂層錯誤：%v", err)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "所有影音都無法取得資訊") {
		t.Errorf("應標記全部失敗：%v", res.Notes)
	}

	// 6. 單部估價逾時應回傳 ErrBudget
	old := Budget
	Budget = 0
	t.Cleanup(func() { Budget = old })
	if _, err := Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "t1"}}, nil); !errors.Is(err, ErrBudget) {
		t.Fatalf("Budget=0 預期 ErrBudget，實際 %v", err)
	}
}

func TestLLMAndPricingBranches(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	st := openTestStore(t, clk)
	costSvc := cost.New(clk, nil, cost.Options{})
	if err := st.Tx(ctx, func(r *store.Repo) error {
		for _, body := range []map[string]any{
			{"provider": "anthropic", "model": "claude-test", "unit_type": string(cost.UnitInputMTok), "usd_per_unit": 2.0},
			{"provider": "anthropic", "model": "claude-test", "unit_type": string(cost.UnitOutputMTok), "usd_per_unit": 4.0},
			{"provider": supadata.ID, "model": supadata.PriceModel, "unit_type": string(cost.UnitCredit), "usd_per_unit": 0.01},
		} {
			if _, err := costSvc.PutPrice(ctx, r, body); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eff, err := profile.BuildEffective(map[string]any{
		"language": map[string]any{
			"targets":  []any{"zh-Hant"},
			"fallback": []any{"mistral-ok", groq.ID, supadata.ID},
		},
		"supadata": map[string]any{"mode": "auto"},
		"stages": map[string]any{
			"correct":   map[string]any{"executor": "api", "provider": "anthropic", "model": "claude-test", "prompt": "correct-default"},
			"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "claude-test", "prompt": "translate-default"},
		},
		"llm": map[string]any{"chunk": map[string]any{"max_tokens": 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lang, err := eff.Language()
	if err != nil {
		t.Fatal(err)
	}
	d := 600.0
	h := &fakeHost{
		st:         st,
		costSvc:    costSvc,
		promptBody: "system prompt text",
		sources: SourceProbe{
			Mistral: map[string]ASRSource{
				"mistral-ok": {
					CostProvider:   "mistral-ok",
					DefaultBaseURL: mistral.DefaultBaseURL,
					Endpoint:       func() (string, string) { return "https://custom.mistral.local/v1", "voxtral" },
					Configured:     func(context.Context) (bool, error) { return true, nil },
				},
			},
			Supadata: &SupadataSource{Configured: func(context.Context) (bool, error) { return true, nil }},
		},
	}

	// 1. 自訂 base_url 的 Mistral 沒有單價，但 LLM 步驟有單價可估算
	res, err := Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "v1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Items[0].LLMUSD == nil || *res.Items[0].LLMUSD <= 0 {
		t.Fatalf("LLM 費用應大於 0：%+v", res.Items[0])
	}
	if res.Items[0].ASRUSD != nil || !strings.Contains(strings.Join(res.Items[0].Notes, "\n"), "自訂的 base_url") {
		t.Fatalf("自訂 Mistral 應標示自訂 base_url：%+v", res.Items[0])
	}

	// 2. Bilibili 命中 Supadata（已設定 credit 單價 + 非 native 模式）
	res, err = Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformBilibili, ExternalID: "BV2", Part: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Items[0].SourceUSD == nil || *res.Items[0].SourceUSD <= 0 {
		t.Fatalf("Supadata 應估算 credit 費用：%+v", res.Items[0])
	}

	// 3. costSvc 為 nil 時退回內建計價表，LLM 費用標為未知
	h.costSvc = nil
	h.sources = SourceProbe{
		ASR: map[string]ASRSource{
			groq.ID: {
				CostProvider:   groq.ID,
				DefaultBaseURL: groq.DefaultBaseURL,
				Endpoint:       func() (string, string) { return groq.DefaultBaseURL, "whisper-large-v3-turbo" },
				Configured:     func(context.Context) (bool, error) { return true, nil },
			},
		},
	}
	lang.Fallback = []string{groq.ID}
	res, err = Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "v3"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Items[0].ASRUSD == nil || *res.Items[0].ASRUSD <= 0 || res.Items[0].LLMUSD != nil {
		t.Fatalf("nil costSvc 退回結果不符：%+v", res.Items[0])
	}

	// 4. 平台字幕 + 超過 MaxItems 截斷 + 測試估算覆寫（cost.Options.Estimates）
	h.costSvc = cost.New(clk, nil, cost.Options{Estimates: map[string]float64{profile.StageCorrect: 0.01, profile.StageTranslate: 0.02}})
	h.probeFn = func(_ context.Context, t source.Target, _ profile.Language) (ProbeOutcome, error) {
		return ProbeOutcome{
			Title:          "Cap",
			DurationS:      &d,
			PlatformSource: "youtube-manual",
			StageContext:   ContextFor(t.Platform, "en", true, 0, false),
		}, nil
	}
	many := make([]source.Target, MaxItems+2)
	for i := range many {
		many[i] = source.Target{Platform: source.PlatformYouTube, ExternalID: "vid" + string(rune('a'+i%26)) + string(rune('0'+i/26))}
	}
	res, err = Run(ctx, h, eff, lang, many, nil)
	if err != nil || len(res.Items) != MaxItems {
		t.Fatalf("MaxItems 截斷失敗：len=%d err=%v", len(res.Items), err)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "只估算前") {
		t.Errorf("應說明截斷上限：%v", res.Notes)
	}

	// 5. 無任何可用來源 + 未知片長
	h.sources = SourceProbe{}
	h.probeFn = func(_ context.Context, t source.Target, _ profile.Language) (ProbeOutcome, error) {
		return ProbeOutcome{
			Title:        "NoDur",
			StageContext: ContextFor(t.Platform, "en", false, 0, false),
		}, nil
	}
	res, err = Run(ctx, h, eff, lang, []source.Target{{Platform: source.PlatformYouTube, ExternalID: "nodur"}}, nil)
	if err != nil || res.Items[0].ExpectedSource != nil || res.Items[0].LLMUSD != nil {
		t.Fatalf("無來源／未知片長結果不符：res=%+v err=%v", res, err)
	}

	// 6. LibraryError 格式化與 Unwrap
	cause := errors.New("db down")
	le := &LibraryError{Err: cause}
	if !errors.Is(le, cause) || !strings.Contains(le.Error(), "db down") {
		t.Fatalf("LibraryError 異常：%v", le)
	}
}
