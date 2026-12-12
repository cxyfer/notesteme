package profile

import (
	"fmt"
	"maps"
	"slices"
	"time"
)

// language.better_source 的值（SRC-R22）；沒有設定時是 notify（讀取時補上，不寫進快照）。
const (
	BetterSourceNotify = "notify"
	BetterSourceRerun  = "rerun"
	BetterSourceOff    = "off"
)

// stages.<stage>.batch 的值（BATCH-R1）；預設 off。
const (
	BatchAuto = "auto"
	BatchOff  = "off"
)

// stages.summary 的範圍（DIG-R2）。
const (
	summaryMinDuration    = 10 * time.Minute
	summaryMaxDuration    = 6 * time.Hour
	summaryMinInputTokens = 1000
	summaryMaxInputTokens = 200000
)

// 驗證訊息（BATCH-R1、DIG-R1；場景依賴這些句子）。
const (
	msgBatchValue       = "batch 只能是 auto 或 off。"
	msgBatchUnsupported = "這個步驟不支援 batch。"
	msgSummaryPauseOff  = "摘要關閉時不能設定摘要後暫停。"
	// msgBatchNotExecutor 是 executor 寫成 batch 時的訊息（%s 是步驟名稱）。
	msgBatchNotExecutor = "batch 不是 executor；請改用 stages.%s.batch: auto。"
)

func stageSpecs(specs ...fieldSpec) []fieldSpec { return specs }

func checkBatch(v *layerValidator, path string, val any) {
	switch t := val.(type) {
	case nil:
		v.add(path, msgNull)
	case string:
		if t != BatchAuto && t != BatchOff {
			v.add(path, msgBatchValue)
		}
	default:
		v.add(path, msgBatchValue)
	}
}

func (v *layerValidator) rejectBatch(path string, m map[string]any) map[string]any {
	if _, has := m["batch"]; !has {
		return m
	}
	v.add(joinPath(path, "batch"), msgBatchUnsupported)
	rest := maps.Clone(m)
	delete(rest, "batch")
	return rest
}

func (v *layerValidator) checkSummaryPause(path string, m map[string]any) {
	if m["pause_after"] != true {
		return
	}
	exec, has := m["executor"]
	if has && exec == ExecutorOff || !has && v.kind == KindProfile {
		v.add(joinPath(path, "pause_after"), msgSummaryPauseOff)
	}
}

func checkDurationRange(lo, hi time.Duration) func(*layerValidator, string, any) {
	msg := fmt.Sprintf("必須是 %s 到 %s 之間的期間。", shortDuration(lo), shortDuration(hi))
	return func(v *layerValidator, path string, val any) {
		s, ok := val.(string)
		if !ok {
			checkDuration(v, path, val)
			return
		}
		d, err := ParseDuration(s)
		switch {
		case err != nil:
			v.add(path, msgNotDuration)
		case d < lo || d > hi:
			v.add(path, msg)
		}
	}
}

func shortDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

func validBetterSource(s string) bool {
	return s == "" || slices.Contains([]string{BetterSourceNotify, BetterSourceRerun, BetterSourceOff}, s)
}
