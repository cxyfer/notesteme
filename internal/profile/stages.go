// Package profile 定義處理方案（profile）、分層設定合併、schema 驗證與步驟規格的純淨領域模型。
// 本套件不依賴資料庫、HTTP、外部行程或佇列，確保設定驗證與快照計算為完全純函式。
package profile

import "slices"

// pipeline 的步驟，依執行順序（plan 第 5 節、ADR-0020、ADR-0021）。
const (
	StageMetadata     = "metadata"
	StageTranscript   = "transcript"
	StageNormalize    = "normalize"
	StageSummary      = "summary"
	StageSegment      = "segment"
	StageCorrect      = "correct"
	StageTranslate    = "translate"
	StageProofread    = "proofread"
	StageSponsorBlock = "sponsorblock"
	StageChapters     = "chapters"
	StageFrames       = "frames"
	StageNote         = "note"
	StagePublish      = "publish"
)

// Stages 是步驟的執行順序（ADR-0020、ADR-0021）。
var Stages = []string{
	StageMetadata, StageTranscript, StageNormalize, StageSummary, StageSegment, StageCorrect, StageTranslate, StageProofread,
	StageSponsorBlock, StageChapters, StageFrames, StageNote, StagePublish,
}

// 步驟的 executor（stage_runs.executor、來源紀錄的 executor）。
const (
	ExecutorLocal  = "local" // 確定性步驟（M1 已經寫成 "local"）
	ExecutorAPI    = "api"
	ExecutorAgent  = "agent"
	ExecutorOff    = "off"
	ExecutorOpenCC = "opencc" // 只用於 translate
	ExecutorRules  = "rules"  // 只用於 frames 的規則選圖（FRM-R1）
)

// skipped 的原因，寫在 stage_runs.block_reason。
// not_applicable 見 pipeline/publish.go（SkipNotApplicable）。
const (
	SkipCancelled        = "cancelled"         // 取消或被較新的重跑取代（PIPE-R15）
	SkipOff              = "off"               // executor: off（PRF-R6）
	SkipNotConfigured    = "not_configured"    // api 沒有 provider 或 model（X1 選項 C）
	SkipNoOutputs        = "no_outputs"        // publish 沒有任何輸出目標
	SkipSameLanguage     = "same_language"     // translate 的每個目標都與原文相同（TRN-R10）
	SkipManualCaptions   = "manual_captions"   // 來源是人工字幕，segment 預設略過（SEG-R1）
	SkipPlatformChapters = "platform_chapters" // 平台已有 2 個以上的章節（CHAP-R1）
	SkipAudioOnly        = "audio_only"        // 沒有影像串流（FRM-R1）
	SkipGemini           = "gemini"            // stages.note.engine 為 gemini（GEM-R2）
	SkipTooLong          = "too_long"          // 片長或估算的輸入超過 summary 的上限（DIG-R2）
	SkipNotImplemented   = "not_implemented"   // 此 (stage, executor) 組合尚未支援（例如 frames + agent，FRM F6）
)

// StageSpec 是單一 pipeline 步驟的宣告式規格，作為 executor、batch、預設值與 impl_version 的單一真相來源。
type StageSpec struct {
	Name               string
	Order              int
	IsLLM              bool     // M2 的核心 LLM 步驟（segment、correct、translate；會寫入預設快照）
	Configurable       bool     // stages 區段允許設定的步驟
	SupportsBatch      bool     // 是否支援 stages.<stage>.batch（BATCH-R1）
	DefaultExecutor    string   // 讀取設定時的預設 executor；空字串表示無 executor 欄位
	AllowedExecutors   []string // 允許設定的 executor；nil 表示確定性步驟不可設定 executor
	DefaultImplVersion int      // 演算法預設 impl_version（>= 1）
}

// stageSpecsList 依 Stages 順序宣告全部步驟的規格。
var stageSpecsList = []StageSpec{
	{Name: StageMetadata, Order: 0, DefaultImplVersion: 1},
	{Name: StageTranscript, Order: 1, DefaultImplVersion: 1},
	{Name: StageNormalize, Order: 2, DefaultImplVersion: 1},
	{
		Name: StageSummary, Order: 3, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorOff, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{
		Name: StageSegment, Order: 4, IsLLM: true, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorAPI, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{
		Name: StageCorrect, Order: 5, IsLLM: true, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorAPI, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{
		Name: StageTranslate, Order: 6, IsLLM: true, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorAPI, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff, ExecutorOpenCC}, DefaultImplVersion: 1,
	},
	{
		Name: StageProofread, Order: 7, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorOff, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{Name: StageSponsorBlock, Order: 8, Configurable: true, DefaultImplVersion: 1},
	{
		Name: StageChapters, Order: 9, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorAPI, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{
		Name: StageFrames, Order: 10, Configurable: true, SupportsBatch: false,
		DefaultExecutor: ExecutorOff, AllowedExecutors: []string{ExecutorRules, ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{
		Name: StageNote, Order: 11, Configurable: true, SupportsBatch: true,
		DefaultExecutor: ExecutorAPI, AllowedExecutors: []string{ExecutorAPI, ExecutorAgent, ExecutorOff}, DefaultImplVersion: 1,
	},
	{Name: StagePublish, Order: 12, DefaultImplVersion: 1},
}

var stageSpecByName = func() map[string]StageSpec {
	m := make(map[string]StageSpec, len(stageSpecsList))
	for _, s := range stageSpecsList {
		m[s.Name] = s
	}
	return m
}()

// Spec 回傳步驟的宣告式規格。
func Spec(stage string) (StageSpec, bool) {
	s, ok := stageSpecByName[stage]
	return s, ok
}

// IsLLMStage 回報步驟是不是 M2 核心 LLM 步驟（ADR-0002）。
func IsLLMStage(stage string) bool {
	s, _ := Spec(stage)
	return s.IsLLM
}

// StageExecutors 回傳步驟可以設定的 executor；確定性步驟回傳 nil（不能設定）。
func StageExecutors(stage string) []string {
	s, ok := Spec(stage)
	if !ok || len(s.AllowedExecutors) == 0 {
		return nil
	}
	return slices.Clone(s.AllowedExecutors)
}

// DefaultImplVersion 回傳步驟宣告的預設 impl_version。
func DefaultImplVersion(stage string) int {
	s, _ := Spec(stage)
	return s.DefaultImplVersion
}

// ValidStage 回報 name 是不是 pipeline 的步驟。
func ValidStage(name string) bool {
	_, ok := Spec(name)
	return ok
}

// NextStage 回傳 stage 的下一個步驟；until 之後的步驟不建立（PIPE-R1）。
// until 為空代表做到最後。沒有下一個步驟時 ok 為 false。
func NextStage(stage, until string) (next string, ok bool) {
	i := slices.Index(Stages, stage)
	if i < 0 || i+1 >= len(Stages) {
		return "", false
	}
	if until != "" && i >= slices.Index(Stages, until) {
		return "", false
	}
	return Stages[i+1], true
}

// configurableStages 是 stages 底下可以設定的步驟（依 Stages 順序）。
var configurableStages = func() []string {
	var out []string
	for _, s := range stageSpecsList {
		if s.Configurable {
			out = append(out, s.Name)
		}
	}
	return out
}()

// BatchStages 是可以設定 batch 的步驟（BATCH-R1）。
var BatchStages = func() []string {
	var out []string
	for _, s := range stageSpecsList {
		if s.SupportsBatch {
			out = append(out, s.Name)
		}
	}
	return out
}()
