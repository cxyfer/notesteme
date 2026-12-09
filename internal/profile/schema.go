package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/cxyfer/notesteme/internal/validate"
)

// LayerKind 是被驗證的設定層的種類，決定要不要檢查完整性（決策 D8）。
type LayerKind int

const (
	// KindGlobal 是全域區段，以 {section: body} 傳入。
	KindGlobal LayerKind = iota
	// KindProfile 是處理方案的完整文件：檢查 PRF-R5 的完整性。
	KindProfile
	// KindOverride 是頻道、新增、重跑的覆寫：不檢查完整性。
	KindOverride
)

// ValidateDeps 是驗證時查詢外部資源用的依賴；nil 的欄位代表略過對應的檢查。
type ValidateDeps struct {
	// Providers 為 nil 時不檢查 provider 是否存在。
	Providers ProviderCatalog
	// Prompts 為 nil 時不檢查 prompt 是否存在。
	Prompts PromptResolver
	// Outputs 為 nil 時不檢查 vault 與 hook 是否存在（VAULT-R1、R10）。
	Outputs OutputCatalog
}

// 驗證訊息（固定的句子，測試與 API 回應都依賴它們）。
const (
	msgNull          = "不能是 null。"
	msgUnknownField  = "不認識的欄位。"
	msgNoStageFields = "這個步驟沒有可設定的欄位。"
	msgNotObject     = "必須是物件。"
	msgNotString     = "必須是字串。"
	msgEmptyString   = "不可以是空字串。"
	msgNotStringList = "必須是字串陣列。"
	msgNotBool       = "必須是 true 或 false。"
	msgNotPosInt     = "必須是大於 0 的整數。"
	msgNotPosNumber  = "必須是大於 0 的數字。"
	msgNotDuration   = "必須是有效期間字串，例如 24h、10m、2d。"
	msgRequired      = "必填。"

	// MsgGeminiOnlyNote 是非 note 或明確非 gemini 引擎使用 gemini provider 時的錯誤訊息（GEM-R1）。
	MsgGeminiOnlyNote = "type 為 gemini 的 provider 只能用於 stages.note（engine: gemini）。"
)

// SponsorBlock 的類別（SPB-R3）。
var sponsorBlockCategories = []string{"sponsor", "selfpromo", "interaction", "intro", "outro", "preview", "music_offtopic", "filler"}

// sponsorBlockFields 是 stages.sponsorblock 的欄位：它是確定性步驟，沒有 executor、provider 這些通用欄位（SPB-R1、R3）。
var sponsorBlockFields = []fieldSpec{
	{"enabled", checkBool},
	{"categories", checkStringList(0, sponsorBlockCategories)},
}

// M3 欄位的上限：規格的預設值是暫定的（CHAP H4、FRM F2），上限只擋明顯不合理的值。
const (
	MaxChapters      = 100 // CHAP H4
	maxFrames        = 100
	maxFrameInterval = 3600 // 秒
	maxDedupeWindow  = 100
	maxFramesPerMin  = 60
	MaxNoteTitleLang = 64
)

// StageCommonFields 是每個 LLM 步驟都有的欄位，依檢查順序；步驟專屬欄位接在後面（stageFields）。
var StageCommonFields = []string{"executor", "provider", "model", "prompt"}

