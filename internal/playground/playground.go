// Package playground 封裝提示詞試跑（PRM-R6、PRM-R7）的請求驗證、字幕選段、目標語言解析、
// 併發名額控管、反思欄位解碼與費用計算。
// 套件位於 internal/pipeline 之下，不反向依賴核心管線引擎。
package playground

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/langtag"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/output"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/validate"
)

const (
	// MaxCues 是一次試跑的字幕句數上限：避免一次花太多錢（超過回 422）。
	MaxCues = 200
	// Timeout 是一次試跑（含所有 chunk 與驗證重試）的時間上限。
	Timeout = 3 * time.Minute
	// MaxConcurrent 是同時進行的試跑數上限；超過時請稍後再試（429）。
	MaxConcurrent = 2
)

// Request 是一次試跑的請求。
type Request struct {
	// Prompt 是 prompt 引用（"<id>"、"<id>@default"、"<id>@<N>"）；它的類型決定要跑哪個步驟。
	Prompt string
	// Item 是影音 ID 或短代號（例如 yt:abc123xxxxx）。
	Item string
	// FromMS、ToMS 是字幕範圍（毫秒）：開始時間在 [FromMS, ToMS) 的句子。
	FromMS, ToMS int64
	Provider     string
	Model        string
	// TargetLang 是選填的目標語言（BCP-47，只用於 translate 與 proofread；未指定時由 prompt 或設定推斷）。
	TargetLang string
}

// Cue 是試跑輸出的一句。
type Cue struct {
	Index   int    `json:"index"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
	// Original 是輸入的同一句（correct、translate、proofread 才有；segment 省略）。
	Original string `json:"original,omitempty"`
	// Reflection 是模型在反思潤飾中記下的理由（僅在啟用 reflect 時出現）。
	Reflection string `json:"reflection,omitempty"`
}

// Result 是試跑的結果。
type Result struct {
	// Stage 是跑的步驟（由 prompt 的類型決定）。
	Stage string
	// Prompt 是實際解析到的版本。
	Prompt profile.ResolvedPrompt
	// Inputs 是範圍內送出的句數。
	Inputs int
	Output []Cue
	// Passed 為 false 代表至少一個 chunk 驗證重試用盡（Output 中那段是步驟的退回內容），Errors 列出原因。
	Passed bool
	Errors []string
	Usage  llm.Usage
	// EstimateUSD 是花費；內建計價表沒有這個 model 的價格時為 nil。
	EstimateUSD *float64
}

// Slots 控制跨請求同時執行的試跑數量上限。
type Slots struct {
	ch chan struct{}
}

// NewSlots 建立容量為 cap 的試跑併發名額池。
func NewSlots(cap int) *Slots {
	return &Slots{ch: make(chan struct{}, cap)}
}

// Acquire 嘗試非阻塞取得一個名額；額滿時回傳 429 對應的 ClassWait 錯誤。
func (s *Slots) Acquire() (release func(), err error) {
	select {
	case s.ch <- struct{}{}:
		return func() { <-s.ch }, nil
	default:
		return nil, &errclass.Error{
			Class: errclass.ClassWait, Source: "playground", Detail: "同時進行的試跑太多", RetryAfter: 2 * time.Second,
			Message: "同時進行的試跑太多，請稍後再試。",
		}
	}
}

// InUse 回報目前佔用中的試跑名額數（供測試斷言歸還）。
func (s *Slots) InUse() int { return len(s.ch) }

// ValidateRequest 驗證試跑請求的必填欄位、時間範圍與 target_lang 格式，回傳清理後的 target_lang 與欄位錯誤清單。
func ValidateRequest(req Request) (string, []validate.FieldError) {
	var fields []validate.FieldError
	if req.Provider == "" {
		fields = append(fields, validate.FieldError{Path: "provider", Message: "provider 是必要的。"})
	}
	if req.Model == "" {
		fields = append(fields, validate.FieldError{Path: "model", Message: "model 是必要的。"})
	}
	if req.Prompt == "" {
		fields = append(fields, validate.FieldError{Path: "prompt", Message: "prompt 是必要的。"})
	}
	if req.Item == "" {
		fields = append(fields, validate.FieldError{Path: "item", Message: "item 是必要的。"})
	}
	if req.ToMS <= req.FromMS {
		fields = append(fields, validate.FieldError{Path: "to", Message: "to 必須在 from 之後。"})
	}
	targetLangInput := strings.TrimSpace(req.TargetLang)
	if targetLangInput != "" && (len(targetLangInput) > profile.MaxNoteTitleLang || !output.ValidLang(targetLangInput)) {
		fields = append(fields, validate.FieldError{Path: "target_lang", Message: "不是正確的語言標記（BCP-47，例如 en、zh-Hant-TW）。"})
	}
	return targetLangInput, fields
}

// StageOfPrompt 依 prompt 的類型找出要跑的步驟；只有 segment、correct、translate、proofread 可以試跑，其餘回欄位錯誤。
func StageOfPrompt(kind string) (string, *validate.FieldError) {
	switch kind {
	case profile.StageSegment, profile.StageCorrect, profile.StageTranslate, profile.StageProofread:
		return kind, nil
	}
	return "", &validate.FieldError{
		Path:    "prompt",
		Message: fmt.Sprintf("類型 %s 的提示詞不能試跑（只有 segment、correct、translate、proofread）。", kind),
	}
}

// PickCues 取出開始時間落於 [fromMS, toMS) 區間的句子與索引；為空或超過 MaxCues 時回傳欄位錯誤。
func PickCues(cues []subtitle.Cue, fromMS, toMS int64) ([]subtitle.Cue, []int, *validate.FieldError) {
	var picked []subtitle.Cue
	var indices []int
	for idx, c := range cues {
		if c.StartMS >= fromMS && c.StartMS < toMS {
			picked = append(picked, c)
			indices = append(indices, idx)
		}
	}
	switch {
	case len(picked) == 0:
		return nil, nil, &validate.FieldError{Path: "from", Message: "這個範圍內沒有字幕。"}
	case len(picked) > MaxCues:
		return nil, nil, &validate.FieldError{Path: "to", Message: fmt.Sprintf("範圍內有 %d 句，試跑最多 %d 句，請縮小範圍。", len(picked), MaxCues)}
	}
	return picked, indices, nil
}

// ResolveTargetLang 依序從請求的 target_lang、localize-* 提示詞名稱、設定快照的第一個非原文目標決定目標語言。
func ResolveTargetLang(targetLangIn, promptID, srcLang string, eff profile.Effective) (string, *validate.FieldError, error) {
	if targetLangIn != "" {
		return langtag.Parse(targetLangIn).String(), nil, nil
	}
	if suffix, ok := strings.CutPrefix(promptID, "localize-"); ok && output.ValidLang(suffix) {
		return langtag.Parse(suffix).String(), nil, nil
	}
	lang, err := eff.Language()
	if err != nil {
		return "", nil, err
	}
	for _, tp := range profile.PlanTargets(srcLang, lang) {
		if tp.Kind != profile.TargetSame {
			return tp.Lang, nil, nil
		}
	}
	return "", &validate.FieldError{Path: "target_lang", Message: "無法決定目標語言，請指定 target_lang。"}, nil
}

type reflectCue struct {
	I          int    `json:"i"`
	Reflection string `json:"reflection"`
}

// DecodeReflections 從模型輸出的 JSON 解析各句（1-based index）的 reflection 說明。
func DecodeReflections(raw json.RawMessage) map[int]string {
	if len(raw) == 0 {
		return nil
	}
	var o struct {
		Cues []reflectCue `json:"cues"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil
	}
	out := make(map[int]string, len(o.Cues))
	for _, c := range o.Cues {
		if c.Reflection != "" {
			out[c.I] = c.Reflection
		}
	}
	return out
}

