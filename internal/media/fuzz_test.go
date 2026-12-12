package media

import (
	"math"
	"testing"
)

// ffmpeg silencedetect 的 stderr 解析不得 panic，且有限非負輸入下的回傳區間必非負且起訖有序。
func FuzzParseSilences(f *testing.F) {
	f.Add("[silencedetect @ 0x1] silence_start: 1.5\n[silencedetect @ 0x1] silence_end: 2.5 | silence_duration: 1\n", 0.0, 10.0)
	f.Add("silence_start: -3\nsilence_end: nan\n", 5.0, 0.0)
	f.Add("silence_end: 1e999\n", 0.0, 1.0)
	f.Fuzz(func(t *testing.T, s string, from, ln float64) {
		got := parseSilences(s, from, ln)
		if math.IsNaN(from) || math.IsInf(from, 0) || from < 0 || math.IsNaN(ln) || math.IsInf(ln, 0) || ln < 0 {
			return
		}
		for _, seg := range got {
			if math.IsNaN(seg.StartS) || math.IsNaN(seg.EndS) || seg.StartS < from || seg.EndS < seg.StartS {
				t.Fatalf("非法靜音區間 %+v（from=%v ln=%v）", seg, from, ln)
			}
		}
	})
}
