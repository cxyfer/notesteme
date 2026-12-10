package zhconv

import (
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"
)

var sampleZHRunes = []rune("軟體軟件軟體開發資料庫數據庫網路網絡伺服器服務器影片視頻檔案文件頭髮發財記憶體內存裡裏紅綫紅線簡體繁體台灣香港中國大陸")

func genMixedText(t *rapid.T) string {
	n := rapid.IntRange(0, 60).Draw(t, "len")
	var b strings.Builder
	for range n {
		switch rapid.IntRange(0, 2).Draw(t, "kind") {
		case 0:
			b.WriteRune(sampleZHRunes[rapid.IntRange(0, len(sampleZHRunes)-1).Draw(t, "zh")])
		case 1:
			b.WriteByte(byte(rapid.IntRange(32, 126).Draw(t, "ascii")))
		case 2:
			b.WriteString(rapid.SampledFrom([]string{"\n", "，", "。", "：", "「", "」", "0123", "API"}).Draw(t, "punct"))
		}
	}
	return b.String()
}

// TestPropConvertIdempotentAndValidUTF8 驗證所有轉換表皆具冪等性（Convert(t, Convert(t, s)) == Convert(t, s)）且輸出皆為合法 UTF-8。
func TestPropConvertIdempotentAndValidUTF8(t *testing.T) {
	tables := Tables()
	rapid.Check(t, func(t *rapid.T) {
		tb := rapid.SampledFrom(tables).Draw(t, "table")
		s := genMixedText(t)
		once, err := Convert(tb, s)
		if err != nil {
			t.Fatalf("Convert(%s) 失敗：%v", tb, err)
		}
		if !utf8.ValidString(once) {
			t.Fatalf("Convert(%s) 產出無效 UTF-8", tb)
		}
		twice, err := Convert(tb, once)
		if err != nil {
			t.Fatalf("第二次 Convert(%s) 失敗：%v", tb, err)
		}
		if twice != once {
			t.Fatalf("Convert(%s) 不具冪等性：\n  in:   %q\n  once: %q\n  twice:%q", tb, s, once, twice)
		}
	})
}

// TestPropConvertPreservesASCII 驗證純 ASCII（英文、數字、URL、標點）經過任何轉換表均原樣保留。
func TestPropConvertPreservesASCII(t *testing.T) {
	tables := Tables()
	rapid.Check(t, func(t *rapid.T) {
		tb := rapid.SampledFrom(tables).Draw(t, "table")
		n := rapid.IntRange(0, 80).Draw(t, "len")
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = byte(rapid.IntRange(0x20, 0x7e).Draw(t, "ch"))
		}
		in := string(buf)
		out, err := Convert(tb, in)
		if err != nil {
			t.Fatalf("Convert(%s) 失敗：%v", tb, err)
		}
		if out != in {
			t.Fatalf("ASCII 經 %s 轉換被改動：%q -> %q", tb, in, out)
		}
	})
}

// TestPropTableSelectionAlwaysValid 驗證 TableFor 與 GlossaryTable 回傳的轉換表一律屬於內嵌合法表且 Convert 不回錯。
func TestPropTableSelectionAlwaysValid(t *testing.T) {
	tags := []string{"", "zh", "zh-Hans", "zh-Hant", "zh-CN", "zh-SG", "zh-MY", "zh-TW", "zh-HK", "zh-MO", "zh-Hans-CN", "zh-Hant-TW", "zh-Hant-HK", "zh-Latn", "en-US", "ja"}
	strats := []Strategy{StrategyConvert, StrategyLocalize}
	rapid.Check(t, func(t *rapid.T) {
		src := rapid.SampledFrom(tags).Draw(t, "src")
		dst := rapid.SampledFrom(tags).Draw(t, "dst")
		st := rapid.SampledFrom(strats).Draw(t, "strategy")
		if tb, ok := TableFor(src, dst, st); ok {
			if !Valid(tb) {
				t.Fatalf("TableFor(%q, %q, %q) 回傳無效表 %q", src, dst, st, tb)
			}
			if _, err := Convert(tb, "軟體測試"); err != nil {
				t.Fatalf("Convert(%s) 失敗：%v", tb, err)
			}
		}
		if tb, ok := GlossaryTable(src); ok && !Valid(tb) {
			t.Fatalf("GlossaryTable(%q) 回傳無效表 %q", src, tb)
		}
	})
}

// TestPropDetectScriptContract 驗證 DetectScript 值域與 DetectScriptOf 與分行串接結果一致。
func TestPropDetectScriptContract(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		parts := rapid.SliceOfN(rapid.Custom(genMixedText), 0, 5).Draw(t, "parts")
		got := DetectScriptOf(parts)
		want := DetectScript(strings.Join(parts, "\n"))
		if got != want {
			t.Fatalf("DetectScriptOf = %q != DetectScript(join) = %q", got, want)
		}
		if got != "" && got != "Hans" && got != "Hant" {
			t.Fatalf("DetectScript 回傳非法值 %q", got)
		}
	})
}