// stageFields 登記步驟專屬的欄位；之後的切片在同一張表中加上自己的欄位。
// stages.<stage>.batch（BATCH-R1）不在這張表：checkStage 在 executor 之後檢查，只有 BatchStages 的步驟接受。
var stageFields = map[string][]fieldSpec{
	StageSummary: stageSpecs(
		fieldSpec{"language", checkLangTag},
		fieldSpec{"pause_after", checkBool},
		fieldSpec{"max_duration", checkDurationRange(summaryMinDuration, summaryMaxDuration)},
		fieldSpec{"max_input_tokens", checkIntRange(summaryMinInputTokens, summaryMaxInputTokens)},
	),
	StageSegment: stageSpecs(
		fieldSpec{"on_manual", checkEnum(OnManualSkip, OnManualRun)},
	),
	StageCorrect: stageSpecs(
		fieldSpec{"min_similarity", checkNumberRange(0, 1)},
	),
	StageTranslate: stageSpecs(
		fieldSpec{"length_ratio", checkLengthRatio},
		fieldSpec{"reflect", checkBool},
	),
	StageProofread: stageSpecs(
		fieldSpec{"reflect", checkBool},
		fieldSpec{"include_non_llm", checkBool},
		fieldSpec{"min_similarity", checkNumberRange(0, 1)},
		fieldSpec{"length_ratio", checkLengthRatio},
	),
	StageChapters: stageSpecs(
		fieldSpec{"max_chapters", checkIntRange(1, MaxChapters)},
	),
	StageFrames: {
		{"scene_threshold", checkNumberRange(0, 1)},
		{"min_interval_s", checkIntRange(1, maxFrameInterval)},
		{"dedupe_window", checkIntRange(1, maxDedupeWindow)},
		{"dedupe_threshold", checkNumberRange(0, 1)},
		{"max_frames", checkIntRange(1, maxFrames)},
		{"per_minute", checkNumberRangeOpen(0, maxFramesPerMin)},
		{"hint_words", checkStringList(0, nil)},
	},
	StageNote: stageSpecs(
		fieldSpec{"engine", checkEnum(NoteEnginePipeline, NoteEngineGemini)},
		fieldSpec{"template", checkString},
		fieldSpec{"lang", checkLangTag},
		fieldSpec{"include_translation", checkBool},
		fieldSpec{"map_reduce_after", checkDuration},
		fieldSpec{"gemini", checkObject([]fieldSpec{{"max_duration", checkDuration}}, msgUnknownField)},
	),
}

// stages.note.engine 的值（GEM-R1）。
const (
	NoteEnginePipeline = "pipeline"
	NoteEngineGemini   = "gemini"
)

// checkLangTag 檢查單一的 BCP-47 語言標記（只看形狀）。
func checkLangTag(v *layerValidator, path string, val any) {
	if s, ok := v.asString(path, val); ok && (len(s) > MaxNoteTitleLang || !validLang(s)) {
		v.add(path, "不是正確的語言標記（BCP-47，例如 en、zh-Hant-TW）。")
	}
}

// checkNumberRangeOpen 檢查 (lo, hi] 之間的數字。
func checkNumberRangeOpen(lo, hi float64) func(*layerValidator, string, any) {
	msg := fmt.Sprintf("必須是大於 %g、不超過 %g 的數字。", lo, hi)
	return func(v *layerValidator, path string, val any) {
		switch t := val.(type) {
		case nil:
			v.add(path, msgNull)
		case float64:
			if math.IsNaN(t) || t <= lo || t > hi {
				v.add(path, msg)
			}
		default:
			v.add(path, msg)
		}
	}
}

// ValidateLayer 依固定順序檢查 doc，回傳全部錯誤（沒有錯誤時回傳 nil）。
// doc 可以是 JSON 或 YAML 解出來的 map，開頭先經過一次 JSON 轉換，數字一律以 float64 處理。
//
// 順序：先依 schema 的欄位順序，未知欄位排在同一層的已知欄位之後並依字母排序；
// 所以 errors[0] 是穩定的（PRF-R4 的範例 1 是 stages.correct.provider）。
// 對「輸入的層」做嚴格檢查；KindProfile 另外檢查 PRF-R5 的完整性，而且只看文件中寫出來的 stage。
func ValidateLayer(ctx context.Context, doc map[string]any, kind LayerKind, deps ValidateDeps) []validate.FieldError {
	norm, err := normalizeDoc(doc)
	if err != nil {
		return []validate.FieldError{{Message: fmt.Sprintf("設定不是合法的 JSON 物件：%s", err.Error())}}
	}
	v := &layerValidator{ctx: ctx, kind: kind, deps: deps}
	v.walk("", norm, topLevelFields, msgUnknownField)
	return v.errs
}

