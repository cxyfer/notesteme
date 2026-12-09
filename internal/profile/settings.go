package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/transcript"
)

// 切 chunk 與驗證重試的預設值（LLM-R1、R2、R5）。
const (
	DefaultMaxTokens            = 4000
	DefaultOverlapCues          = 3
	DefaultContextCues          = 5
	DefaultMaxValidationRetries = 2
)

// ChunkParams 是 llm.chunk 的設定。
type ChunkParams struct {
	MaxTokens   int `json:"max_tokens"`
	OverlapCues int `json:"overlap_cues"`
	ContextCues int `json:"context_cues"`
}

// DefaultChunkParams 回傳 llm.chunk 的預設值。
func DefaultChunkParams() ChunkParams {
	return ChunkParams{MaxTokens: DefaultMaxTokens, OverlapCues: DefaultOverlapCues, ContextCues: DefaultContextCues}
}

// LLMSettings 是 llm 區段中處理方案可以設定的部分（llm.chunk、llm.max_validation_retries）。
type LLMSettings struct {
	Chunk                ChunkParams
	MaxValidationRetries int
}

// agent 區段的預設值與策略值（AGT-R4、R9）。
const (
	DefaultAgentMaxClaims   = 4
	DefaultAgentLease       = 10 * time.Minute
	DefaultAgentTimeout     = 24 * time.Hour
	OnTimeoutFallbackAPI    = "fallback_api"
	OnTimeoutNotify         = "notify"
	OnValidationRequeue     = "requeue"
	OnValidationFallbackAPI = "fallback_api"
)

// AgentSettings 是 agent 區段（AGT 的「處理方案」介面）。
type AgentSettings struct {
	MaxClaims           int
	Lease               time.Duration
	Timeout             time.Duration
	OnTimeout           string
	OnValidationFailure string
}

// timing.split_timing、timing.split_timing_audio 與 stages.segment.on_manual 的值。
const (
	SplitForbid     = "forbid"
	SplitWhenNeeded = "when_needed"
	SplitFree       = "free"

	SplitAudioAuto  = "auto"
	SplitAudioNever = "never"

	OnManualSkip = "skip"
	OnManualRun  = "run"
)

// TimingSettings 是 timing 區段（SEG-R7、R9）；沒有設定時是 when_needed 與 auto。
type TimingSettings struct {
	SplitTiming      string `json:"split_timing"`
	SplitTimingAudio string `json:"split_timing_audio"`
}

// Language 是 language 設定區段（plan 第 7 節）。
type Language struct {
	Targets                 []string          `json:"targets"`
	CaptionPriority         []transcript.Rule `json:"caption_priority"`
	AllowPlatformTranslated bool              `json:"allow_platform_translated"`
	Fallback                []string          `json:"fallback"`
	VariantStrategy         string            `json:"variant_strategy"`
	// BetterSource 是 language.better_source（SRC-R22，M4）：notify、rerun 或 off；空字串代表沒有設定（notify）。
	BetterSource string `json:"better_source,omitempty"`
	// Supadata 是 supadata 區段的生效值。它不屬於 language 區段（所以不序列化）。
	Supadata SupadataParams `json:"-"`
	// Glossary 是合併後的詞彙表（COR-R4）。它不屬於 language 區段（所以不序列化）。
	Glossary []string `json:"-"`
}

// SupadataParams 是 supadata 設定區段：影響結果的參數，所以也是快取鍵的一部分。
type SupadataParams struct {
	Mode string `json:"mode"`
}

// DefaultLanguage 是內建的預設值（plan 第 7 節、SRC-R3）。
func DefaultLanguage() Language {
	return Language{
		Targets: []string{"zh-Hant-TW"},
		CaptionPriority: []transcript.Rule{
			{Lang: transcript.OriginalLang, Kind: transcript.KindManual},
			{Lang: transcript.OriginalLang, Kind: transcript.KindAuto},
			{Lang: "zh-Hans", Kind: transcript.KindManual},
		},
		AllowPlatformTranslated: false,
		Fallback:                []string{"supadata", "groq"},
		VariantStrategy:         "convert",
	}
}

