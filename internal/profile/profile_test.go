package profile

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/transcript"
)

// TestEveryStageHasSpec 確保 Stages 中的每一個步驟都在 StageSpec 表有完整且一致的宣告。
func TestEveryStageHasSpec(t *testing.T) {
	if len(stageSpecsList) != len(Stages) {
		t.Fatalf("stageSpecsList 長度 %d 與 Stages 長度 %d 不符", len(stageSpecsList), len(Stages))
	}
	for i, name := range Stages {
		spec, ok := Spec(name)
		if !ok {
			t.Fatalf("步驟 %q 缺少 StageSpec", name)
		}
		if spec.Order != i {
			t.Errorf("步驟 %q Order = %d，預期 %d", name, spec.Order, i)
		}
		if spec.DefaultImplVersion < 1 {
			t.Errorf("步驟 %q DefaultImplVersion = %d，必須 >= 1", name, spec.DefaultImplVersion)
		}
		if spec.SupportsBatch && !spec.Configurable {
			t.Errorf("步驟 %q 支援 batch 但 Configurable 為 false", name)
		}
		if spec.DefaultExecutor != "" && !slices.Contains(spec.AllowedExecutors, spec.DefaultExecutor) {
			t.Errorf("步驟 %q DefaultExecutor=%q 不在 AllowedExecutors=%v 中", name, spec.DefaultExecutor, spec.AllowedExecutors)
		}
	}
}

func TestParseDurationAndValidLang(t *testing.T) {
	valid := map[string]time.Duration{
		"10m":   10 * time.Minute,
		"24h":   24 * time.Hour,
		"2d":    48 * time.Hour,
		"1d12h": 36 * time.Hour,
	}
	for in, want := range valid {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = (%v, %v)，預期 (%v, nil)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", " 10m", "0s", "-5m", "+5m", "0d", "1d-1h", "bad"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) 應該回傳錯誤", bad)
		}
	}
	for _, lang := range []string{"en", "zh-Hant-TW", "ja"} {
		if !validLang(lang) {
			t.Errorf("validLang(%q) 應該為 true", lang)
		}
	}
	for _, bad := range []string{"", "1", "zh_TW", "a-b"} {
		if validLang(bad) {
			t.Errorf("validLang(%q) 應該為 false", bad)
		}
	}
}

func TestValidateLayerAndBuildEffective(t *testing.T) {
	// 完整處理方案缺少 provider/model 應被拒絕；frames + agent 應被拒絕；summary off + pause_after 應被拒絕。
	errs := ValidateLayer(context.Background(), map[string]any{
		"stages": map[string]any{
			StageSegment: map[string]any{"executor": ExecutorAPI},
			StageFrames:  map[string]any{"executor": ExecutorAgent},
			StageSummary: map[string]any{"executor": ExecutorOff, "pause_after": true},
		},
	}, KindProfile, ValidateDeps{Providers: BuiltinProviders{}})
	if len(errs) < 4 {
		t.Fatalf("預期至少 4 個驗證錯誤，收到 %v", errs)
	}

	eff, err := BuildEffective(map[string]any{
		"stages": map[string]any{
			StageSegment: map[string]any{"executor": ExecutorOff},
		},
	})
	if err != nil {
		t.Fatalf("BuildEffective: %v", err)
	}
	sha1, raw, err := eff.Snapshot()
	if err != nil || sha1 == "" || raw == "" {
		t.Fatalf("Snapshot 失敗：%v", err)
	}
	parsed, err := ParseEffective(raw)
	if err != nil {
		t.Fatalf("ParseEffective: %v", err)
	}
	sha2, _, err := parsed.Snapshot()
	if err != nil || sha1 != sha2 {
		t.Fatalf("Snapshot round-trip 不一致：%s vs %s (%v)", sha1, sha2, err)
	}
}

