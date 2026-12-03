package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/langtag"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/validate"
	"github.com/cxyfer/notesteme/internal/zhconv"
)

// 詞彙表的上限：詞彙表會整份放進每個請求的固定前綴（COR-R4），不能無限制地成長。
const (
	MaxGlossaryTerms     = 500
	MaxGlossaryTermRunes = 100
	// MaxGlossaryRuleRunes 是帶「=>」的雙語映射規則長度上限（純詞條仍受 MaxGlossaryTermRunes 限制，符合 GLOS 規格）。
	MaxGlossaryRuleRunes = 200
	// maxTermCandidatesPerChannel 是一個頻道最多累積的術語候選（任何狀態）：候選來自模型的輸出，
	// 惡意字幕不能靠它讓資料庫無限制成長。
	maxTermCandidatesPerChannel = 500
)

// 詞彙表 API 的範圍；與 store 的 scope 相同。
const (
	GlossaryScopeGlobal  = store.GlossaryGlobal
	GlossaryScopeChannel = store.GlossaryChannel
)

// ErrTermCandidateDecided 表示術語候選已經核可或拒絕過，不能改成另一個結果。
var ErrTermCandidateDecided = errors.New("這個術語候選已經決定過了")

// ErrGlossaryScope 表示詞彙表的 scope 不是 global 或 channel。
var ErrGlossaryScope = errors.New("詞彙表的範圍只能是 global 或 channel")