// Validate 檢查設定值；錯誤是 *InvalidError。
func (l Language) Validate() error {
	if len(l.Targets) == 0 {
		return Invalidf("language.targets 至少要有一個目標語言。")
	}
	for _, t := range l.Targets {
		if t == "" {
			return Invalidf("language.targets 不可以有空的語言。")
		}
	}
	for i, r := range l.CaptionPriority {
		if r.Lang == "" {
			return Invalidf("language.caption_priority 第 %d 項沒有 lang。", i+1)
		}
		if r.Kind != transcript.KindManual && r.Kind != transcript.KindAuto {
			return Invalidf("language.caption_priority 第 %d 項的 kind 必須是 manual 或 auto。", i+1)
		}
	}
	for _, f := range l.Fallback {
		if f == "" {
			return Invalidf("language.fallback 不可以有空的來源。")
		}
	}
	if !slices.Contains([]string{"", "convert", "localize"}, l.VariantStrategy) {
		return Invalidf("language.variant_strategy 必須是 convert 或 localize。")
	}
	if !validBetterSource(l.BetterSource) {
		return Invalidf("language.better_source 必須是 notify、rerun 或 off。")
	}
	return nil
}

// Effective 是合併後的生效設定：內建預設 → 全域設定 → 處理方案 → 頻道 → 單次覆寫。
type Effective map[string]any

// BuildEffective 依序合併 layers（後面的優先）並驗證。內建預設一律在最前面。
func BuildEffective(layers ...map[string]any) (Effective, error) {
	defaults, err := toMap(DefaultLanguage())
	if err != nil {
		return nil, err
	}
	eff := Effective{
		"language": defaults, "supadata": map[string]any{"mode": supadataModeAuto},
		"stages": defaultStages(), "outputs": []any{},
	}
	for _, l := range layers {
		eff = Effective(Merge(eff, l))
	}
	lang, err := eff.Language()
	if err != nil {
		return nil, err
	}
	if err := lang.Validate(); err != nil {
		return nil, err
	}
	if err := eff.validateStages(); err != nil {
		return nil, err
	}
	if _, err := eff.Outputs(); err != nil {
		return nil, err
	}
	return eff, nil
}

func defaultStageConfig(stage string) StageConfig {
	spec, ok := stageSpecByName[stage]
	if !ok || spec.DefaultExecutor == "" {
		return StageConfig{}
	}
	return StageConfig{Executor: spec.DefaultExecutor, Prompt: stage + "-default"}
}

func defaultStages() map[string]any {
	out := map[string]any{}
	for _, s := range Stages {
		if IsLLMStage(s) {
			c := defaultStageConfig(s)
			out[s] = map[string]any{"executor": c.Executor, "prompt": c.Prompt}
		}
	}
	return out
}

// Language 取出 language 區段。不認識的欄位視為錯誤，避免拼錯的設定被默默忽略。
func (e Effective) Language() (Language, error) {
	b, err := json.Marshal(e["language"])
	if err != nil {
		return Language{}, err
	}
	var l Language
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return Language{}, Invalidf("language 設定不正確：%v", err)
	}
	if l.Supadata, err = e.supadata(); err != nil {
		return Language{}, err
	}
	return l, nil
}

func (e Effective) supadata() (SupadataParams, error) {
	p := SupadataParams{Mode: supadataModeAuto}
	raw, ok := e["supadata"]
	if !ok {
		return p, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return p, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, Invalidf("supadata 設定不正確：%v", err)
	}
	if !validSupadataMode(p.Mode) {
		return p, Invalidf("supadata.mode 必須是 %s、%s 或 %s。", supadataModeNative, supadataModeGenerate, supadataModeAuto)
	}
	return p, nil
}

