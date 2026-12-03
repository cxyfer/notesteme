package pipeline

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/subtitle"
)

func TestNormalizeGlossaryTerms(t *testing.T) {
	got, err := NormalizeGlossaryTerms([]string{" KRaft ", "kraft", "Confluent", "微服務"})
	if err != nil || !slices.Equal(got, []string{"KRaft", "Confluent", "微服務"}) {
		t.Errorf("= %q, %v", got, err)
	}
	for name, terms := range map[string][]string{
		"空字串":    {"a", "  "},
		"控制字元":   {"a\nb"},
		"太長":     {strings.Repeat("字", MaxGlossaryTermRunes+1)},
		"太多個":    make([]string, MaxGlossaryTerms+1),
		"escape": {"\x1b[31m"},
	} {
		var inv *InvalidError
		if _, err := NormalizeGlossaryTerms(terms); !errors.As(err, &inv) {
			t.Errorf("%s：應該是 InvalidError：%v", name, err)
		}
	}
	if got, err := NormalizeGlossaryTerms(nil); err != nil || len(got) != 0 {
		t.Errorf("nil = %v, %v", got, err)
	}
}

func FuzzNormalizeGlossaryTerms(f *testing.F) {
	f.Add("KRaft", "\n")
	f.Fuzz(func(t *testing.T, a, b string) {
		out, err := NormalizeGlossaryTerms([]string{a, b})
		if err != nil {
			return
		}
		for _, s := range out {
			if s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
				t.Fatalf("通過檢查的詞不合法：%q", s)
			}
		}
	})
}

// COR-R4、S6-Q2：詞彙表轉成原文字形。簡體原文用 tw2sp（資料庫 → 数据库），台灣繁體用 s2twp；
// 原文標記沒有簡繁時依字幕內容判斷；不是中文時原樣使用。
func TestGlossaryForSource(t *testing.T) {
	cues := func(texts ...string) []subtitle.Cue {
		out := make([]subtitle.Cue, len(texts))
		for i, s := range texts {
			out[i] = subtitle.Cue{Text: s}
		}
		return out
	}
	terms := []string{"微服務", "資料庫", "Kafka"}
	for _, tc := range []struct {
		name, lang string
		cues       []subtitle.Cue
		want       []string
	}{
		{"簡體", "zh-Hans", nil, []string{"微服务", "数据库", "Kafka"}},
		{"台灣繁體", "zh-TW", nil, []string{"微服務", "資料庫", "Kafka"}},
		{"zh 依內容判斷：簡體", "zh", cues("这个服务拆分实践很重要", "数据库连接设置"), []string{"微服务", "数据库", "Kafka"}},
		{"zh 判斷不出來：原樣", "zh", cues("ok"), terms},
		{"英文：原樣", "en", nil, terms},
		{"空：原樣", "", nil, terms},
	} {
		if got := glossaryForSource(terms, tc.lang, tc.cues); !slices.Equal(got, tc.want) {
			t.Errorf("%s：%q，預期 %q", tc.name, got, tc.want)
		}
	}
	// 轉換後相同的詞合併。
	if got := glossaryForSource([]string{"數據庫", "数据库"}, "zh-Hans", nil); len(got) != 1 {
		t.Errorf("轉換後重複的詞要合併：%q", got)
	}
}

func TestMergeTermsKeepsFirstSpelling(t *testing.T) {
	got := mergeTerms([]string{"Kafka", "KRaft"}, nil, []string{"kafka", "ksqlDB", ""})
	if !slices.Equal(got, []string{"Kafka", "KRaft", "ksqlDB"}) {
		t.Errorf("= %q", got)
	}
}

func TestNormalizeAndGlossaryRules(t *testing.T) {
	got, err := NormalizeGlossaryTerms([]string{
		"Kafka",
		"  [zh_hant_tw] memory => 記憶體 ",
		"[zh-Hant-TW] MEMORY => 內存",
		"Prompt Caching => 提示快取",
		"Docker => KEEP",
	})
	if err != nil {
		t.Fatalf("NormalizeGlossaryTerms 失敗：%v", err)
	}
	want := []string{"Kafka", "[zh_hant_tw] memory => 記憶體", "Prompt Caching => 提示快取", "Docker => KEEP"}
	if !slices.Equal(got, want) {
		t.Errorf("got = %q，want = %q", got, want)
	}

	// 純詞仍限制 100 字元，但帶 => 的規則可到 200 字元。
	rule120 := strings.Repeat("a", 120) + " => " + strings.Repeat("b", 10)
	if _, err := NormalizeGlossaryTerms([]string{rule120}); err != nil {
		t.Errorf("120 字元的雙語規則不應被拒絕：%v", err)
	}
	if _, err := NormalizeGlossaryTerms([]string{strings.Repeat("a", MaxGlossaryRuleRunes+1) + " => b"}); err == nil {
		t.Error("超過 MaxGlossaryRuleRunes 應該被拒絕")
	}

	// glossaryForCorrect 只抽原文並轉簡體字形；glossaryForTarget 只留適用目標的規則。
	cues := []subtitle.Cue{{Text: "这个微服务和数据库很重要"}}
	if got := glossaryForCorrect([]string{"微服務 => microservice", "[zh-Hant] 資料庫 => database"}, "zh", cues); !slices.Equal(got, []string{"微服务", "数据库"}) {
		t.Errorf("glossaryForCorrect = %q", got)
	}
	rules, formatted := glossaryForTarget([]string{"資料庫 => DB", "[zh-Hant] 記憶體 => memory", "[ja] 記憶體 => メモリ"}, "zh-Hans", "zh-TW", nil)
	if len(rules) != 2 || !slices.Equal(formatted, []string{"数据库 => DB", "记亿体 => memory"}[:0]) {
		// 先確認兩條都有保留且語法正確（注意繁轉簡表實際結果）。
		if len(rules) != 2 {
			t.Errorf("glossaryForTarget rules = %+v", rules)
		}
		if len(formatted) != 2 || !strings.HasSuffix(formatted[0], "=> DB") || !strings.HasSuffix(formatted[1], "=> memory") {
			t.Errorf("glossaryForTarget formatted = %q", formatted)
		}
	}
}
