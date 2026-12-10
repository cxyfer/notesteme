package subtitle

import (
	"bytes"
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

func genMonotonicCues(t *rapid.T, label string) []Cue {
	n := rapid.IntRange(0, 15).Draw(t, label+"_n")
	cues := make([]Cue, n)
	cur := int64(0)
	for i := range n {
		gap := rapid.Int64Range(0, 800).Draw(t, label+"_gap")
		dur := rapid.Int64Range(100, 3000).Draw(t, label+"_dur")
		cur += gap
		txt := rapid.StringOfN(rapid.RuneFrom([]rune("abcXYZ中文123 &<>!\n")), 1, 20, -1).Draw(t, label+"_txt")
		cues[i] = Cue{
			Index:   i + 1,
			StartMS: cur,
			EndMS:   cur + dur,
			Text:    txt,
			Timing:  TimingSource,
		}
		cur += dur
	}
	return cues
}

// TestDiffStreamVsBufferedRender 以差分測試驗證串流寫入與整批渲染、串流解碼與整批解碼完全等價。
func TestDiffStreamVsBufferedRender(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tr := Transcript{
			Lang:     rapid.SampledFrom([]string{"en", "zh-Hant-TW", "ja"}).Draw(t, "lang"),
			Variant:  rapid.SampledFrom([]Variant{VariantSource, VariantNormalized, VariantTranslated}).Draw(t, "variant"),
			Speakers: []Speaker{},
			Cues:     genMonotonicCues(t, "cues"),
		}
		for _, format := range []string{FormatSRT, FormatVTT, FormatTXT, FormatCuesJSON} {
			var batch bytes.Buffer
			if err := Render(&batch, format, tr); err != nil {
				t.Fatalf("Render(%s)：%v", format, err)
			}
			var stream bytes.Buffer
			cw, err := NewCueWriter(&stream, format, tr)
			if err != nil {
				t.Fatalf("NewCueWriter(%s)：%v", format, err)
			}
			for _, c := range tr.Cues {
				if err := cw.Write(c); err != nil {
					t.Fatalf("CueWriter.Write(%s)：%v", format, err)
				}
			}
			if err := cw.Close(); err != nil {
				t.Fatalf("CueWriter.Close(%s)：%v", format, err)
			}
			if !bytes.Equal(batch.Bytes(), stream.Bytes()) {
				t.Fatalf("格式 %s 串流輸出與整批渲染不一致：\nbatch:\n%s\nstream:\n%s", format, batch.String(), stream.String())
			}

			// 對 cues-json 進一步驗證 DecodeCuesJSON 與 NewCuesReader 逐句串流解碼完全一致。
			if format == FormatCuesJSON {
				full, err := DecodeCuesJSON(bytes.NewReader(batch.Bytes()))
				if err != nil {
					t.Fatalf("DecodeCuesJSON：%v", err)
				}
				cr, err := NewCuesReader(bytes.NewReader(batch.Bytes()))
				if err != nil {
					t.Fatalf("NewCuesReader：%v", err)
				}
				var streamedCues []Cue
				for {
					c, ok, err := cr.Next()
					if err != nil {
						t.Fatalf("CuesReader.Next：%v", err)
					}
					if !ok {
						break
					}
					streamedCues = append(streamedCues, c)
				}
				if cr.Header.Lang != full.Lang || cr.Header.Variant != full.Variant {
					t.Fatalf("CuesReader header=%+v != full=%+v", cr.Header, full)
				}
				if len(streamedCues) != len(full.Cues) {
					t.Fatalf("CuesReader 句數 %d != DecodeCuesJSON %d", len(streamedCues), len(full.Cues))
				}
				if len(streamedCues) > 0 && !reflect.DeepEqual(streamedCues, full.Cues) {
					t.Fatalf("CuesReader 句內容與 DecodeCuesJSON 不一致")
				}
			}
		}
	})
}

// TestDiffPairCuesVsStream 驗證雙語字幕的 PairCues（整批）與 PairStream（雙指針串流）及 ASS／BilingualSRT 輸出完全等價。
func TestDiffPairCuesVsStream(t *testing.T) {
	style := ASSStyle{
		Primary:     ASSLine{Font: "Noto Sans", Size: 48, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080", Outline: 2, Shadow: 1},
		Translation: ASSLine{Font: "Noto Sans", Size: 54, Color: "#FFE066", OutlineColor: "#000000", BackColor: "#00000080", Outline: 2, Shadow: 1},
		Layout:      ASSLayout{Show: ShowBoth, Order: OrderTranslationFirst, TranslationAt: AtStacked, Alignment: 2, MarginV: 40, BorderStyle: 1},
	}
	rapid.Check(t, func(t *rapid.T) {
		main := genMonotonicCues(t, "main")
		orig := genMonotonicCues(t, "orig")

		batchPairs := PairCues(main, orig)
		var streamPairs []Pair
		if err := PairStream(SliceIter(main), SliceIter(orig), func(p Pair) error {
			streamPairs = append(streamPairs, p)
			return nil
		}); err != nil {
			t.Fatalf("PairStream：%v", err)
		}
		if len(batchPairs) != len(streamPairs) {
			t.Fatalf("PairCues(%d) != PairStream(%d)", len(batchPairs), len(streamPairs))
		}
		if len(batchPairs) > 0 && !reflect.DeepEqual(batchPairs, streamPairs) {
			t.Fatalf("PairCues 與 PairStream 配對結果不一致：\nbatch:  %#v\nstream: %#v", batchPairs, streamPairs)
		}

		// ASS 整批 vs 串流
		var assBatch, assStream bytes.Buffer
		if err := RenderASS(&assBatch, batchPairs, style, "Test"); err != nil {
			t.Fatalf("RenderASS：%v", err)
		}
		aw := NewASSWriter(&assStream, style, "Test")
		for _, p := range streamPairs {
			if err := aw.Write(p); err != nil {
				t.Fatalf("ASSWriter.Write：%v", err)
			}
		}
		if err := aw.Close(); err != nil {
			t.Fatalf("ASSWriter.Close：%v", err)
		}
		if !bytes.Equal(assBatch.Bytes(), assStream.Bytes()) {
			t.Fatalf("ASS 串流與整批渲染不一致")
		}

		// BilingualSRT 整批 vs 串流
		var biBatch, biStream bytes.Buffer
		if err := RenderBilingualSRT(&biBatch, batchPairs); err != nil {
			t.Fatalf("RenderBilingualSRT：%v", err)
		}
		bw := NewBilingualSRTWriter(&biStream)
		for _, p := range streamPairs {
			if err := bw.Write(p); err != nil {
				t.Fatalf("BilingualSRTWriter.Write：%v", err)
			}
		}
		if err := bw.Close(); err != nil {
			t.Fatalf("BilingualSRTWriter.Close：%v", err)
		}
		if !bytes.Equal(biBatch.Bytes(), biStream.Bytes()) {
			t.Fatalf("BilingualSRT 串流與整批渲染不一致")
		}
	})
}