// StageConfig 是 stages.<stage> 的通用欄位（PRF-R1、LLM 介面）。
type StageConfig struct {
	Executor      string `json:"executor,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Model         string `json:"model,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
	PromptVersion int    `json:"prompt_version,omitempty"`
	PromptSHA256  string `json:"prompt_sha256,omitempty"`
}

// Stage 取出 stages.<stage>。快照沒有這個區段或沒有這個步驟時，回傳內建預設值。
func (e Effective) Stage(stage string) (StageConfig, error) {
	cfg := defaultStageConfig(stage)
	all, err := e.stages()
	if err != nil || all == nil {
		return cfg, err
	}
	entry, ok := all[stage]
	if !ok {
		return cfg, nil
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return cfg, err
	}
	var got StageConfig
	if err := json.Unmarshal(b, &got); err != nil {
		return cfg, Invalidf("stages.%s 設定不正確：%v", stage, err)
	}
	if got.Executor != "" {
		cfg.Executor = got.Executor
	}
	if got.Prompt != "" {
		cfg.Prompt = got.Prompt
	}
	cfg.Provider, cfg.Model = got.Provider, got.Model
	cfg.PromptVersion, cfg.PromptSHA256 = got.PromptVersion, got.PromptSHA256
	return cfg, nil
}

func (e Effective) validateStages() error {
	all, err := e.stages()
	if err != nil || all == nil {
		return err
	}
	for stage := range all {
		if stage == StageSponsorBlock {
			if _, err := e.SponsorBlock(); err != nil {
				return err
			}
			continue
		}
		if !slices.Contains(configurableStages, stage) {
			return Invalidf("stages 的步驟必須是 %s 其中之一，收到 %q。", strings.Join(configurableStages, "、"), stage)
		}
		cfg, err := e.Stage(stage)
		if err != nil {
			return err
		}
		if !slices.Contains(StageExecutors(stage), cfg.Executor) {
			return Invalidf("stages.%s.executor 必須是 %s 其中之一，收到 %q。", stage, strings.Join(StageExecutors(stage), "、"), cfg.Executor)
		}
	}
	return nil
}

// SponsorBlockSettings 是 stages.sponsorblock（SPB-R1、R3）。
type SponsorBlockSettings struct {
	Enabled    bool
	Categories []string
}

// DefaultSponsorBlockCategories 是 stages.sponsorblock.categories 的預設值（SPB-R3、B4）。
var DefaultSponsorBlockCategories = []string{"sponsor", "selfpromo", "interaction"}