func TestEffectiveAccessorsAndValidation(t *testing.T) {
	// Language.Validate 與錯誤路徑。
	badLangs := []Language{
		{},
		{Targets: []string{""}},
		{Targets: []string{"en"}, CaptionPriority: []transcript.Rule{{Kind: transcript.KindManual}}},
		{Targets: []string{"en"}, CaptionPriority: []transcript.Rule{{Lang: "en", Kind: "other"}}},
		{Targets: []string{"en"}, Fallback: []string{""}},
		{Targets: []string{"en"}, VariantStrategy: "bad"},
		{Targets: []string{"en"}, BetterSource: "bad"},
	}
	for i, l := range badLangs {
		if err := l.Validate(); err == nil {
			t.Errorf("badLangs[%d] 預期驗證失敗", i)
		}
	}

	eff, err := BuildEffective(map[string]any{
		"supadata": map[string]any{"mode": "native"},
		"llm": map[string]any{
			"chunk":                  map[string]any{"max_tokens": 2000, "overlap_cues": 2, "context_cues": 4},
			"max_validation_retries": 3,
		},
		"glossary": []any{"OpenTelemetry", "SQLite"},
		"agent": map[string]any{
			"max_claims": float64(2), "lease": "15m", "timeout": "2d",
			"on_timeout": OnTimeoutNotify, "on_validation_failure": OnValidationFallbackAPI,
		},
		"timing": map[string]any{"split_timing": SplitFree, "split_timing_audio": SplitAudioNever},
		"subtitle_rules": map[string]any{
			"cjk": map[string]any{"max_chars_per_line": 18, "max_lines": 2, "min_duration": "1s", "max_duration": "6s"},
		},
		"stages": map[string]any{
			StageSponsorBlock: map[string]any{"enabled": false, "categories": []string{"sponsor"}},
			StageSegment:      map[string]any{"on_manual": OnManualRun},
		},
		"outputs": []any{map[string]any{"target": "sidecar"}},
	})
	if err != nil {
		t.Fatalf("BuildEffective：%v", err)
	}
	if llmCfg, err := eff.LLM(); err != nil || llmCfg.Chunk.MaxTokens != 2000 || llmCfg.MaxValidationRetries != 3 {
		t.Fatalf("LLM() = %+v, %v", llmCfg, err)
	}
	if got := eff.Glossary(); !slices.Equal(got, []string{"OpenTelemetry", "SQLite"}) {
		t.Fatalf("Glossary() = %v", got)
	}
	if ag, err := eff.Agent(); err != nil || ag.MaxClaims != 2 || ag.Lease != 15*time.Minute || ag.Timeout != 48*time.Hour || ag.OnTimeout != OnTimeoutNotify {
		t.Fatalf("Agent() = %+v, %v", ag, err)
	}
	if tm, err := eff.Timing(); err != nil || tm.SplitTiming != SplitFree || tm.SplitTimingAudio != SplitAudioNever {
		t.Fatalf("Timing() = %+v, %v", tm, err)
	}
	if sr, err := eff.SubtitleRules(subtitle.ScriptCJK); err != nil || sr.MaxCharsPerLine != 18 || sr.MaxDurationMS != 6000 {
		t.Fatalf("SubtitleRules() = %+v, %v", sr, err)
	}
	if sb, err := eff.SponsorBlock(); err != nil || sb.Enabled || !slices.Equal(sb.Categories, []string{"sponsor"}) {
		t.Fatalf("SponsorBlock() = %+v, %v", sb, err)
	}
	if eff.SegmentOnManual() != OnManualRun {
		t.Fatalf("SegmentOnManual = %q", eff.SegmentOnManual())
	}
	if outs, err := eff.Outputs(); err != nil || len(outs) != 1 {
		t.Fatalf("Outputs() = %v, %v", outs, err)
	}
	if _, ok := NextStage(StageMetadata, ""); !ok {
		t.Fatal("NextStage(metadata) 應存在")
	}
	if _, ok := NextStage(StagePublish, ""); ok {
		t.Fatal("NextStage(publish) 不應有下一步")
	}
	if _, ok := NextStage(StageNormalize, StageNormalize); ok {
		t.Fatal("到達 until 時不應有下一步")
	}
	if s1, s2 := ParamsSHA(map[string]any{"a": 1, "b": 2}), ParamsSHA(map[string]any{"b": 2, "a": 1}); s1 == "" || s1 != s2 {
		t.Fatalf("ParamsSHA 必須為決定性且與 map key 順序無關：%s vs %s", s1, s2)
	}

	// 無效設定應回傳錯誤。
	if _, err := (Effective{"agent": map[string]any{"lease": "bad"}}).Agent(); err == nil {
		t.Error("無效 agent.lease 應失敗")
	}
	if _, err := (Effective{"agent": map[string]any{"on_timeout": "bad"}}).Agent(); err == nil {
		t.Error("無效 agent.on_timeout 應失敗")
	}
	if _, err := (Effective{"agent": map[string]any{"on_validation_failure": "bad"}}).Agent(); err == nil {
		t.Error("無效 agent.on_validation_failure 應失敗")
	}
	if _, err := (Effective{"timing": map[string]any{"split_timing": "bad"}}).Timing(); err == nil {
		t.Error("無效 timing.split_timing 應失敗")
	}
	if _, err := (Effective{"timing": map[string]any{"split_timing_audio": "bad"}}).Timing(); err == nil {
		t.Error("無效 timing.split_timing_audio 應失敗")
	}
	if _, err := (Effective{"subtitle_rules": map[string]any{"cjk": map[string]any{"max_lines": 0.5}}}).SubtitleRules(subtitle.ScriptCJK); err == nil {
		t.Error("非整數 max_lines 應失敗")
	}
	if _, err := (Effective{"subtitle_rules": map[string]any{"cjk": map[string]any{"max_duration": "bad"}}}).SubtitleRules(subtitle.ScriptCJK); err == nil {
		t.Error("無效 max_duration 應失敗")
	}
	if _, err := (Effective{"supadata": map[string]any{"mode": "bad"}}).Language(); err == nil {
		t.Error("無效 supadata.mode 應失敗")
	}
	if _, err := BuildEffective(map[string]any{"stages": map[string]any{"unknown": map[string]any{}}}); err == nil {
		t.Error("未知步驟應失敗")
	}
	if _, err := BuildEffective(map[string]any{"outputs": "not-list"}); err == nil {
		t.Error("非陣列 outputs 應失敗")
	}
}
