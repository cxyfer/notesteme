package pipeline

import (
	"fmt"

	"github.com/cxyfer/notesteme/internal/profile"
)

// 處理方案與設定模型已抽離至純淨套件 internal/profile；
// 本檔保留既有型別別名與常數匯出，讓既有呼叫端維持零破壞相容。

// 步驟名稱常數。
const (
	StageMetadata     = profile.StageMetadata
	StageTranscript   = profile.StageTranscript
	StageNormalize    = profile.StageNormalize
	StageSummary      = profile.StageSummary
	StageSegment      = profile.StageSegment
	StageCorrect      = profile.StageCorrect
	StageTranslate    = profile.StageTranslate
	StageProofread    = profile.StageProofread
	StageSponsorBlock = profile.StageSponsorBlock
	StageChapters     = profile.StageChapters
	StageFrames       = profile.StageFrames
	StageNote         = profile.StageNote
	StagePublish      = profile.StagePublish
)

// 步驟執行器與略過原因常數。
const (
	ExecutorLocal  = profile.ExecutorLocal
	ExecutorAPI    = profile.ExecutorAPI
	ExecutorAgent  = profile.ExecutorAgent
	ExecutorOff    = profile.ExecutorOff
	ExecutorOpenCC = profile.ExecutorOpenCC
	ExecutorRules  = profile.ExecutorRules

	SkipCancelled        = profile.SkipCancelled
	SkipOff              = profile.SkipOff
	SkipNotConfigured    = profile.SkipNotConfigured
	SkipNoOutputs        = profile.SkipNoOutputs
	SkipSameLanguage     = profile.SkipSameLanguage
	SkipManualCaptions   = profile.SkipManualCaptions
	SkipPlatformChapters = profile.SkipPlatformChapters
	SkipAudioOnly        = profile.SkipAudioOnly
	SkipGemini           = profile.SkipGemini
	SkipTooLong          = profile.SkipTooLong
	SkipNotImplemented   = profile.SkipNotImplemented
)

// 設定區段與 schema 常數。
const (
	KindGlobal   = profile.KindGlobal
	KindProfile  = profile.KindProfile
	KindOverride = profile.KindOverride

	NoteEnginePipeline = profile.NoteEnginePipeline
	NoteEngineGemini   = profile.NoteEngineGemini

	BetterSourceNotify = profile.BetterSourceNotify
	BetterSourceRerun  = profile.BetterSourceRerun
	BetterSourceOff    = profile.BetterSourceOff

	BatchAuto = profile.BatchAuto
	BatchOff  = profile.BatchOff

	SplitForbid     = profile.SplitForbid
	SplitWhenNeeded = profile.SplitWhenNeeded
	SplitFree       = profile.SplitFree

	SplitAudioAuto  = profile.SplitAudioAuto
	SplitAudioNever = profile.SplitAudioNever

	OnManualSkip = profile.OnManualSkip
	OnManualRun  = profile.OnManualRun

	DefaultAgentMaxClaims   = profile.DefaultAgentMaxClaims
	DefaultAgentLease       = profile.DefaultAgentLease
	DefaultAgentTimeout     = profile.DefaultAgentTimeout
	OnTimeoutFallbackAPI    = profile.OnTimeoutFallbackAPI
	OnTimeoutNotify         = profile.OnTimeoutNotify
	OnValidationRequeue     = profile.OnValidationRequeue
	OnValidationFallbackAPI = profile.OnValidationFallbackAPI

	maxNoteTitleLang  = profile.MaxNoteTitleLang
	msgGeminiOnlyNote = profile.MsgGeminiOnlyNote
)

// 共享型別別名（與 internal/profile 為完全相同型別）。
type (
	LayerKind            = profile.LayerKind
	ValidateDeps         = profile.ValidateDeps
	ProviderCatalog      = profile.ProviderCatalog
	BuiltinProviders     = profile.BuiltinProviders
	ProviderTypes        = profile.ProviderTypes
	OutputCatalog        = profile.OutputCatalog
	PromptResolver       = profile.PromptResolver
	ResolvedPrompt       = profile.ResolvedPrompt
	InvalidError         = profile.InvalidError
	Language             = profile.Language
	SupadataParams       = profile.SupadataParams
	Effective            = profile.Effective
	StageConfig          = profile.StageConfig
	SponsorBlockSettings = profile.SponsorBlockSettings
	LLMSettings          = profile.LLMSettings
	AgentSettings        = profile.AgentSettings
	TimingSettings       = profile.TimingSettings
)

// 共享變數與函式轉接。
var (
	Stages                        = profile.Stages
	DefaultSponsorBlockCategories = profile.DefaultSponsorBlockCategories
	ErrPromptNotFound             = profile.ErrPromptNotFound
	ErrPromptVersionNotFound      = profile.ErrPromptVersionNotFound

	IsLLMStage      = profile.IsLLMStage
	StageExecutors  = profile.StageExecutors
	ValidStage      = profile.ValidStage
	ValidateLayer   = profile.ValidateLayer
	DefaultLanguage = profile.DefaultLanguage
	BuildEffective  = profile.BuildEffective
	ParseEffective  = profile.ParseEffective

	batchStages        = profile.BatchStages
	stageCommonFields  = profile.StageCommonFields
	defaultImplVersion = profile.DefaultImplVersion
	nextStage          = profile.NextStage
	invalidFields      = profile.InvalidFields
	paramsSHA          = profile.ParamsSHA
)

// invalidf 建立不含欄位列表的 *InvalidError；保留函式形式供 apierr 靜態檢查追蹤 pipeline 內所有呼叫點。
func invalidf(format string, a ...any) *InvalidError {
	return &InvalidError{Msg: fmt.Sprintf(format, a...)}
}