// normalizeDoc 經一次 JSON 轉換：YAML 解出來的型別、整數型別都統一成 JSON 的形狀（數字是 float64）。
func normalizeDoc(doc map[string]any) (map[string]any, error) {
	if doc == nil {
		return nil, nil
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type layerValidator struct {
	ctx  context.Context
	kind LayerKind
	deps ValidateDeps
	errs []validate.FieldError
}

// fieldSpec 是一個已知欄位：名稱與檢查函式。檢查函式要自己處理 null。
type fieldSpec struct {
	name  string
	check func(v *layerValidator, path string, val any)
}

// topLevelFields 是頂層已知的區段，依檢查順序。
var topLevelFields = []fieldSpec{
	{"stages", (*layerValidator).checkStages},
	{"language", checkObject(languageFields, msgUnknownField)},
	{"timing", checkObject(timingFields, msgUnknownField)},
	{"llm", checkObject(llmFields, msgUnknownField)},
	{"agent", checkObject(agentFields, msgUnknownField)},
	{"subtitle_rules", (*layerValidator).checkSubtitleRules},
	{"outputs", (*layerValidator).checkOutputs},
	{"glossary", checkStringList(0, nil)},
	{"supadata", checkObject([]fieldSpec{{"mode", checkEnum(supadataModeNative, supadataModeGenerate, supadataModeAuto)}}, msgUnknownField)},
}

var languageFields = []fieldSpec{
	{"targets", checkStringList(1, nil)},
	{"caption_priority", (*layerValidator).checkCaptionPriority},
	{"allow_platform_translated", checkBool},
	{"fallback", checkStringList(0, nil)},
	{"variant_strategy", checkEnum("convert", "localize")},
	{"better_source", checkEnum(BetterSourceNotify, BetterSourceRerun, BetterSourceOff)},
}

var timingFields = []fieldSpec{
	{"split_timing", checkEnum(SplitForbid, SplitWhenNeeded, SplitFree)},
	{"split_timing_audio", checkEnum(SplitAudioAuto, SplitAudioNever)},
}

// LLM 設定的上限。
const (
	maxLLMChunkTokens       = 200000
	maxLLMOverlapCues       = 100
	maxLLMContextCues       = 100
	maxLLMValidationRetries = 10
)

var llmFields = []fieldSpec{
	{"chunk", checkObject([]fieldSpec{
		{"max_tokens", checkIntRange(1, maxLLMChunkTokens)},
		{"overlap_cues", checkIntRange(0, maxLLMOverlapCues)},
		{"context_cues", checkIntRange(0, maxLLMContextCues)},
	}, msgUnknownField)},
	{"max_validation_retries", checkIntRange(0, maxLLMValidationRetries)},
}

var agentFields = []fieldSpec{
	{"max_claims", checkInt(1, msgNotPosInt)},
	{"lease", checkDuration},
	{"timeout", checkDuration},
	{"on_timeout", checkEnum(OnTimeoutFallbackAPI, OnTimeoutNotify)},
	{"on_validation_failure", checkEnum(OnValidationRequeue, OnValidationFallbackAPI)},
}

var subtitleRuleFields = []fieldSpec{
	{"max_chars_per_line", checkInt(1, msgNotPosInt)},
	{"max_lines", checkInt(1, msgNotPosInt)},
	{"min_duration", checkDuration},
	{"max_duration", checkDuration},
	{"max_cps", checkPositiveNumber},
}

var outputFields = []fieldSpec{
	{"target", (*layerValidator).checkOutputTarget},
	{"formats", checkStringList(1, outputFormats)},
	{"lang", (*layerValidator).checkOutputLang},
	{"style", checkString},
	{"path", checkString},
	{"on_user_change", checkEnum(outputPolicySaveAsNew, outputPolicySkip)},
}

// vaultOutputFields 是 target: vault 的欄位（VAULT-R1）。
var vaultOutputFields = []fieldSpec{
	{"target", (*layerValidator).checkOutputTarget},
	{"vault", (*layerValidator).checkOutputVault},
	{"formats", checkStringList(0, outputFormats)},
	{"lang", (*layerValidator).checkOutputLang},
	{"folder", checkVaultFolder},
	{"on_user_change", checkEnum(outputPolicySaveAsNew, outputPolicySkip)},
	{"hooks", (*layerValidator).checkOutputHooks},
}

func (v *layerValidator) checkOutputTarget(path string, val any) {
	checkEnum(outputTargetSidecar, outputTargetFolder, outputTargetVault)(v, path, val)
}

func (v *layerValidator) checkOutputVault(path string, val any) {
	id, ok := v.asString(path, val)
	if ok && v.deps.Outputs != nil && !v.deps.Outputs.HasVault(id) {
		v.add(path, fmt.Sprintf("沒有這個 vault：%s。vault 只能在設定檔定義。", id))
	}
}

func (v *layerValidator) checkOutputHooks(path string, val any) {
	switch val.(type) {
	case nil:
		v.add(path, msgNull)
		return
	case []any:
	default:
		v.add(path, msgNotStringList)
		return
	}
	for i, e := range val.([]any) {
		p := joinPath(path, strconv.Itoa(i))
		if id, ok := v.asString(p, e); ok && v.deps.Outputs != nil && !v.deps.Outputs.HasHook(id) {
			v.add(p, fmt.Sprintf("沒有這個 hook：%s。hook 只能在設定檔定義。", id))
		}
	}
}

func checkVaultFolder(v *layerValidator, path string, val any) {
	s, ok := v.asString(path, val)
	if !ok {
		return
	}
	bad := strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || filepath.IsAbs(s) || (len(s) >= 2 && s[1] == ':')
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			bad = true
		}
	}
	if bad {
		v.add(path, "folder 不能是絕對路徑或包含 ..。")
	}
}

