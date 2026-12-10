package zhconv

import (
	"testing"
	"unicode/utf8"
)

func FuzzConvert(f *testing.F) {
	for _, s := range []string{"", "軟體 software 软件", "\xff\xfe", "頭髮發財"} {
		f.Add(s)
	}
	tables := []struct{ src, dst string }{{"zh-Hans", "zh-TW"}, {"zh-Hant", "zh-CN"}, {"zh-Hans", "zh-Hant"}}
	f.Fuzz(func(t *testing.T, s string) {
		if sc := DetectScript(s); sc != "" && sc != "Hans" && sc != "Hant" {
			t.Fatalf("DetectScript(%q) = %q", s, sc)
		}
		for _, p := range tables {
			if tb, ok := TableFor(p.src, p.dst, StrategyConvert); ok {
				out, err := Convert(tb, s)
				if err != nil {
					t.Fatalf("Convert(%s) 失敗：%v", tb, err)
				}
				if utf8.ValidString(s) && !utf8.ValidString(out) {
					t.Fatalf("有效 UTF-8 輸入經 %s 轉出無效 UTF-8", tb)
				}
			}
		}
	})
}

func FuzzParseDict(f *testing.F) {
	f.Add([]byte("a\tb c\n\nd\te\r\n"))
	f.Add([]byte("noTab\n\tvalue\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		d, err := parseDict("fuzz", b)
		if err != nil {
			return
		}
		if d.maxRune < 0 {
			t.Fatalf("maxRune 為負：%d", d.maxRune)
		}
		if _, hasEmpty := d.m[""]; hasEmpty {
			t.Fatal("字典不得含空鍵")
		}
	})
}
