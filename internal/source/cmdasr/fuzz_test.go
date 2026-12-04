package cmdasr

import "testing"

func FuzzParseWhisperXJSON(f *testing.F) {
	f.Add([]byte(`{"language":"en","duration":12.5,"segments":[{"start":0,"end":1.5,"text":"hi","no_speech_prob":0.1,"compression_ratio":1.2,"words":[{"word":"hi","start":0,"end":1.5}]}]}`))
	f.Add([]byte(`{"segments":[]}`))
	f.Add([]byte(`{`))
	f.Add([]byte(`{"segments":[{"start":-5,"end":-1,"text":"x","words":[{"word":"x"}]}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := ParseOutput("whisperx-json", "", data)
		if err != nil {
			return
		}
		for _, c := range res.Cues {
			if c.StartMS < 0 || c.EndMS < c.StartMS {
				t.Fatalf("invalid cue timing: %+v", c)
			}
			for _, w := range c.Words {
				if w.StartMS < 0 || w.EndMS < w.StartMS {
					t.Fatalf("invalid word timing: %+v", w)
				}
			}
		}
	})
}

func FuzzParseNotestemeCuesJSON(f *testing.F) {
	f.Add([]byte(`{"lang":"en","variant":"source","cues":[{"index":1,"start_ms":0,"end_ms":1000,"text":"hi","timing":"source","words":[{"text":"hi","start_ms":0,"end_ms":1000}]}]}`))
	f.Add([]byte(`{"cues":[{"start_ms":-1,"end_ms":10,"text":"bad"}]}`))
	f.Add([]byte(`{"cues":[{"start_ms":100,"end_ms":200,"text":"a"},{"start_ms":50,"end_ms":250,"text":"b"}]}`))
	f.Add([]byte(`{`))
	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := ParseOutput("notesteme-cues+json", "", data)
		if err != nil {
			return
		}
		var prev int64
		for _, c := range res.Cues {
			if c.StartMS < 0 || c.EndMS < c.StartMS || c.StartMS < prev {
				t.Fatalf("invalid cue timing: %+v (prev=%d)", c, prev)
			}
			prev = c.StartMS
			var prevW int64
			for _, w := range c.Words {
				if w.StartMS < 0 || w.EndMS < w.StartMS || w.StartMS < prevW {
					t.Fatalf("invalid word timing: %+v (prevW=%d)", w, prevW)
				}
				prevW = w.StartMS
			}
		}
	})
}