// RenderFixed 渲染試跑用的固定 prompt；失敗時回傳 prompt 欄位錯誤。
func RenderFixed(spec *llm.Spec, body string, vars llm.TemplateVars, meta llm.Metadata) (llm.Fixed, *validate.FieldError) {
	fixed, err := llm.BuildFixed(spec, body, vars, meta)
	if err != nil {
		return llm.Fixed{}, &validate.FieldError{Path: "prompt", Message: fmt.Sprintf("prompt 無法渲染：%s", err.Error())}
	}
	return fixed, nil
}

// AppendFallbackError 記錄單一 chunk 驗證退回的錯誤訊息。
func AppendFallbackError(res *Result, chunkIdx int, fb *llm.ValidationError) {
	res.Passed = false
	msg := fmt.Sprintf("第 %d 段驗證失敗：%s", chunkIdx, fb.Reason)
	if fb.Message != "" {
		msg = fmt.Sprintf("第 %d 段驗證失敗（%s）：%s", chunkIdx, fb.Reason, CompactOneLine(fb.Message))
	}
	res.Errors = append(res.Errors, msg)
}

// ApplyCost 依實際回報用量（無用量時以 estIn 作為輸入與輸出上界）估算試跑費用，並確保 Output 非 nil。
func ApplyCost(res *Result, provider, model string, estIn int) {
	in, outTok := res.Usage.InputTokens, res.Usage.OutputTokens
	if in == 0 && outTok == 0 {
		in, outTok = estIn, estIn
	}
	if usd, ok := cost.EstimateLLM(provider, model, in, outTok); ok {
		res.EstimateUSD = &usd
	}
	if res.Output == nil {
		res.Output = []Cue{}
	}
}

// CompactOneLine 把訊息壓成單行，給錯誤清單用。
func CompactOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
