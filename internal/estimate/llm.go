package estimate

import (
	"context"
	"math"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/profile"
)

// DataTokensPerSecond 用片長推估字幕資料區塊的 token 數（ING-R8 的 llm_usd）：
// 每秒 6 個 token，約是每分鐘 240 個語音 token（偏快的語速）加上資料區塊的編號與格式。
// 刻意偏高：估價是上限的參考，實際金額以處理時的帳本為準。
const DataTokensPerSecond = 6

// LLMEstimate 是一部影音 LLM 費用的估算結果。
type LLMEstimate struct {
	USD     cost.Micro
	Unknown int // 無法估算的付費步驟數
}

// usesLLMEngine 回報該步驟與 executor 是否走 token 計價的 LLM 引擎（與 internal/pipeline 一致）。
func usesLLMEngine(stage, executor string) bool {
	if executor != profile.ExecutorAPI {
		return false
	}
	switch stage {
	case profile.StageSegment, profile.StageCorrect, profile.StageTranslate, profile.StageProofread, profile.StageSummary, profile.StageChapters:
		return true
	}
	return false
}

// EstimateLLM 估算一部影音從頭處理到最後一個步驟的 LLM 費用：
// 每個步驟依生效設定解析 executor（profile.ResolveExecutor），只有 api 的 LLM 步驟計費；每個 chunk 依 COST-R5 估算
// （輸入＝prompt 加資料區塊，輸出＝資料區塊的 1.2 倍），單價依 COST-R2。
func EstimateLLM(ctx context.Context, h Host, eff profile.Effective, sc profile.StageContext, title string, durationS *float64) (LLMEstimate, error) {
	var out LLMEstimate
	for _, stage := range profile.Stages {
		res, err := h.ResolveExecutor(eff, stage, sc)
		if err != nil {
			return LLMEstimate{}, err
		}
		if res.Skip || (stage == profile.StageFrames && res.Executor == profile.ExecutorAgent) {
			continue
		}
		switch {
		case res.Executor != profile.ExecutorAPI:
			// local、opencc、rules 不花錢；agent 由 Agent 自己的帳號計費（COST-R3）。
		case usesLLMEngine(stage, res.Executor):
			n := 1
			if stage == profile.StageTranslate || stage == profile.StageProofread {
				n = LLMTargets(eff, sc)
			}
			if n == 0 {
				continue
			}
			e, err := EstimateLLMStageFromDuration(ctx, h, eff, stage, title, durationS)
			if err != nil {
				return LLMEstimate{}, err
			}
			out.USD += e.USD * cost.Micro(n)
			out.Unknown += e.Unknown * n
		default:
			out.Unknown++
		}
	}
	return out, nil
}

// LLMTargets 是 translate／proofread 要呼叫 LLM 的目標數（翻譯與在地化；OpenCC 轉換、相同語言、平台字幕不算）。
func LLMTargets(eff profile.Effective, sc profile.StageContext) int {
	lang, err := eff.Language()
	if err != nil {
		return 1
	}
	n := 0
	for _, t := range profile.PlanTargets(sc.SourceLang, lang) {
		if t.Kind == profile.TargetTranslate || t.Kind == profile.TargetLocalize {
			n++
		}
	}
	return n
}

// EstimateLLMStageFromDuration 估算一個 LLM 步驟：資料區塊的 token 數用片長推估，依 llm.chunk.max_tokens 切成 chunk，
// 每個 chunk 的輸入再加上 prompt（與標題）的 token 數。
func EstimateLLMStageFromDuration(ctx context.Context, h Host, eff profile.Effective, stage, title string, durationS *float64) (LLMEstimate, error) {
	costSvc := h.Cost()
	if costSvc == nil || durationS == nil || !(*durationS > 0) || math.IsInf(*durationS, 0) {
		return LLMEstimate{Unknown: 1}, nil
	}
	cfg, err := eff.Stage(stage)
	if err != nil {
		return LLMEstimate{}, err
	}
	settings, err := eff.LLM()
	if err != nil {
		return LLMEstimate{}, err
	}
	promptTokens := llm.EstimateText(title)
	if body, err := h.StagePromptBody(ctx, cfg); err == nil {
		promptTokens += llm.EstimateText(body)
	} else if ctx.Err() != nil {
		return LLMEstimate{}, ctx.Err()
	}
	data := int(math.Ceil(*durationS * DataTokensPerSecond))
	chunks := max(1, int(math.Ceil(float64(data)/float64(max(settings.Chunk.MaxTokens, 1)))))
	call := cost.Call{
		Stage: stage, Provider: cfg.Provider, Model: cfg.Model, CustomBase: h.CustomBase(cfg.Provider),
		InputTokens: data + chunks*promptTokens,
		Output:      (data*12 + 9) / 10, // COST-R5：資料區塊的 1.2 倍，無條件進位
	}
	est, priced, err := costSvc.Estimate(ctx, h.ReadRepo(), call)
	if err != nil {
		return LLMEstimate{}, err
	}
	if !priced && !costSvc.Estimated(stage) {
		return LLMEstimate{Unknown: 1}, nil
	}
	if costSvc.Estimated(stage) {
		// 測試控制的估算是「每個任務」的金額（steps.md 4.19），每個 chunk 一個任務。
		est *= cost.Micro(chunks)
	}
	return LLMEstimate{USD: est}, nil
}

// ContextFor 是估價時的步驟情境：還沒有字幕，原文語言與章節數用 Probe 的結果。
func ContextFor(platform, sourceLang string, manual bool, chapters int, audioOnly bool) profile.StageContext {
	return profile.StageContext{SourceLang: sourceLang, ManualCaptions: manual, Platform: platform, PlatformChapters: chapters, AudioOnly: audioOnly}
}
