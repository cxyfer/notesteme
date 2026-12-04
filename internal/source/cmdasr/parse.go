package cmdasr

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

// ParseOutput 依 format 解析 command ASR 輸出的內容。
// overrideTiming 非空時作為結果的時間粒度；否則依各格式與內容決定。
func ParseOutput(format, overrideTiming string, data []byte) (*Result, error) {
	switch format {
	case "whisperx-json":
		return parseWhisperXJSON(overrideTiming, data)
	case "srt":
		cues, err := subtitle.ParseSRT(data)
		if err != nil {
			return nil, err
		}
		cues = cleanCues(cues)
		return &Result{Cues: cues, Timing: cmp.Or(overrideTiming, "cue")}, nil
	case "vtt":
		cues, err := subtitle.ParseVTT(data)
		if err != nil {
			return nil, err
		}
		cues = cleanCues(cues)
		timing := overrideTiming
		if timing == "" {
			if hasWords(cues) {
				timing = "word"
			} else {
				timing = "cue"
			}
		}
		return &Result{Cues: cues, Timing: timing}, nil
	case "notesteme-cues+json":
		return parseNotestemeCuesJSON(overrideTiming, data)
	default:
		return nil, fmt.Errorf("不支援的輸出格式 %q", format)
	}
}

type whisperXResponse struct {
	Language string  `json:"language"`
	Duration float64 `json:"duration"`
	Segments []struct {
		Start            float64 `json:"start"`
		End              float64 `json:"end"`
		Text             string  `json:"text"`
		NoSpeechProb     float64 `json:"no_speech_prob"`
		CompressionRatio float64 `json:"compression_ratio"`
		Words            []struct {
			Word  string   `json:"word"`
			Text  string   `json:"text"`
			Start *float64 `json:"start"`
			End   *float64 `json:"end"`
		} `json:"words"`
	} `json:"segments"`
}

// parseWhisperXJSON 解析 WhisperX JSON 輸出，套用 SRC-R13 幻覺過濾並填充字詞時間。
func parseWhisperXJSON(overrideTiming string, data []byte) (*Result, error) {
	var out whisperXResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("whisperx-json 解析失敗：%w", err)
	}
	res := &Result{Lang: groq.BCP47(out.Language)}
	if out.Duration > 0 && !math.IsNaN(out.Duration) && !math.IsInf(out.Duration, 0) {
		res.DurationS = out.Duration
	}
	for _, seg := range out.Segments {
		text := strings.TrimSpace(seg.Text)
		if text == "" || groq.Hallucinated(seg.NoSpeechProb, seg.CompressionRatio) {
			continue
		}
		start := ms(seg.Start)
		end := max(ms(seg.End), start)
		var words []subtitle.Word
		for _, w := range seg.Words {
			wt := strings.TrimSpace(w.Word)
			if wt == "" {
				wt = strings.TrimSpace(w.Text)
			}
			if wt == "" || w.Start == nil || w.End == nil {
				continue
			}
			ws := ms(*w.Start)
			we := max(ms(*w.End), ws)
			words = append(words, subtitle.Word{Text: wt, StartMS: ws, EndMS: we})
		}
		res.Cues = append(res.Cues, subtitle.Cue{
			Index: len(res.Cues) + 1, StartMS: start, EndMS: end,
			Text: text, Words: words, Timing: subtitle.TimingSource,
		})
	}
	if overrideTiming != "" {
		res.Timing = overrideTiming
	} else if hasWords(res.Cues) {
		res.Timing = "word"
	} else {
		res.Timing = "segment"
	}
	return res, nil
}

// parseNotestemeCuesJSON 解析 notesteme-cues+json，並嚴格驗證非負且單調遞增的時間。
func parseNotestemeCuesJSON(overrideTiming string, data []byte) (*Result, error) {
	var t subtitle.Transcript
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("notesteme-cues+json 解析失敗：%w", err)
	}
	if t.Variant != "" && !t.Variant.Valid() {
		return nil, fmt.Errorf("不認識的變體 %q", t.Variant)
	}
	var prevStart int64
	for i, c := range t.Cues {
		if c.Timing != "" && !c.Timing.Valid() {
			return nil, fmt.Errorf("第 %d 句的 timing 不合法 %q", i+1, c.Timing)
		}
		if c.StartMS < 0 || c.EndMS < c.StartMS {
			return nil, fmt.Errorf("第 %d 句的時間範圍不合法", i+1)
		}
		if c.StartMS < prevStart {
			return nil, fmt.Errorf("第 %d 句的開始時間早於前一句", i+1)
		}
		prevStart = c.StartMS
		var prevWord int64
		for j, w := range c.Words {
			if w.StartMS < 0 || w.EndMS < w.StartMS {
				return nil, fmt.Errorf("第 %d 句第 %d 個詞的時間範圍不合法", i+1, j+1)
			}
			if w.StartMS < prevWord {
				return nil, fmt.Errorf("第 %d 句第 %d 個詞的時間未單調遞增", i+1, j+1)
			}
			prevWord = w.StartMS
		}
	}
	cues := cleanCues(t.Cues)
	timing := overrideTiming
	if timing == "" {
		if hasWords(cues) {
			timing = "word"
		} else {
			timing = "cue"
		}
	}
	return &Result{
		Lang:   groq.BCP47(t.Lang),
		Cues:   cues,
		Timing: timing,
	}, nil
}

func cleanCues(in []subtitle.Cue) []subtitle.Cue {
	out := make([]subtitle.Cue, 0, len(in))
	for _, c := range in {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		c.Index = len(out) + 1
		c.Text = text
		if c.Timing == "" {
			c.Timing = subtitle.TimingSource
		}
		out = append(out, c)
	}
	return out
}

func hasWords(cues []subtitle.Cue) bool {
	return slices.ContainsFunc(cues, func(c subtitle.Cue) bool { return len(c.Words) > 0 })
}

func ms(sec float64) int64 {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		return 0
	}
	return int64(math.Round(sec * 1000))
}
