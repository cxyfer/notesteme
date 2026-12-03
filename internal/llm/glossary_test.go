package llm

import (
	"slices"
	"strings"
	"testing"
)

func TestParseGlossaryRule(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    GlossaryRule
		wantErr bool
	}{
		{"純詞", "  Kafka  ", GlossaryRule{Raw: "Kafka", Source: "Kafka"}, false},
		{"指定譯名", "Prompt Caching => 提示快取", GlossaryRule{Raw: "Prompt Caching => 提示快取", Source: "Prompt Caching", Target: "提示快取"}, false},
		{"KEEP", "Kubernetes => keep", GlossaryRule{Raw: "Kubernetes => KEEP ORIGINAL", Source: "Kubernetes", Keep: true}, false},
		{"KEEP ORIGINAL", "Docker => KEEP ORIGINAL", GlossaryRule{Raw: "Docker => KEEP ORIGINAL", Source: "Docker", Keep: true}, false},
		{"限定語言", "[zh_hant_tw] memory => 記憶體", GlossaryRule{Raw: "[zh-Hant-TW] memory => 記憶體", Lang: "zh-Hant-TW", Source: "memory", Target: "記憶體"}, false},
		{"限定語言KEEP", "[ja] API => KEEP", GlossaryRule{Raw: "[ja] API => KEEP ORIGINAL", Lang: "ja", Source: "API", Keep: true}, false},
		{"空字串", "   ", GlossaryRule{}, true},
		{"缺右側", "Kafka =>   ", GlossaryRule{}, true},
		{"缺左側", " => 卡夫卡", GlossaryRule{}, true},
		{"多餘箭頭", "a => b => c", GlossaryRule{}, true},
		{"未閉合括號", "[zh-Hant memory => 記憶體", GlossaryRule{}, true},
		{"空語言標記", "[] memory => 記憶體", GlossaryRule{}, true},
		{"無效語言標記", "[zh tw] memory => 記憶體", GlossaryRule{}, true},
	}
	for _, tc := range cases {
		got, err := ParseGlossaryRule(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s：err = %v，wantErr = %v", tc.name, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("%s：got = %+v，want = %+v", tc.name, got, tc.want)
		}
	}
}

func TestFilterGlossaryForTarget(t *testing.T) {
	terms := []string{
		"Kafka",
		"memory => 記憶",
		"[zh-Hant] memory => 記憶體",
		"[zh-Hans] memory => 内存",
		"[zh-Hant-TW] container => 容器",
		"Docker => KEEP",
	}
	hant := FilterGlossaryForTarget(terms, "zh-TW")
	gotHant := FormatGlossaryRules(hant)
	wantHant := []string{"Kafka", "memory => 記憶體", "container => 容器", "Docker => KEEP ORIGINAL"}
	if !slices.Equal(gotHant, wantHant) {
		t.Errorf("zh-TW 過濾結果 = %q，預期 %q", gotHant, wantHant)
	}

	hans := FormatGlossaryRules(FilterGlossaryForTarget(terms, "zh-Hans-CN"))
	wantHans := []string{"Kafka", "memory => 内存", "Docker => KEEP ORIGINAL"}
	if !slices.Equal(hans, wantHans) {
		t.Errorf("zh-Hans-CN 過濾結果 = %q，預期 %q", hans, wantHans)
	}

	en := FormatGlossaryRules(FilterGlossaryForTarget(terms, "en"))
	wantEn := []string{"Kafka", "memory => 記憶", "Docker => KEEP ORIGINAL"}
	if !slices.Equal(en, wantEn) {
		t.Errorf("en 過濾結果 = %q，預期 %q", en, wantEn)
	}

	sources := GlossarySources(terms)
	wantSources := []string{"Kafka", "memory", "container", "Docker"}
	if !slices.Equal(sources, wantSources) {
		t.Errorf("GlossarySources = %q，預期 %q", sources, wantSources)
	}
}

func TestCheckGlossaryRules(t *testing.T) {
	rules := ParseGlossaryRules([]string{
		"Kafka",
		"Prompt => 提示詞",
		"Prompt Caching => 提示快取",
		"Go => KEEP",
		"容器 => container",
	})
	// 長詞優先：原文是 Prompt Caching，不能被子詞 Prompt 誤檢。
	if v, ok := CheckGlossaryRules("We use Prompt Caching in production.", "我們在正式環境使用提示快取。", rules); !ok {
		t.Errorf("長詞優先應該通過，但失敗：%v", v)
	}
	// 同一句重複出現複合詞時，每一次出現都應被消耗，不能讓第二次出現誤觸發子詞 Prompt。
	if v, ok := CheckGlossaryRules("Prompt Caching improves latency; Prompt Caching saves money.", "提示快取能降低延遲，提示快取也能省錢。", rules); !ok {
		t.Errorf("重複出現複合詞應該通過，但失敗：%v", v)
	}
	// 同時出現複合詞與獨立子詞時，子詞規則仍須生效。
	if v, ok := CheckGlossaryRules("Prompt Caching needs a good Prompt.", "提示快取需要好的輸入。", rules); ok || v == nil || v.Source != "Prompt" {
		t.Errorf("獨立出現的子詞 Prompt 未依規則翻譯應該失敗：%v", v)
	}
	if v, ok := CheckGlossaryRules("We use Prompt Caching.", "我們使用提示詞功能。", rules); ok || v == nil || v.Source != "Prompt Caching" {
		t.Errorf("未用提示快取應該失敗並指出 Prompt Caching：%v", v)
	}
	// ASCII 詞邊界："going" 不應誤中 "Go"。
	if v, ok := CheckGlossaryRules("I am going home.", "我要回家了。", rules); !ok {
		t.Errorf("詞邊界誤中：%v", v)
	}
	if v, ok := CheckGlossaryRules("Learn Go today.", "今天學習 Go 語言。", rules); !ok {
		t.Errorf("保留原文 Go 應該通過：%v", v)
	}
	if v, ok := CheckGlossaryRules("Learn Go today.", "今天學習 Golang。", rules); ok || v == nil || v.Source != "Go" {
		t.Errorf("寫成 Golang 應違反 KEEP：%v", v)
	}
	// 含 ⟨|⟩ 切分標記的句群也能正確匹配。
	if v, ok := CheckGlossaryRules("Use Prompt⟨|⟩Caching now.", "立即使用提示快取。", rules); !ok {
		t.Errorf("含切分標記的複合詞應該通過：%v", v)
	}
	// 非 ASCII 子字串與譯文大小寫不敏感。
	if v, ok := CheckGlossaryRules("建立一個容器來執行。", "Create a Container to run.", rules); !ok {
		t.Errorf("CJK 原文詞與譯文大小寫應通過：%v", v)
	}
}

func FuzzParseGlossaryRule(f *testing.F) {
	for _, seed := range []string{
		"Kafka",
		"a => b",
		"[zh-Hant-TW] token => 權杖",
		"[en] API => KEEP ORIGINAL",
		"=>",
		"[bad",
		"[] a => b",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		r, err := ParseGlossaryRule(s)
		if err != nil {
			return
		}
		if strings.TrimSpace(r.Source) == "" {
			t.Fatalf("通過解析但 Source 為空：%+v", r)
		}
		if r.Keep && r.Target != "" {
			t.Fatalf("Keep 與 Target 不該同時成立：%+v", r)
		}
	})
}
