package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/langdetect"
	"github.com/cxyfer/notesteme/internal/langtag"
)

// DefaultProofreadSimilarity 是 proofread 對照初譯的預設最低相似度（防過度刪減或偏離初譯結構）。
const DefaultProofreadSimilarity = 0.25

// ProofreadCue 是送給 proofread 模型的一句雙語對照輸入（含句號、原文與初譯，不含時間戳，ADR-0003）。
type ProofreadCue struct {
	I      int    `json:"i"`
	Source string `json:"source"`
	Draft  string `json:"draft"`
}

// ProofreadContextCue 是 proofread 前一段末尾已潤飾（或初譯）對照字幕（只供參考）。
type ProofreadContextCue struct {
	I      int    `json:"i"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

// ProofreadOptions 是 proofread 的 Spec 設定。
type ProofreadOptions struct {
	Source        string
	Target        string
	Mode          string // ModeLocalize（或 Source 與 Target 主語言相同）時允許與原文相同的有效目標語言文字
	Reflect       bool   // true 時輸出 {i, reflection, text}；false 時輸出 {i, text}
	MinRatio      float64
	MaxRatio      float64
	MinSimilarity float64
	Glossary      []string
	GlossaryRules []GlossaryRule
}

// proofreadReflectiveSchema 是 {cues: [{i, reflection, text}]} 的 schema（OpenAI strict 相容）。
func proofreadReflectiveSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"cues": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"i":          map[string]any{"type": "integer"},
						"reflection": map[string]any{"type": "string"},
						"text":       map[string]any{"type": "string"},
					},
					"required":             []any{"i", "reflection", "text"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []any{"cues"},
		"additionalProperties": false,
	}
}

// ProofreadSpec 建立 proofread 步驟的 Spec：與輸入一對一、可選反思欄位並對照原文與初譯執行品質守衛。
func ProofreadSpec(o ProofreadOptions) *Spec {
	target := langCode(o.Target)
	schema := cuesSchema()
	outputScale := 0
	var rules string
	if o.Reflect {
		schema = proofreadReflectiveSchema()
		outputScale = 3
		rules = "輸入的 cues 每句包含原文 source 與初譯 draft；請輸出 {\"cues\": [{\"i\", \"reflection\", \"text\"}]}，" +
			"cues 與輸入一一對應，句號 i 與順序都相同，不要合併或拆分，也不要輸出 context。目標語言：" + target + "。" +
			"請先在 reflection 簡述初譯的誤譯、直譯腔、語序、術語或語氣問題；再於 text 寫出校對潤飾後的最終譯文。"
	} else {
		rules = "輸入的 cues 每句包含原文 source 與初譯 draft；請輸出 {\"cues\": [{\"i\", \"text\"}]}，" +
			"cues 與輸入一一對應，句號 i 與順序都相同，不要合併或拆分，也不要輸出 context。目標語言：" + target + "。"
	}
	return &Spec{
		Stage:       "proofread",
		Schema:      schema,
		OutputRules: rules,
		OutputScale: outputScale,
		Check: func(in ChunkInput, out json.RawMessage) *ValidationError {
			cues, err := DecodeCues(out)
			if err != nil {
				return &ValidationError{Reason: ReasonSchema, Message: "output does not match the schema: " + err.Error()}
			}
			expected, sources, drafts := proofreadInputs(in)
			if verr := checkCueAlignment(expected, cues); verr != nil {
				return verr
			}
			var first string
			var problems []string
			for k, c := range cues {
				reason, detail := o.CheckUnit(sources[k], drafts[k], c.Text)
				if reason == "" {
					continue
				}
				if first == "" {
					first = reason
				}
				if len(problems) < maxListedProblems {
					problems = append(problems, fmt.Sprintf("cue %d: %s (%s)", c.I, reason, detail))
				}
			}
			if first == "" {
				return nil
			}
			return &ValidationError{Reason: first, Message: strings.Join(problems, "; ")}
		},
	}
}

func proofreadInputs(in ChunkInput) (expected []int, sources, drafts []string) {
	if len(in.ProofreadCues) > 0 {
		expected = make([]int, len(in.ProofreadCues))
		sources = make([]string, len(in.ProofreadCues))
		drafts = make([]string, len(in.ProofreadCues))
		for i, c := range in.ProofreadCues {
			expected[i], sources[i], drafts[i] = c.I, c.Source, c.Draft
		}
		return expected, sources, drafts
	}
	expected = make([]int, len(in.Cues))
	sources = make([]string, len(in.Cues))
	drafts = make([]string, len(in.Cues))
	for i, c := range in.Cues {
		expected[i], drafts[i] = c.I, c.Text
	}
	return expected, sources, drafts
}

// CheckUnit 驗證一句校對後的譯文：對照原文 src 與初譯 draft。通過時 reason 為空字串。
func (o ProofreadOptions) CheckUnit(src, draft, out string) (reason, detail string) {
	src = strings.TrimSpace(src)
	draft = strings.TrimSpace(draft)
	text := strings.TrimSpace(out)
	if text == "" {
		return ReasonEmpty, "the proofread translation is empty"
	}
	trOpts := TranslateOptions{
		Target:        o.Target,
		Mode:          ModeTranslate,
		MinRatio:      o.MinRatio,
		MaxRatio:      o.MaxRatio,
		Glossary:      o.Glossary,
		GlossaryRules: o.GlossaryRules,
	}
	rules := trOpts.effectiveGlossaryRules()
	localize := o.Mode == ModeLocalize || samePrimaryLang(o.Source, o.Target)
	if src != "" && collapse(text) == collapse(src) {
		if rule, ok := CheckGlossaryRules(src, text, rules); !ok {
			return ReasonGlossary, fmt.Sprintf("glossary rule %q was not applied", rule.Format())
		}
		if utf8.RuneCountInString(src) <= 3 || trOpts.properNoun(src) {
			return "", ""
		}
		if !localize {
			return ReasonUntranslated, "the text reverted to the source language; keep it translated into " + langCode(o.Target)
		}
	}
	if !langdetect.Matches(o.Target, text) {
		return ReasonWrongLanguage, "the proofread translation is not in " + langCode(o.Target)
	}
	base := src
	if base == "" {
		base = draft
	}
	if utf8.RuneCountInString(base) > 3 {
		if r, ok := trOpts.ratioOK(base, text); !ok {
			return ReasonLengthRatio, r
		}
	}
	if src != "" {
		if rule, ok := CheckGlossaryRules(src, text, rules); !ok {
			return ReasonGlossary, fmt.Sprintf("glossary rule %q was not applied", rule.Format())
		}
	}
	if o.MinSimilarity > 0 && draft != "" && utf8.RuneCountInString(draft) > 3 {
		if s := Similarity(draft, text); s < o.MinSimilarity {
			return ReasonSimilarity, fmt.Sprintf("proofread diverged too much from the draft (similarity %.2f, at least %.2f)", s, o.MinSimilarity)
		}
	}
	return "", ""
}

func samePrimaryLang(source, target string) bool {
	s := langtag.Parse(source).Lang
	t := langtag.Parse(target).Lang
	return s != "" && s == t
}
