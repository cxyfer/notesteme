package langtag

import (
	"strings"
	"testing"
)

func FuzzParse(f *testing.F) {
	for _, s := range []string{"", "zh-Hant-TW", "zh_yue", "en-US-x-private", "-", "---", "ZH-hans-cn-u-ca-x", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		tag := Parse(s)
		if sc := ChineseScript(s); sc != "" && sc != "Hans" && sc != "Hant" {
			t.Fatalf("ChineseScript(%q) = %q", s, sc)
		}
		if !IsChinese(s) && ChineseScript(s) != "" {
			t.Fatalf("非中文 %q 不應回傳字形 %q", s, ChineseScript(s))
		}
		if Equal(s, s) != (tag.Lang != "") {
			t.Fatalf("Equal(%q, %q) 與 tag.Lang=%q 不一致", s, s, tag.Lang)
		}
		if Equal(s, "zh-TW") && !SameBase(s, "zh") {
			t.Fatalf("Equal(%q, zh-TW) 為 true 但 SameBase(%q, zh) 為 false", s, s)
		}
		if tag.Lang != strings.ToLower(tag.Lang) {
			t.Fatalf("Lang 未小寫：%q", tag.Lang)
		}
	})
}
