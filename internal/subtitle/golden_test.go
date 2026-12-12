package subtitle

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateGolden = flag.Bool("update", false, "更新 testdata/*.golden 快照檔案")

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取 golden 檔 %s 失敗（可用 go test -update 產生）：%v", path, err)
	}
	want := string(wantBytes)
	if got != want {
		t.Fatalf("輸出與 %s 不符：\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

func TestGoldenRenderOutputs(t *testing.T) {
	pairs := []Pair{
		{StartMS: 1200, EndMS: 4500, Main: "歡迎收看這支影片。\n今天聊聊可靠性框架。", Orig: "Welcome to this video.\nToday we discuss reliability."},
		{StartMS: 5000, EndMS: 9250, Main: "包含特殊字元 {tag} 與反斜線 \\N 測試。", Orig: "Special chars {tag} and \\N test."},
		{StartMS: 10000, EndMS: 13000, Main: "純單語結尾。", Orig: ""},
	}

	t.Run("bilingual_srt", func(t *testing.T) {
		var buf bytes.Buffer
		if err := RenderBilingualSRT(&buf, pairs); err != nil {
			t.Fatal(err)
		}
		assertGolden(t, "bilingual.srt.golden", buf.String())
	})

	t.Run("bilingual_ass", func(t *testing.T) {
		st := ASSStyle{
			Primary: ASSLine{
				Font: "Noto Sans", Size: 40, Color: "#D8D8D8", OutlineColor: "#000000", BackColor: "#00000080",
				Outline: 2, Shadow: 1,
			},
			Translation: ASSLine{
				Font: "Noto Sans TC", Size: 56, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080",
				Outline: 2.5, Shadow: 1.5, Bold: true,
			},
			Layout: ASSLayout{
				Show: ShowBoth, Order: OrderTranslationFirst, TranslationAt: AtStacked,
				Alignment: 2, MarginV: 48, BorderStyle: 1,
			},
		}
		var buf bytes.Buffer
		if err := RenderASS(&buf, pairs, st, "Reliability Demo"); err != nil {
			t.Fatal(err)
		}
		assertGolden(t, "bilingual.ass.golden", buf.String())
	})

	t.Run("monolingual_vtt", func(t *testing.T) {
		cues := []Cue{
			{Index: 1, StartMS: 1200, EndMS: 4500, Text: "歡迎收看這支影片。\n今天聊聊可靠性框架。"},
			{Index: 2, StartMS: 5000, EndMS: 9250, Text: "第二句測試。"},
		}
		var buf bytes.Buffer
		if err := RenderVTT(&buf, cues); err != nil {
			t.Fatal(err)
		}
		assertGolden(t, "monolingual.vtt.golden", buf.String())
	})
}
