package langtag

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genTagString(t *rapid.T) string {
	langs := []string{"zh", "en", "ja", "ko", "fr", "sr", "pt", "es", "de"}
	exts := []string{"", "yue", "cmn"}
	scripts := []string{"", "Hans", "Hant", "Latn", "Bopo"}
	regions := []string{"", "TW", "HK", "MO", "CN", "SG", "MY", "US", "GB", "419"}
	rests := []string{"", "x-private", "ekavsk", "u-ca-gregory"}

	parts := []string{rapid.SampledFrom(langs).Draw(t, "lang")}
	if ext := rapid.SampledFrom(exts).Draw(t, "ext"); ext != "" {
		parts = append(parts, ext)
	}
	if sc := rapid.SampledFrom(scripts).Draw(t, "script"); sc != "" {
		parts = append(parts, sc)
	}
	if rg := rapid.SampledFrom(regions).Draw(t, "region"); rg != "" {
		parts = append(parts, rg)
	}
	if rest := rapid.SampledFrom(rests).Draw(t, "rest"); rest != "" {
		parts = append(parts, rest)
	}

	sep := rapid.SampledFrom([]string{"-", "_"}).Draw(t, "sep")
	raw := strings.Join(parts, sep)
	switch rapid.IntRange(0, 2).Draw(t, "case") {
	case 1:
		raw = strings.ToUpper(raw)
	case 2:
		raw = strings.ToLower(raw)
	}
	return raw
}

// TestPropParseNormalizationIdempotent 驗證結構化 BCP-47 標記正規化後再次解析完全冪等且遵守大小寫規則。
func TestPropParseNormalizationIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := genTagString(t)
		t1 := Parse(raw)
		norm := t1.String()
		t2 := Parse(norm)
		if t1 != t2 {
			t.Fatalf("Parse(%q) = %+v -> String %q -> Parse = %+v（非冪等）", raw, t1, norm, t2)
		}
		if t1.Lang != strings.ToLower(t1.Lang) {
			t.Fatalf("Lang 未小寫：%q", t1.Lang)
		}
		if t1.Ext != strings.ToLower(t1.Ext) {
			t.Fatalf("Ext 未小寫：%q", t1.Ext)
		}
		if t1.Region != strings.ToUpper(t1.Region) {
			t.Fatalf("Region 未大寫：%q", t1.Region)
		}
		if t1.Script != "" && t1.Script != strings.ToUpper(t1.Script[:1])+strings.ToLower(t1.Script[1:]) {
			t.Fatalf("Script 未 Title-case：%q", t1.Script)
		}
		if strings.Contains(norm, "_") {
			t.Fatalf("正規化字串含底線：%q", norm)
		}
	})
}

// TestPropEqualEquivalenceRelation 驗證 Equal 滿足自反、對稱、大小寫／底線無關，且蘊含 SameBase。
func TestPropEqualEquivalenceRelation(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := genTagString(t)
		b := genTagString(t)
		if !Equal(a, a) {
			t.Fatalf("Equal(%q, %q) 應為 true", a, a)
		}
		if !Equal(a, strings.ReplaceAll(strings.ToUpper(a), "-", "_")) {
			t.Fatalf("Equal 對大小寫與 _/- 不應敏感：%q", a)
		}
		if Equal(a, b) != Equal(b, a) {
			t.Fatalf("Equal(%q, %q) 不對稱", a, b)
		}
		if Equal(a, b) && !SameBase(a, b) {
			t.Fatalf("Equal(%q, %q) 為 true 但 SameBase 為 false", a, b)
		}
	})
}

// TestPropChineseScriptContract 驗證 ChineseScript 的不變量：非中文必空、明確非漢字 script 必空、僅回傳 "", "Hans", "Hant"。
func TestPropChineseScriptContract(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := genTagString(t)
		tag := Parse(raw)
		sc := ChineseScript(raw)
		if sc != "" && sc != "Hans" && sc != "Hant" {
			t.Fatalf("ChineseScript(%q) 回傳非法值 %q", raw, sc)
		}
		if !IsChinese(raw) && sc != "" {
			t.Fatalf("非中文 %q 不得推定字形 %q", raw, sc)
		}
		if tag.Lang == "zh" && tag.Script != "" && tag.Script != "Hans" && tag.Script != "Hant" && sc != "" {
			t.Fatalf("明確指定非漢字 script %q 時不可依地區推定：%q -> %q", tag.Script, raw, sc)
		}
		// 空白與正規化前後結果一致
		if ChineseScript("  "+raw+"  ") != sc || ChineseScript(tag.String()) != sc {
			t.Fatalf("ChineseScript 對空白或正規化不一致：%q", raw)
		}
	})
}
