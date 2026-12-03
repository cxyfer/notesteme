package llm

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/langtag"
	"regexp"
)

var glossaryLangPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,35}$`)

// GlossaryRule 表示詞彙表中的一條詞彙或雙語映射規則。
// 向下相容現有 []string 格式：
//   - "Term"：純專有名詞
//   - "Source => KEEP" / "Source => KEEP ORIGINAL"：強制保留原文
//   - "Source => Target"：所有目標語言強制譯為 Target
//   - "[lang] Source => Target" / "[lang] Source => KEEP"：限定目標語言的規則
type GlossaryRule struct {
	Raw    string
	Lang   string
	Source string
	Target string
	Keep   bool
}

// IsDirective 回報這條規則是否為帶目標約束（譯名映射或保留原文）的雙語規則。
func (r GlossaryRule) IsDirective() bool {
	return r.Keep || r.Target != ""
}

// DedupeKey 回傳用於去重的規範鍵：(小寫語言, 小寫原文)。
func (r GlossaryRule) DedupeKey() string {
	return strings.ToLower(r.Lang) + "\x00" + strings.ToLower(r.Source)
}

// Format 回傳規範化後的單行規則字串。
func (r GlossaryRule) Format() string {
	return formatGlossaryRule(r.Lang, r.Source, r.Target, r.Keep)
}

func formatGlossaryRule(lang, src, dst string, keep bool) string {
	if !keep && dst == "" {
		return src
	}
	right := dst
	if keep {
		right = "KEEP ORIGINAL"
	}
	if lang != "" {
		return fmt.Sprintf("[%s] %s => %s", lang, src, right)
	}
	return src + " => " + right
}

// 詞彙表規則解析錯誤（供 pipeline 層轉為欄位驗證常數與多語系目錄）。
var (
	ErrGlossaryEmpty          = errors.New("不可以是空字串。")
	ErrGlossaryMissingBracket = errors.New("詞彙表規則的語言標記缺少結尾「]」。")
	ErrGlossaryInvalidLang    = errors.New("詞彙表規則的語言標記不正確。")
	ErrGlossaryInvalidFormat  = errors.New("詞彙表規則格式不正確。")
	ErrGlossaryMissingSides   = errors.New("詞彙表規則「=>」兩側都必須有內容。")
	ErrGlossaryMultipleArrows = errors.New("詞彙表規則只能有一個「=>」。")
)

// ParseGlossaryRule 解析單條詞彙表規則；純專有名詞可直接通過以維持相容。
func ParseGlossaryRule(raw string) (GlossaryRule, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return GlossaryRule{}, ErrGlossaryEmpty
	}
	if !strings.Contains(s, "=>") {
		return GlossaryRule{Raw: s, Source: s}, nil
	}
	lang := ""
	body := s
	if strings.HasPrefix(body, "[") {
		closeIdx := strings.IndexByte(body, ']')
		if closeIdx < 0 {
			return GlossaryRule{}, ErrGlossaryMissingBracket
		}
		langRaw := strings.TrimSpace(body[1:closeIdx])
		if !glossaryLangPattern.MatchString(langRaw) {
			return GlossaryRule{}, ErrGlossaryInvalidLang
		}
		lang = langtag.Parse(langRaw).String()
		if lang == "" {
			return GlossaryRule{}, ErrGlossaryInvalidLang
		}
		body = strings.TrimSpace(body[closeIdx+1:])
	}
	src, dst, ok := strings.Cut(body, "=>")
	if !ok {
		return GlossaryRule{}, ErrGlossaryInvalidFormat
	}
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)
	if src == "" || dst == "" {
		return GlossaryRule{}, ErrGlossaryMissingSides
	}
	if strings.Contains(dst, "=>") {
		return GlossaryRule{}, ErrGlossaryMultipleArrows
	}
	if strings.EqualFold(dst, "KEEP") || strings.EqualFold(dst, "KEEP ORIGINAL") {
		return GlossaryRule{
			Raw:    formatGlossaryRule(lang, src, "", true),
			Lang:   lang,
			Source: src,
			Keep:   true,
		}, nil
	}
	return GlossaryRule{
		Raw:    formatGlossaryRule(lang, src, dst, false),
		Lang:   lang,
		Source: src,
		Target: dst,
	}, nil
}

// ParseGlossaryRules 批次解析詞彙表條目，無法解析的條目視為純專有名詞以容錯舊資料。
func ParseGlossaryRules(terms []string) []GlossaryRule {
	out := make([]GlossaryRule, 0, len(terms))
	for _, t := range terms {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		r, err := ParseGlossaryRule(t)
		if err != nil {
			r = GlossaryRule{Raw: t, Source: t}
		}
		out = append(out, r)
	}
	return out
}

// GlossarySources 抽出詞彙表中所有不重複的原文（供 correct 步驟使用）。
func GlossarySources(terms []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range ParseGlossaryRules(terms) {
		k := strings.ToLower(r.Source)
		if !seen[k] {
			seen[k] = true
			out = append(out, r.Source)
		}
	}
	return out
}

// FilterGlossaryForTarget 針對目標語言挑出適用的詞彙規則：
// 未指定語言的規則適用所有目標；同一個原文若有多條規則，採用語言匹配分數較高者。
func FilterGlossaryForTarget(terms []string, targetLang string) []GlossaryRule {
	type picked struct {
		rule  GlossaryRule
		score int
		order int
	}
	bySource := map[string]picked{}
	order := 0
	for _, r := range ParseGlossaryRules(terms) {
		score := glossaryLangMatchScore(r.Lang, targetLang)
		if score == 0 {
			continue
		}
		k := strings.ToLower(r.Source)
		cur, exists := bySource[k]
		if !exists {
			bySource[k] = picked{rule: r, score: score, order: order}
			order++
			continue
		}
		// 較精確的目標語言規則（或同分下將純專有名詞升級為映射規則）勝出，同時維持首次出現順位。
		if score > cur.score || (score == cur.score && r.IsDirective() && !cur.rule.IsDirective()) {
			bySource[k] = picked{rule: r, score: score, order: cur.order}
		}
	}
	items := make([]picked, 0, len(bySource))
	for _, p := range bySource {
		items = append(items, p)
	}
	slices.SortFunc(items, func(a, b picked) int {
		return a.order - b.order
	})
	out := make([]GlossaryRule, len(items))
	for i, it := range items {
		out[i] = it.rule
	}
	return out
}

// FormatGlossaryRules 將規則轉成送進 <video_metadata>.glossary 的精簡文字清單（移除已篩選的 [lang] 前綴）。
func FormatGlossaryRules(rules []GlossaryRule) []string {
	if len(rules) == 0 {
		return nil
	}
	out := make([]string, len(rules))
	for i, r := range rules {
		out[i] = formatGlossaryRule("", r.Source, r.Target, r.Keep)
	}
	return out
}

func glossaryLangMatchScore(ruleLang, targetLang string) int {
	if ruleLang == "" {
		return 1
	}
	if targetLang == "" {
		return 0
	}
	if langtag.Equal(ruleLang, targetLang) {
		return 5
	}
	rt, tt := langtag.Parse(ruleLang), langtag.Parse(targetLang)
	if rt.Lang == "" || rt.Lang != tt.Lang {
		return 0
	}
	if rt.Ext != "" && rt.Ext != tt.Ext {
		return 0
	}
	rs, ts := effectiveLangScript(ruleLang, rt), effectiveLangScript(targetLang, tt)
	if rs != "" && rs != ts {
		return 0
	}
	if rt.Region != "" && rt.Region != tt.Region {
		return 0
	}
	score := 2
	if rs != "" && rs == ts {
		score++
	}
	if rt.Region != "" && rt.Region == tt.Region {
		score++
	}
	if rt.Ext != "" && rt.Ext == tt.Ext {
		score++
	}
	return score
}

func effectiveLangScript(raw string, t langtag.Tag) string {
	if t.Lang == "zh" {
		if s := langtag.ChineseScript(raw); s != "" {
			return s
		}
	}
	return t.Script
}

// CheckGlossaryRules 以 Longest-Match-First（長詞優先）掃描原文，檢查命中的強制規則是否套用在譯文中。
// 只檢查帶 => 的強制規則（Keep 或 Target 非空）；純專有名詞不限制譯法。
func CheckGlossaryRules(src, out string, rules []GlossaryRule) (*GlossaryRule, bool) {
	directives := make([]GlossaryRule, 0, len(rules))
	for _, r := range rules {
		if r.IsDirective() && r.Source != "" {
			directives = append(directives, r)
		}
	}
	if len(directives) == 0 {
		return nil, true
	}
	// 長詞優先：先依字元數降序，確保複合詞（如 Prompt Caching）優先消耗區間，避免被子詞（Prompt）搶先命中。
	slices.SortStableFunc(directives, func(a, b GlossaryRule) int {
		return utf8.RuneCountInString(b.Source) - utf8.RuneCountInString(a.Source)
	})
	srcClean := strings.ReplaceAll(src, SplitMarker, " ")
	outClean := strings.ReplaceAll(out, SplitMarker, " ")
	srcLower := asciiLower(srcClean)
	outLower := asciiLower(outClean)

	var consumed [][2]int
	for _, r := range directives {
		needle := asciiLower(r.Source)
		spans := findAllUnconsumedMatches(srcLower, needle, consumed)
		if len(spans) == 0 {
			continue
		}
		consumed = append(consumed, spans...)
		want := r.Target
		if r.Keep {
			want = r.Source
		}
		if !containsGlossaryTerm(outLower, asciiLower(want)) {
			violated := r
			return &violated, false
		}
	}
	return nil, true
}

func findAllUnconsumedMatches(haystack, needle string, consumed [][2]int) [][2]int {
	if needle == "" {
		return nil
	}
	var spans [][2]int
	offset := 0
	for offset < len(haystack) {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			break
		}
		start := offset + idx
		end := start + len(needle)
		if hasTermBoundary(haystack, needle, start, end) && !overlapsConsumed(start, end, consumed) {
			spans = append(spans, [2]int{start, end})
			offset = end
			continue
		}
		offset = start + 1
	}
	return spans
}

func containsGlossaryTerm(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		if hasTermBoundary(haystack, needle, start, end) {
			return true
		}
		offset = start + 1
	}
}

func hasTermBoundary(haystack, needle string, start, end int) bool {
	if len(needle) == 0 {
		return false
	}
	if isASCIIAlnum(needle[0]) && start > 0 && isASCIIAlnum(haystack[start-1]) {
		return false
	}
	if isASCIIAlnum(needle[len(needle)-1]) && end < len(haystack) && isASCIIAlnum(haystack[end]) {
		return false
	}
	return true
}

func overlapsConsumed(start, end int, consumed [][2]int) bool {
	for _, c := range consumed {
		if start < c[1] && end > c[0] {
			return true
		}
	}
	return false
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// asciiLower 只將 ASCII 大寫轉為小寫，保證與原字串 byte 索引 1:1 對齊。
func asciiLower(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
