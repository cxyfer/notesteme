package subtitle

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genRawCues(t *rapid.T) []Cue {
	n := rapid.IntRange(0, 20).Draw(t, "n")
	cues := make([]Cue, n)
	for i := range n {
		start := rapid.Int64Range(0, 30_000).Draw(t, "start")
		dur := rapid.Int64Range(0, 5_000).Draw(t, "dur")
		text := rapid.OneOf(
			rapid.SampledFrom([]string{"", "   ", "<i>hello</i>", "{\\an8}world", "line1\nline2", "中文\n字幕", "[Music]", "♪"}),
			rapid.StringOfN(rapid.RuneFrom([]rune("abcXYZ中文測試 123.,!?")), 0, 24, -1),
		).Draw(t, "text")
		cues[i] = Cue{
			Index:   i + 1,
			StartMS: start,
			EndMS:   start + dur,
			Text:    text,
			Timing:  TimingSource,
		}
	}
	return cues
}

// TestPropNormalizeIdempotent 驗證字幕正規化的冪等性、純函式不修改輸入、非空與時間單調不變量。
func TestPropNormalizeIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := genRawCues(t)
		snapshot := cloneCues(raw)

		once := Normalize(raw)
		// 不修改輸入（純函式）。
		if !reflect.DeepEqual(raw, snapshot) {
			// 注意 cloneCues 會把空 Timing 填成 TimingSource，而 genRawCues 一律設 TimingSource。
			t.Fatalf("Normalize 修改了輸入 slice")
		}

		// 驗證輸出不變量：連續編號、非空文字、有效區間、時間不重疊。
		for i, c := range once {
			if c.Index != i+1 {
				t.Fatalf("cue[%d].Index = %d，預期 %d", i, c.Index, i+1)
			}
			if strings.TrimSpace(c.Text) == "" {
				t.Fatalf("Normalize 不可殘留空白 cue：%#v", c)
			}
			if c.StartMS < 0 || c.EndMS < c.StartMS {
				t.Fatalf("Normalize 產生無效時間區間：[%d, %d]", c.StartMS, c.EndMS)
			}
			if i > 0 && c.StartMS < once[i-1].EndMS {
				t.Fatalf("Normalize 仍有時間重疊：prev.End=%d > cur.Start=%d", once[i-1].EndMS, c.StartMS)
			}
		}

		// 冪等性：再正規化一次結果必須完全相同。
		twice := Normalize(once)
		if !reflect.DeepEqual(once, twice) {
			t.Fatalf("Normalize 不具冪等性：\nonce:  %#v\ntwice: %#v", once, twice)
		}
	})
}

// TestPropSRTVTTRoundTrip 驗證乾淨字幕經 SRT／VTT 渲染後重新解析可精確還原時間碼與句數。
func TestPropSRTVTTRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 15).Draw(t, "n")
		cues := make([]Cue, n)
		cur := int64(0)
		for i := range n {
			gap := rapid.Int64Range(50, 1000).Draw(t, "gap")
			dur := rapid.Int64Range(300, 4000).Draw(t, "dur")
			cur += gap
			word := rapid.StringOfN(rapid.RuneFrom([]rune("abcdefgABCDEFG0123456789中文測試")), 1, 20, -1).Draw(t, "text")
			cues[i] = Cue{
				Index:   i + 1,
				StartMS: cur,
				EndMS:   cur + dur,
				Text:    word,
				Timing:  TimingSource,
			}
			cur += dur
		}

		// SRT round-trip
		var srtBuf bytes.Buffer
		if err := RenderSRT(&srtBuf, cues); err != nil {
			t.Fatalf("RenderSRT：%v", err)
		}
		gotSRT, err := ParseSRT(srtBuf.Bytes())
		if err != nil {
			t.Fatalf("ParseSRT：%v\n%s", err, srtBuf.String())
		}
		if len(gotSRT) != len(cues) {
			t.Fatalf("SRT 句數不符：%d != %d", len(gotSRT), len(cues))
		}
		for i := range cues {
			if gotSRT[i].StartMS != cues[i].StartMS || gotSRT[i].EndMS != cues[i].EndMS || gotSRT[i].Text != cues[i].Text {
				t.Fatalf("SRT 第 %d 句還原不符：got=%+v want=%+v", i, gotSRT[i], cues[i])
			}
		}

		// VTT round-trip
		var vttBuf bytes.Buffer
		if err := RenderVTT(&vttBuf, cues); err != nil {
			t.Fatalf("RenderVTT：%v", err)
		}
		gotVTT, err := ParseVTT(vttBuf.Bytes())
		if err != nil {
			t.Fatalf("ParseVTT：%v\n%s", err, vttBuf.String())
		}
		if len(gotVTT) != len(cues) {
			t.Fatalf("VTT 句數不符：%d != %d", len(gotVTT), len(cues))
		}
		for i := range cues {
			if gotVTT[i].StartMS != cues[i].StartMS || gotVTT[i].EndMS != cues[i].EndMS || gotVTT[i].Text != cues[i].Text {
				t.Fatalf("VTT 第 %d 句還原不符：got=%+v want=%+v", i, gotVTT[i], cues[i])
			}
		}
	})
}

// TestPropJoinCueLinesIdempotent 驗證 JoinCueLines 的冪等性與單行不變量。
func TestPropJoinCueLinesIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		once := JoinCueLines(s)
		if strings.ContainsAny(once, "\r\n") {
			t.Fatalf("JoinCueLines 不可含換行：%q", once)
		}
		if twice := JoinCueLines(once); twice != once {
			t.Fatalf("JoinCueLines 不具冪等性：%q vs %q", once, twice)
		}
	})
}
