package profile

import (
	"github.com/cxyfer/notesteme/internal/langtag"
	"github.com/cxyfer/notesteme/internal/zhconv"
)

// TargetKind 是一個目標語言的處理方式（TRN-R8～R10）。
type TargetKind string

const (
	// TargetSame：與原文相同，或只差字形而沒有轉換表（S6-Q3）；不需要處理。
	TargetSame TargetKind = "same"
	// TargetConvert：中文字形之間用 OpenCC 轉換（TRN-R8）。
	TargetConvert TargetKind = "convert"
	// TargetLocalize：先用 OpenCC 轉字形，再由 LLM 修正用詞（TRN-R9，S6b）。
	TargetLocalize TargetKind = "localize"
	// TargetTranslate：需要 LLM 翻譯（S6b）。
	TargetTranslate TargetKind = "translate"
)

// TargetPlan 是一個目標語言的處理方式。
type TargetPlan struct {
	Lang string
	Kind TargetKind
	// Table 只在 Convert、Localize 時有值；Localize 的轉換表不含詞彙轉換（例如台灣用 s2tw）。
	Table zhconv.Table
}

// StageContext 是解析步驟執行方式時需要的影音資訊；由呼叫端從資料庫或 Probe 取得。
type StageContext struct {
	// SourceLang 是 translate 輸入字幕的語言，不是 items.original_lang；
	// 還沒有字幕時退回 items.original_lang；中文沒有 script 時已用字元補上。
	// 空字串代表不知道原文語言：每個目標都需要翻譯（TargetTranslate）。
	SourceLang string
	// ManualCaptions 為 true 時，影音採用的字幕來源是人工字幕（kind manual）：segment 預設略過（SEG-R1）。
	ManualCaptions bool
	// Platform 是影音的平台（items.platform）；sponsorblock 只對 YouTube 執行（SPB-R1）。
	Platform string
	// PlatformChapters 是 metadata 取得的平台章節數；2 個以上時 chapters 直接採用（CHAP-R1）。
	PlatformChapters int
	// AudioOnly 為 true 時影音沒有影像串流（Podcast、只有音訊的本機檔案）：frames 略過（audio_only，FRM-R1）。
	AudioOnly bool
	// FramesUnsupported 為 true 時，已關聯的媒體平台不支援擷取關鍵畫面（例如 Bilibili）：frames 略過（not_applicable）。
	FramesUnsupported bool
}

// StageResolution 是步驟在一份生效設定下的執行方式。
type StageResolution struct {
	Stage    string
	Executor string // ExecutorLocal、API、Agent、Off、OpenCC
	Provider string
	Model    string
	Prompt   string
	// Skip 為 true 時，這個步驟不建任務、不呼叫任何東西，前進到它時直接標成 skipped（原因是 Reason）。
	Skip   bool
	Reason string // Skip 時為 Skip* 常數其中之一
	// Wanted 只在 translate 有值：這份設定要求產生譯文的目標語言（正規化後，不含與原文相同的）。
	Wanted []string
	// Chunks 是重跑時只重新送出的 chunk（POST /rerun 的 chunks，LLM-R8）；只用於重跑的起點步驟。
	Chunks []int
	// ReuseCandidates 是重跑 frames 時的 reuse_candidates（FRM-R13）；只用於重跑的起點步驟。
	ReuseCandidates bool
	// Vaults 只在 publish 有值：outputs 中 target 為 vault 的 vault ID（依出現順序、不重複）。
	Vaults []string
}

// PlanTargets 依原文語言與 language 設定決定每個目標語言的處理方式。目標去重（語言標記正規化後相同的只留第一個），順序不變。
// TargetPlan.Lang 是正規化後的標記（zh_hant_tw → zh-Hant-TW）。
// sourceLang 為空代表不知道原文語言：每個目標都需要翻譯。
func PlanTargets(sourceLang string, lang Language) []TargetPlan {
	strategy := zhconv.StrategyConvert
	if lang.VariantStrategy == string(zhconv.StrategyLocalize) {
		strategy = zhconv.StrategyLocalize
	}
	var plans []TargetPlan
	seen := map[string]bool{}
	for _, target := range lang.Targets {
		key := langtag.Parse(target).String()
		if seen[key] {
			continue
		}
		seen[key] = true
		plan := planTarget(sourceLang, target, strategy)
		plan.Lang = key
		plans = append(plans, plan)
	}
	return plans
}

func planTarget(source, target string, strategy zhconv.Strategy) TargetPlan {
	p := TargetPlan{Lang: target, Kind: TargetTranslate}
	switch {
	case langtag.Equal(source, target):
		p.Kind = TargetSame
	case langtag.IsChinese(target) && langtag.Parse(target).Script != "" && langtag.ChineseScript(target) == "":
		// 目標明確指定漢字以外的文字（zh-Latn-TW、zh-Bopo-TW）：OpenCC 只轉換漢字，交給翻譯。
	case langtag.IsChinese(source) && langtag.IsChinese(target) && differentChineseLanguage(source, target):
		// 雙方明確指定不同的 extlang（zh-cmn 與 zh-yue）：是不同的語言，不只是字形，OpenCC 處理不了。
	case langtag.IsChinese(source) && langtag.IsChinese(target) && langtag.ChineseScript(source) != "":
		// 原文的字形已知：有轉換表就轉換；沒有（同一字形，或目標沒有指定字形）就視為相同語言（S6-Q3）。
		if t, ok := zhconv.TableFor(source, target, strategy); ok {
			p.Kind, p.Table = TargetConvert, t
			if strategy == zhconv.StrategyLocalize {
				p.Kind = TargetLocalize
			}
		} else {
			p.Kind = TargetSame
		}
	}
	return p
}

// differentChineseLanguage 回報兩個中文標記是否都明確指定了 extlang、而且不同。
func differentChineseLanguage(a, b string) bool {
	ea, eb := langtag.Parse(a).Ext, langtag.Parse(b).Ext
	return ea != "" && eb != "" && ea != eb
}

// AllConvert 回報不是 same 的目標是否全部都是 convert（而且至少有一個）。
func AllConvert(plans []TargetPlan) bool {
	n := 0
	for _, t := range plans {
		switch t.Kind {
		case TargetSame:
		case TargetConvert:
			n++
		default:
			return false
		}
	}
	return n > 0
}