// NormalizeGlossaryTerms 檢查並整理使用者提供的詞彙表：去掉前後空白、不可以有空字串或控制字元、
// 純詞最多 MaxGlossaryTermRunes 個字元（雙語規則最多 MaxGlossaryRuleRunes 個）、最多 MaxGlossaryTerms 個；
// 若為帶「=>」的雙語映射規則則驗證語法；大小寫相同的同鍵重複只留第一個。
func NormalizeGlossaryTerms(terms []string) ([]string, error) {
	var bad []validate.FieldError
	if len(terms) > MaxGlossaryTerms {
		bad = append(bad, validate.FieldError{Path: "terms", Message: fmt.Sprintf("最多 %d 個詞。", MaxGlossaryTerms)})
		return nil, invalidFields(bad)
	}
	out := make([]string, 0, len(terms))
	seen := map[string]bool{}
	for i, t := range terms {
		t = strings.TrimSpace(t)
		path := fmt.Sprintf("terms[%d]", i)
		maxRunes := MaxGlossaryTermRunes
		isRule := strings.Contains(t, "=>")
		if isRule {
			maxRunes = MaxGlossaryRuleRunes
		}
		switch {
		case t == "":
			bad = append(bad, validate.FieldError{Path: path, Message: "不可以是空字串。"})
		case utf8.RuneCountInString(t) > maxRunes:
			bad = append(bad, validate.FieldError{Path: path, Message: fmt.Sprintf("最多 %d 個字元。", maxRunes)})
		case strings.ContainsFunc(t, unicode.IsControl):
			bad = append(bad, validate.FieldError{Path: path, Message: "不可以含控制字元（包含換行）。"})
		default:
			key := strings.ToLower(t)
			if isRule {
				r, err := llm.ParseGlossaryRule(t)
				if err != nil {
					bad = append(bad, validate.FieldError{Path: path, Message: glossaryRuleErrorMessage(err)})
					continue
				}
				key = r.DedupeKey()
			}
			if !seen[key] {
				seen[key] = true
				out = append(out, t)
			}
		}
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	return out, nil
}

func glossaryRuleErrorMessage(err error) string {
	switch {
	case errors.Is(err, llm.ErrGlossaryMissingBracket):
		return "詞彙表規則的語言標記缺少結尾「]」。"
	case errors.Is(err, llm.ErrGlossaryInvalidLang):
		return "詞彙表規則的語言標記不正確。"
	case errors.Is(err, llm.ErrGlossaryMissingSides):
		return "詞彙表規則「=>」兩側都必須有內容。"
	case errors.Is(err, llm.ErrGlossaryMultipleArrows):
		return "詞彙表規則只能有一個「=>」。"
	default:
		return "詞彙表規則格式不正確。"
	}
}

// mergeTerms 依序合併詞彙表，同語言與同原文（大小寫相同）的重複只留第一次出現的寫法。
func mergeTerms(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range lists {
		for _, t := range l {
			if t == "" {
				continue
			}
			key := strings.ToLower(t)
			if strings.Contains(t, "=>") {
				if r, err := llm.ParseGlossaryRule(t); err == nil {
					key = r.DedupeKey()
				}
			}
			if !seen[key] {
				seen[key] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// glossaryTerms 合併影音適用的詞彙表（COR-R4）：全域、頻道（詞彙表 API）、處理方案與頻道覆寫的 glossary。
// 影片標題與說明、章節名稱本來就在 <video_metadata> 中，不重複放進詞彙表。
func (p *Pipeline) glossaryTerms(ctx context.Context, it store.Item, eff Effective) ([]string, error) {
	r := p.st.Read()
	global, err := r.Glossary(ctx, store.GlossaryGlobal, store.GlobalGlossaryID)
	if err != nil {
		return nil, err
	}
	var channel store.Glossary
	if it.ChannelID != "" {
		if channel, err = r.Glossary(ctx, store.GlossaryChannel, it.ChannelID); err != nil {
			return nil, err
		}
	}
	return mergeTerms(global.Terms, channel.Terms, eff.Glossary()), nil
}

// glossaryForSource 把詞彙表轉成原文的字形（COR-R4、S6-Q2）：原文是中文時用 zhconv.GlossaryTable 的轉換表
// （簡體 tw2sp、台灣繁體 s2twp…）；原文標記沒有簡繁（例如 zh）時依字幕內容判斷（withDetectedScript）；
// 不是中文或無法判斷時原樣使用。對帶 => 的雙語規則只轉換原文 Source 部分，保留目標譯名與 [lang] 限定。
func glossaryForSource(terms []string, srcLang string, cues []subtitle.Cue) []string {
	if len(terms) == 0 || !langtag.IsChinese(srcLang) {
		return terms
	}
	if langtag.ChineseScript(srcLang) == "" {
		srcLang = withDetectedScript(srcLang, cues)
	}
	table, ok := zhconv.GlossaryTable(srcLang)
	if !ok {
		return terms
	}
	out := make([]string, len(terms))
	for i, t := range terms {
		if strings.Contains(t, "=>") {
			if r, err := llm.ParseGlossaryRule(t); err == nil {
				if c, cerr := zhconv.Convert(table, r.Source); cerr == nil && c != "" {
					r.Source = c
				}
				out[i] = r.Format()
				continue
			}
		}
		c, err := zhconv.Convert(table, t)
		if err != nil {
			c = t
		}
		out[i] = c
	}
	return mergeTerms(out)
}

// glossaryForCorrect 抽出所有規則的原文字詞並轉為原文字形，避免譯名映射規則干擾原文校對。
func glossaryForCorrect(terms []string, srcLang string, cues []subtitle.Cue) []string {
	return glossaryForSource(llm.GlossarySources(terms), srcLang, cues)
}

// glossaryForTarget 把詞彙表依原文轉成原文字形後，針對目標語言篩出適用規則並回傳規則清單與格式化條目。
func glossaryForTarget(terms []string, srcLang, targetLang string, cues []subtitle.Cue) ([]llm.GlossaryRule, []string) {
	converted := glossaryForSource(terms, srcLang, cues)
	rules := llm.FilterGlossaryForTarget(converted, targetLang)
	return rules, llm.FormatGlossaryRules(rules)
}

// resolveGlossaryOwner 把 API 的 scope 與 id 換成 store 的 (scope, scope_id)。
// 全域詞彙表的 id 固定是 default；頻道的 id 是頻道的 UUID 或 <platform>:<external_id>（同頻道覆寫，D14）；
// create 為 true 時，找不到的 natural key 會建立頻道。頻道還不存在而且不建立時，scope_id 是空字串（內容是空的）。
func (p *Pipeline) resolveGlossaryOwner(ctx context.Context, r *store.Repo, scope, id string, create bool) (scopeID string, err error) {
	switch scope {
	case store.GlossaryGlobal:
		if id != store.GlobalGlossaryID {
			return "", store.ErrNotFound
		}
		return store.GlobalGlossaryID, nil
	case store.GlossaryChannel:
		return p.resolveChannelID(ctx, r, id, create)
	}
	return "", ErrGlossaryScope
}

// resolveChannelID 回傳頻道的 UUID；UUID 找不到回傳 store.ErrNotFound；natural key 找不到時，
// create 為 true 就建立，否則回傳空字串。
func (p *Pipeline) resolveChannelID(ctx context.Context, r *store.Repo, key string, create bool) (string, error) {
	platform, externalID, natural := splitChannelKey(key)
	if !natural {
		ch, err := r.ChannelByID(ctx, key)
		return ch.ID, err
	}
	if err := checkChannelKey(platform, externalID); err != nil {
		return "", err
	}
	ch, err := r.ChannelByKey(ctx, platform, externalID)
	if errors.Is(err, store.ErrNotFound) {
		if !create {
			return "", nil
		}
		return r.UpsertChannel(ctx, store.Channel{Platform: platform, ExternalID: externalID})
	}
	return ch.ID, err
}

// Glossary 讀取詞彙表（COR-R4）；還沒有儲存過、或頻道還不存在時 Terms 是空的。
func (p *Pipeline) Glossary(ctx context.Context, scope, id string) (store.Glossary, error) {
	r := p.st.Read()
	scopeID, err := p.resolveGlossaryOwner(ctx, r, scope, id, false)
	if err != nil {
		return store.Glossary{}, err
	}
	if scopeID == "" {
		return store.Glossary{Scope: scope, ScopeID: id, Terms: []string{}}, nil
	}
	return r.Glossary(ctx, scope, scopeID)
}

// PutGlossary 整份取代詞彙表；詞彙表在每個請求的固定前綴中，所以內容先檢查並整理（NormalizeGlossaryTerms）。
func (p *Pipeline) PutGlossary(ctx context.Context, scope, id string, terms []string) (store.Glossary, error) {
	terms, err := NormalizeGlossaryTerms(terms)
	if err != nil {
		return store.Glossary{}, err
	}
	var out store.Glossary
	err = p.st.Tx(ctx, func(r *store.Repo) error {
		scopeID, err := p.resolveGlossaryOwner(ctx, r, scope, id, true)
		if err != nil {
			return err
		}
		if err := r.PutGlossary(ctx, scope, scopeID, terms); err != nil {
			return err
		}
		out, err = r.Glossary(ctx, scope, scopeID)
		return err
	})
	return out, err
}

// TermCandidates 列出頻道的術語候選（COR-R6）；頻道還不存在時是空的。
func (p *Pipeline) TermCandidates(ctx context.Context, channelKey string) ([]store.TermCandidate, error) {
	r := p.st.Read()
	id, err := p.resolveChannelID(ctx, r, channelKey, false)
	if err != nil || id == "" {
		return []store.TermCandidate{}, err
	}
	return r.TermCandidates(ctx, id)
}

// DecideTermCandidate 核可或拒絕頻道的術語候選（COR-R6）：state 是 accepted 或 rejected，詞加進頻道詞彙表。
// 這是 M2 的呼叫方式（只有 state），等同 DecideTermCandidateWith 省略 term 與 scope。
func (p *Pipeline) DecideTermCandidate(ctx context.Context, channelKey, candidateID, state string) (store.TermCandidate, error) {
	return p.DecideTermCandidateWith(ctx, channelKey, candidateID, TermDecisionInput{State: state})
}