// SponsorBlock 取出 stages.sponsorblock；沒有設定時是預設值（enabled: true、預設類別）。
func (e Effective) SponsorBlock() (SponsorBlockSettings, error) {
	out := SponsorBlockSettings{Enabled: true, Categories: slices.Clone(DefaultSponsorBlockCategories)}
	all, err := e.stages()
	if err != nil || all == nil {
		return out, err
	}
	entry, ok := all[StageSponsorBlock]
	if !ok {
		return out, nil
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return out, err
	}
	var got struct {
		Enabled    *bool    `json:"enabled"`
		Categories []string `json:"categories"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		return out, Invalidf("stages.sponsorblock 設定不正確：%v", err)
	}
	if got.Enabled != nil {
		out.Enabled = *got.Enabled
	}
	if got.Categories != nil {
		out.Categories = got.Categories
	}
	return out, nil
}

func (e Effective) stages() (map[string]any, error) {
	raw, ok := e["stages"]
	if !ok || raw == nil {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil || all == nil {
		return nil, Invalidf("stages 必須是物件。")
	}
	out := make(map[string]any, len(all))
	for stage, rawEntry := range all {
		var entry map[string]any
		if err := json.Unmarshal(rawEntry, &entry); err != nil || entry == nil {
			return nil, Invalidf("stages.%s 必須是物件。", stage)
		}
		out[stage] = entry
	}
	return out, nil
}

// StagesMap 取出 stages 區段的 map 副本（供 pipeline 讀取步驟專屬欄位）。
func (e Effective) StagesMap() (map[string]any, error) {
	return e.stages()
}

// Outputs 取出 outputs（陣列）。沒有這個區段時回傳空陣列。
func (e Effective) Outputs() ([]map[string]any, error) {
	raw, ok := e["outputs"]
	if !ok || raw == nil {
		return []map[string]any{}, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var list []any
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, Invalidf("outputs 必須是陣列。")
	}
	out := make([]map[string]any, 0, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, Invalidf("outputs 第 %d 項必須是物件。", i+1)
		}
		out = append(out, m)
	}
	return out, nil
}

// LLM 取出 llm 區段，沒有設定的欄位用預設值（LLM-R1、R5）。
func (e Effective) LLM() (LLMSettings, error) {
	s := LLMSettings{Chunk: DefaultChunkParams(), MaxValidationRetries: DefaultMaxValidationRetries}
	raw, ok := e["llm"]
	if !ok || raw == nil {
		return s, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return s, err
	}
	var v struct {
		Chunk *struct {
			MaxTokens   *int `json:"max_tokens"`
			OverlapCues *int `json:"overlap_cues"`
			ContextCues *int `json:"context_cues"`
		} `json:"chunk"`
		MaxValidationRetries *int `json:"max_validation_retries"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return s, Invalidf("llm 設定不正確：%v", err)
	}
	if c := v.Chunk; c != nil {
		if c.MaxTokens != nil {
			s.Chunk.MaxTokens = *c.MaxTokens
		}
		if c.OverlapCues != nil {
			s.Chunk.OverlapCues = *c.OverlapCues
		}
		if c.ContextCues != nil {
			s.Chunk.ContextCues = *c.ContextCues
		}
	}
	if v.MaxValidationRetries != nil {
		s.MaxValidationRetries = *v.MaxValidationRetries
	}
	return s, nil
}

