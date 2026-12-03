package llm

import (
	"strings"
	"testing"
)

func TestProofreadSpecValidate(t *testing.T) {
	opts := ProofreadOptions{
		Target:        "zh-Hant-TW",
		Reflect:       true,
		MinRatio:      0.3,
		MaxRatio:      3.0,
		MinSimilarity: DefaultProofreadSimilarity,
		Glossary:      []string{"[zh-Hant] Prompt Caching => 提示快取", "Go => KEEP"},
	}
	spec := ProofreadSpec(opts)
	if err := spec.Ready(); err != nil {
		t.Fatal(err)
	}
	if spec.OutputScale != 3 {
		t.Errorf("OutputScale = %d，預期 3", spec.OutputScale)
	}

	in := ChunkInput{
		Chunk:  Chunk{Index: 1, From: 1, To: 2},
		Chunks: 1,
		ProofreadCues: []ProofreadCue{
			{I: 1, Source: "We use Prompt Caching in Go.", Draft: "我們在 Go 中使用提示詞快取。"},
			{I: 2, Source: "It reduces API latency.", Draft: "它降低了 API 的延遲時間。"},
		},
	}
	if got := OutputBudgetFor(in, spec.OutputScale); got < 2048 {
		t.Errorf("OutputBudgetFor = %d", got)
	}

	good := `{"cues":[
		{"i":1,"reflection":"提示詞快取依詞彙表修正為提示快取。","text":"我們在 Go 裡使用提示快取。"},
		{"i":2,"reflection":"調整語序更符合口語習慣。","text":"這能有效降低 API 延遲。"}
	]}`
	if _, verr := spec.Validate(in, []byte(good)); verr != nil {
		t.Fatalf("合法輸出失敗：%v", verr)
	}

	// 未符合詞彙表
	badGlossary := `{"cues":[
		{"i":1,"reflection":"ok","text":"我們在 Go 裡使用快取機制。"},
		{"i":2,"reflection":"ok","text":"這能降低 API 延遲。"}
	]}`
	if _, verr := spec.Validate(in, []byte(badGlossary)); verr == nil || verr.Reason != ReasonGlossary {
		t.Errorf("違反詞彙表應報 glossary：%v", verr)
	}

	// 與初譯差異過大（低於 MinSimilarity）
	badSim := `{"cues":[
		{"i":1,"reflection":"ok","text":"我們在 Go 裡使用提示快取。"},
		{"i":2,"reflection":"ok","text":"今天天氣晴朗適合出門旅遊散步。"}
	]}`
	if _, verr := spec.Validate(in, []byte(badSim)); verr == nil || verr.Reason != ReasonSimilarity {
		t.Errorf("改寫偏離初譯過多應報 similarity：%v", verr)
	}

	// 關閉反思模式使用 {i, text} schema
	plainSpec := ProofreadSpec(ProofreadOptions{Target: "zh-Hant-TW", Reflect: false, MinRatio: 0.3, MaxRatio: 3.0})
	if err := plainSpec.Ready(); err != nil {
		t.Fatal(err)
	}
	plain := `{"cues":[{"i":1,"text":"我們在 Go 裡使用提示快取。"},{"i":2,"text":"這能降低 API 延遲。"}]}`
	if _, verr := plainSpec.Validate(in, []byte(plain)); verr != nil {
		t.Fatalf("非反思模式失敗：%v", verr)
	}
	// 缺少第二句時回報精確 missing cue IDs
	missing := `{"cues":[{"i":1,"text":"我們在 Go 裡使用提示快取。"}]}`
	if _, verr := plainSpec.Validate(in, []byte(missing)); verr == nil || verr.Reason != ReasonCueCount || !strings.Contains(verr.Message, "missing cue IDs: [2]") {
		t.Errorf("缺漏句號應回報明確診斷：%v", verr)
	}
}

func TestProofreadCheckUnitLocalizeUnchanged(t *testing.T) {
	locOpts := ProofreadOptions{
		Source:        "zh-Hans",
		Target:        "zh-Hant-TW",
		MinRatio:      0.3,
		MaxRatio:      3.0,
		MinSimilarity: DefaultProofreadSimilarity,
	}
	// 中文在地化時，字形與用語本就相容的句子不改動應通過。
	if reason, detail := locOpts.CheckUnit("今天下午一起去吃午餐。", "今天下午一起去吃午餐。", "今天下午一起去吃午餐。"); reason != "" {
		t.Errorf("在地化不需改動的合法句子不應失敗：%s (%s)", reason, detail)
	}
	// 若原文含簡體特有字而未轉換，仍應被語言檢查攔下。
	if reason, _ := locOpts.CheckUnit("这个软件很好用。", "這個軟體很好用。", "这个软件很好用。"); reason != ReasonWrongLanguage {
		t.Errorf("未轉換的簡體原文應報 wrong_language，實際：%q", reason)
	}
	// 跨語翻譯（en -> zh-Hant-TW）原封不動退回原文仍應報 untranslated。
	crossOpts := ProofreadOptions{
		Source:        "en",
		Target:        "zh-Hant-TW",
		MinRatio:      0.3,
		MaxRatio:      3.0,
		MinSimilarity: DefaultProofreadSimilarity,
	}
	if reason, _ := crossOpts.CheckUnit("We use Prompt Caching in production.", "我們在正式環境使用提示快取。", "We use Prompt Caching in production."); reason != ReasonUntranslated {
		t.Errorf("跨語退回原文應報 untranslated，實際：%q", reason)
	}
}