func (v *layerValidator) checkOutputLang(path string, val any) {
	checkStringList(1, nil)(v, path, val)
	list, _ := val.([]any)
	for i, e := range list {
		if s, ok := e.(string); ok && s != "" && !validLang(s) {
			v.add(joinPath(path, strconv.Itoa(i)), "不是正確的語言標記（BCP-47，例如 en、zh-Hant-TW）。")
		}
	}
}

func (v *layerValidator) add(path, msg string) {
	v.errs = append(v.errs, validate.FieldError{Path: path, Message: msg})
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func (v *layerValidator) walk(path string, m map[string]any, specs []fieldSpec, unknownMsg string) {
	for _, s := range specs {
		if val, ok := m[s.name]; ok {
			s.check(v, joinPath(path, s.name), val)
		}
	}
	v.unknown(path, m, func(k string) bool {
		return slices.ContainsFunc(specs, func(s fieldSpec) bool { return s.name == k })
	}, unknownMsg)
}

func (v *layerValidator) unknown(path string, m map[string]any, known func(string) bool, msg string) {
	var extra []string
	for k := range m {
		if !known(k) {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		v.add(joinPath(path, k), msg)
	}
}

func (v *layerValidator) asObject(path string, val any) (map[string]any, bool) {
	switch t := val.(type) {
	case nil:
		v.add(path, msgNull)
	case map[string]any:
		return t, true
	default:
		v.add(path, msgNotObject)
	}
	return nil, false
}

func checkObject(specs []fieldSpec, unknownMsg string) func(*layerValidator, string, any) {
	return func(v *layerValidator, path string, val any) {
		if m, ok := v.asObject(path, val); ok {
			v.walk(path, m, specs, unknownMsg)
		}
	}
}

func (v *layerValidator) asString(path string, val any) (string, bool) {
	switch t := val.(type) {
	case nil:
		v.add(path, msgNull)
	case string:
		if t == "" {
			v.add(path, msgEmptyString)
			return "", false
		}
		return t, true
	default:
		v.add(path, msgNotString)
	}
	return "", false
}

func checkString(v *layerValidator, path string, val any) { v.asString(path, val) }

func checkBool(v *layerValidator, path string, val any) {
	switch val.(type) {
	case nil:
		v.add(path, msgNull)
	case bool:
	default:
		v.add(path, msgNotBool)
	}
}

func enumMessage(allowed []string) string {
	return fmt.Sprintf("必須是 %s 其中之一。", strings.Join(allowed, "、"))
}

func checkEnum(allowed ...string) func(*layerValidator, string, any) {
	return func(v *layerValidator, path string, val any) {
		switch t := val.(type) {
		case nil:
			v.add(path, msgNull)
		case string:
			if !slices.Contains(allowed, t) {
				v.add(path, enumMessage(allowed))
			}
		default:
			v.add(path, enumMessage(allowed))
		}
	}
}

func checkStringList(minLen int, enum []string) func(*layerValidator, string, any) {
	return func(v *layerValidator, path string, val any) {
		switch val.(type) {
		case nil:
			v.add(path, msgNull)
			return
		case []any:
		default:
			v.add(path, msgNotStringList)
			return
		}
		list := val.([]any)
		if len(list) < minLen {
			v.add(path, fmt.Sprintf("至少要有 %d 個項目。", minLen))
			return
		}
		for i, e := range list {
			p := joinPath(path, strconv.Itoa(i))
			s, ok := v.asString(p, e)
			if ok && enum != nil && !slices.Contains(enum, s) {
				v.add(p, enumMessage(enum))
			}
		}
	}
}

func isInteger(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) }

func checkInt(min float64, msg string) func(*layerValidator, string, any) {
	return func(v *layerValidator, path string, val any) {
		switch t := val.(type) {
		case nil:
			v.add(path, msgNull)
		case float64:
			if !isInteger(t) || t < min {
				v.add(path, msg)
			}
		default:
			v.add(path, msg)
		}
	}
}

func checkIntRange(lo, hi float64) func(*layerValidator, string, any) {
	msg := fmt.Sprintf("必須是 %g 到 %g 的整數。", lo, hi)
	return func(v *layerValidator, path string, val any) {
		switch t := val.(type) {
		case nil:
			v.add(path, msgNull)
		case float64:
			if !isInteger(t) || t < lo || t > hi {
				v.add(path, msg)
			}
		default:
			v.add(path, msg)
		}
	}
}

func checkPositiveNumber(v *layerValidator, path string, val any) {
	switch t := val.(type) {
	case nil:
		v.add(path, msgNull)
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t <= 0 {
			v.add(path, msgNotPosNumber)
		}
	default:
		v.add(path, msgNotPosNumber)
	}
}

func checkNumberRange(lo, hi float64) func(*layerValidator, string, any) {
	msg := fmt.Sprintf("必須是 %g 到 %g 之間的數字。", lo, hi)
	return func(v *layerValidator, path string, val any) {
		switch t := val.(type) {
		case nil:
			v.add(path, msgNull)
		case float64:
			if math.IsNaN(t) || t < lo || t > hi {
				v.add(path, msg)
			}
		default:
			v.add(path, msg)
		}
	}
}

func checkDuration(v *layerValidator, path string, val any) {
	switch t := val.(type) {
	case nil:
		v.add(path, msgNull)
	case string:
		if _, err := ParseDuration(t); err != nil {
			v.add(path, msgNotDuration)
		}
	default:
		v.add(path, msgNotDuration)
	}
}

func checkLengthRatio(v *layerValidator, path string, val any) {
	checkObject([]fieldSpec{
		{"min", checkPositiveNumber},
		{"max", checkPositiveNumber},
	}, msgUnknownField)(v, path, val)
	m, ok := val.(map[string]any)
	if !ok {
		return
	}
	lo, loOK := m["min"].(float64)
	hi, hiOK := m["max"].(float64)
	if loOK && hiOK && lo > 0 && hi > 0 && lo > hi {
		v.add(joinPath(path, "min"), "不可以大於 max。")
	}
}

func (v *layerValidator) checkCaptionPriority(path string, val any) {
	switch val.(type) {
	case nil:
		v.add(path, msgNull)
		return
	case []any:
	default:
		v.add(path, "必須是物件陣列。")
		return
	}
	for i, e := range val.([]any) {
		p := joinPath(path, strconv.Itoa(i))
		m, ok := v.asObject(p, e)
		if !ok {
			continue
		}
		for _, name := range []string{"lang", "kind"} {
			if _, has := m[name]; !has {
				v.add(joinPath(p, name), msgRequired)
			}
		}
		v.walk(p, m, []fieldSpec{
			{"lang", checkString},
			{"kind", checkEnum("manual", "auto")},
		}, msgUnknownField)
	}
}

func (v *layerValidator) checkSubtitleRules(path string, val any) {
	m, ok := v.asObject(path, val)
	if !ok {
		return
	}
	specs := []fieldSpec{
		{"cjk", checkObject(subtitleRuleFields, msgUnknownField)},
		{"latin", checkObject(subtitleRuleFields, msgUnknownField)},
	}
	v.walk(path, m, specs, msgUnknownField)
}

func (v *layerValidator) checkOutputs(path string, val any) {
	switch val.(type) {
	case nil:
		v.add(path, msgNull)
		return
	case []any:
	default:
		v.add(path, "必須是物件陣列。")
		return
	}
	for i, e := range val.([]any) {
		p := joinPath(path, strconv.Itoa(i))
		m, ok := v.asObject(p, e)
		if !ok {
			continue
		}
		if _, has := m["target"]; !has {
			v.add(joinPath(p, "target"), msgRequired)
		}
		if t, _ := m["target"].(string); t == outputTargetVault {
			if _, has := m["vault"]; !has {
				v.add(joinPath(p, "vault"), msgRequired)
			}
			v.walk(p, m, vaultOutputFields, msgUnknownField)
			continue
		}
		v.walk(p, m, outputFields, msgUnknownField)
		v.checkOutputPath(p, m)
	}
}

func (v *layerValidator) checkOutputPath(p string, m map[string]any) {
	target, _ := m["target"].(string)
	path, hasPath := m["path"]
	switch target {
	case outputTargetFolder:
		if !hasPath {
			v.add(joinPath(p, "path"), "folder 目標必須指定 path。")
		} else if s, ok := path.(string); ok && s != "" && !filepath.IsAbs(s) {
			v.add(joinPath(p, "path"), "必須是絕對路徑。")
		}
	case outputTargetSidecar:
		if hasPath {
			v.add(joinPath(p, "path"), "sidecar 目標寫在影片旁邊，不可以指定 path。")
		}
	}
}

func (v *layerValidator) checkStages(path string, val any) {
	m, ok := v.asObject(path, val)
	if !ok {
		return
	}
	for _, name := range configurableStages {
		sv, has := m[name]
		switch {
		case !has:
		case name == StageSponsorBlock:
			if sm, ok := sv.(map[string]any); ok {
				sv = v.rejectBatch(joinPath(path, name), sm)
			}
			checkObject(sponsorBlockFields, msgUnknownField)(v, joinPath(path, name), sv)
		default:
			v.checkStage(joinPath(path, name), name, sv)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if sm, ok := m[k].(map[string]any); ok && ValidStage(k) && !slices.Contains(configurableStages, k) {
			if rest := v.rejectBatch(joinPath(path, k), sm); len(rest) == 0 && len(sm) > 0 {
				delete(m, k)
			}
		}
	}
	v.unknown(path, m, func(k string) bool { return slices.Contains(configurableStages, k) }, msgNoStageFields)
}

func (v *layerValidator) checkStage(path, stage string, val any) {
	m, ok := v.asObject(path, val)
	if !ok {
		return
	}
	needComplete := v.kind == KindProfile && defaultStageConfig(stage).Executor == ExecutorAPI
	if raw, has := m["executor"]; has {
		exec, ok := v.checkExecutor(joinPath(path, "executor"), stage, raw)
		needComplete = v.kind == KindProfile && ok && exec == ExecutorAPI
	}
	if raw, has := m["batch"]; has {
		if slices.Contains(BatchStages, stage) {
			checkBatch(v, joinPath(path, "batch"), raw)
		} else {
			v.add(joinPath(path, "batch"), msgBatchUnsupported)
		}
	}

	if raw, has := m["provider"]; has {
		if id, ok := v.asString(joinPath(path, "provider"), raw); ok && v.deps.Providers != nil && !v.deps.Providers.HasLLMProvider(id) {
			v.add(joinPath(path, "provider"), fmt.Sprintf("找不到 LLM provider「%s」。", id))
		} else if ok && v.deps.Providers != nil {
			if pt, can := v.deps.Providers.(ProviderTypes); can {
				if typ, found := pt.LLMProviderType(id); found {
					if stage == StageNote && m["engine"] == NoteEngineGemini {
						if typ != NoteEngineGemini {
							v.add(joinPath(path, "provider"), "engine: gemini 需要 type 為 gemini 的 provider。")
						}
					} else if stage != StageNote || (m["engine"] != nil && m["engine"] != NoteEngineGemini) {
						if typ == NoteEngineGemini {
							v.add(joinPath(path, "provider"), MsgGeminiOnlyNote)
						}
					}
				}
			}
		}
	} else if needComplete {
		v.add(joinPath(path, "provider"), "executor 為 api 時必須指定 provider。")
	}

	if raw, has := m["model"]; has {
		v.asString(joinPath(path, "model"), raw)
	} else if needComplete {
		v.add(joinPath(path, "model"), "executor 為 api 時必須指定 model。")
	}

	if raw, has := m["prompt"]; has {
		if ref, ok := v.asString(joinPath(path, "prompt"), raw); ok {
			v.checkPromptRef(joinPath(path, "prompt"), stage, ref)
		}
	}

	extra := stageFields[stage]
	for _, s := range extra {
		if raw, has := m[s.name]; has {
			s.check(v, joinPath(path, s.name), raw)
		}
	}
	if stage == StageSummary {
		v.checkSummaryPause(path, m)
	}
	v.unknown(path, m, func(k string) bool {
		return k == "batch" || slices.Contains(StageCommonFields, k) || slices.ContainsFunc(extra, func(s fieldSpec) bool { return s.name == k })
	}, msgUnknownField)
}

func (v *layerValidator) checkExecutor(path, stage string, val any) (string, bool) {
	exec, ok := v.asString(path, val)
	if !ok {
		return "", false
	}
	if exec == "batch" {
		v.add(path, fmt.Sprintf(msgBatchNotExecutor, stage))
		return exec, false
	}
	if allowed := StageExecutors(stage); !slices.Contains(allowed, exec) {
		v.add(path, fmt.Sprintf("%s 不支援 %s；可用 %s。", stage, exec, strings.Join(allowed, "、")))
		return exec, false
	}
	if stage == StageFrames && exec == ExecutorAgent {
		v.add(path, "選圖還不支援交給 Agent。")
		return exec, false
	}
	return exec, true
}

func (v *layerValidator) checkPromptRef(path, stage, ref string) {
	if v.deps.Prompts == nil {
		return
	}
	rp, err := v.deps.Prompts.ResolvePrompt(v.ctx, ref)
	var invalid *InvalidError
	switch {
	case err == nil:
		if rp.Kind != stage {
			v.add(path, fmt.Sprintf("prompt「%s」的類型是 %s，不能用於 %s。", ref, rp.Kind, stage))
		}
	case errors.Is(err, ErrPromptNotFound):
		v.add(path, fmt.Sprintf("找不到 prompt「%s」。", ref))
	case errors.Is(err, ErrPromptVersionNotFound):
		if _, ver, ok := strings.Cut(ref, "@"); ok {
			v.add(path, fmt.Sprintf("prompt「%s」沒有第 %s 版。", ref[:len(ref)-len(ver)-1], ver))
		} else {
			v.add(path, fmt.Sprintf("prompt「%s」沒有這個版本。", ref))
		}
	case errors.As(err, &invalid):
		v.add(path, invalid.Msg)
	default:
		v.add(path, fmt.Sprintf("無法確認 prompt「%s」：%v", ref, err))
	}
}
