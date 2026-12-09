package profile

import (
	"context"
	"slices"
	"testing"
	"time"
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