// Glossary 取出處理方案的 glossary（字串陣列）；沒有時回傳 nil。
func (e Effective) Glossary() []string {
	list, _ := e["glossary"].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Agent 取出 agent 區段，沒有設定的欄位用預設值。
func (e Effective) Agent() (AgentSettings, error) {
	s := AgentSettings{
		MaxClaims: DefaultAgentMaxClaims, Lease: DefaultAgentLease, Timeout: DefaultAgentTimeout,
		OnTimeout: OnTimeoutFallbackAPI, OnValidationFailure: OnValidationRequeue,
	}
	m, _ := e["agent"].(map[string]any)
	if v, ok := m["max_claims"].(float64); ok && v >= 1 && v == float64(int(v)) {
		s.MaxClaims = int(v)
	}
	for key, dst := range map[string]*time.Duration{"lease": &s.Lease, "timeout": &s.Timeout} {
		raw, ok := m[key].(string)
		if !ok || raw == "" {
			continue
		}
		d, err := ParseDuration(raw)
		if err != nil {
			return s, Invalidf("agent.%s 必須是時間長度（例如 10m、24h）。", key)
		}
		*dst = d
	}
	if v, ok := m["on_timeout"].(string); ok && v != "" {
		if v != OnTimeoutFallbackAPI && v != OnTimeoutNotify {
			return s, Invalidf("agent.on_timeout 不支援 %q。", v)
		}
		s.OnTimeout = v
	}
	if v, ok := m["on_validation_failure"].(string); ok && v != "" {
		if v != OnValidationRequeue && v != OnValidationFallbackAPI {
			return s, Invalidf("agent.on_validation_failure 不支援 %q。", v)
		}
		s.OnValidationFailure = v
	}
	return s, nil
}

// Timing 取出 timing 區段，沒有設定的欄位用預設值。
func (e Effective) Timing() (TimingSettings, error) {
	t := TimingSettings{SplitTiming: SplitWhenNeeded, SplitTimingAudio: SplitAudioAuto}
	m, _ := e["timing"].(map[string]any)
	if v, ok := m["split_timing"].(string); ok && v != "" {
		t.SplitTiming = v
	}
	if v, ok := m["split_timing_audio"].(string); ok && v != "" {
		t.SplitTimingAudio = v
	}
	if !slices.Contains([]string{SplitForbid, SplitWhenNeeded, SplitFree}, t.SplitTiming) {
		return t, Invalidf("timing.split_timing 不支援 %q。", t.SplitTiming)
	}
	if !slices.Contains([]string{SplitAudioAuto, SplitAudioNever}, t.SplitTimingAudio) {
		return t, Invalidf("timing.split_timing_audio 不支援 %q。", t.SplitTimingAudio)
	}
	return t, nil
}

// SubtitleRules 取出 subtitle_rules.<script>，沒有設定的欄位用預設值（subtitle.DefaultRules）。
func (e Effective) SubtitleRules(s subtitle.Script) (subtitle.Rules, error) {
	r := subtitle.DefaultRules(s)
	all, _ := e["subtitle_rules"].(map[string]any)
	m, _ := all[string(s)].(map[string]any)
	ints := map[string]*int{"max_chars_per_line": &r.MaxCharsPerLine, "max_lines": &r.MaxLines}
	for k, dst := range ints {
		switch v := m[k].(type) {
		case nil:
		case float64:
			if v < 1 || v != math.Trunc(v) || v > 10000 {
				return r, Invalidf("subtitle_rules.%s.%s 必須是大於 0 的整數。", s, k)
			}
			*dst = int(v)
		case int:
			*dst = v
		default:
			return r, Invalidf("subtitle_rules.%s.%s 必須是大於 0 的整數。", s, k)
		}
	}
	durs := map[string]*int64{"min_duration": &r.MinDurationMS, "max_duration": &r.MaxDurationMS}
	for k, dst := range durs {
		v, ok := m[k].(string)
		if !ok {
			continue
		}
		d, err := ParseDuration(v)
		if err != nil {
			return r, Invalidf("subtitle_rules.%s.%s 必須是有效期間字串，例如 7s。", s, k)
		}
		*dst = d.Milliseconds()
	}
	return r, nil
}

// SegmentOnManual 回傳 stages.segment.on_manual（SEG-R1）：預設 skip。
func (e Effective) SegmentOnManual() string {
	all, _ := e.stages()
	entry, _ := all[StageSegment].(map[string]any)
	if v, _ := entry["on_manual"].(string); v == OnManualRun {
		return OnManualRun
	}
	return OnManualSkip
}

// Snapshot 回傳快照的內容與它的 sha256。encoding/json 對 map 依 key 排序，所以相同的設定得到相同的結果。
func (e Effective) Snapshot() (sha, configJSON string, err error) {
	b, err := json.Marshal(map[string]any(e))
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), string(b), nil
}

// ParseEffective 讀回快照的內容。
func ParseEffective(configJSON string) (Effective, error) {
	var e Effective
	if err := json.Unmarshal([]byte(configJSON), &e); err != nil {
		return nil, fmt.Errorf("設定快照不是合法的 JSON：%w", err)
	}
	return e, nil
}

// Merge 把 over 疊在 base 上，回傳新的 map（不修改輸入）：
// 兩邊都是物件時逐欄位合併，其他（純量、陣列）整個取代。
func Merge(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		if bm, ok := out[k].(map[string]any); ok {
			if om, ok := v.(map[string]any); ok {
				out[k] = Merge(bm, om)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	err = json.Unmarshal(b, &m)
	return m, err
}

// ParamsSHA 回傳設定值的 sha256，放進快取鍵（plan 第 5.1 節的 params sha256）。
func ParamsSHA(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
