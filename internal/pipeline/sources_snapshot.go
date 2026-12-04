package pipeline

// SourceClients 是組裝不可變字幕／ASR 來源快照所需的所有 client 與固定平台依賴。
type SourceClients struct {
	// Base 攜帶固定的平台音訊與媒體依賴（YouTube、Bilibili、Files、Media、HTTP、DataDir、Store、Version、Clock、Log 等），
	// 讓快照內建立的 ASR fetcher 能經 audioSourceFor 下載與前處理各平台音訊。
	Base         Deps
	Supadata     Supadata
	Groq         Groq
	Whisper1     Groq
	Mistral      map[string]Mistral
	OpenAICompat map[string]Groq
	CommandASR   map[string]CommandASR
}

// SourcesSnapshot 是不可變的字幕與 ASR 來源執行期快照，由外部協調器透過單一 atomic.Pointer 與 LLM／Catalog 一同發布。
type SourcesSnapshot struct {
	fetchers     map[string]fallbackFetcher
	asr          map[string]asrSpec
	mistral      map[string]Mistral
	openAICompat map[string]Groq
	commandASR   map[string]CommandASR
}

// NewSourcesSnapshot 依 c 建立不可變的 SourcesSnapshot。
func NewSourcesSnapshot(c SourceClients) *SourcesSnapshot {
	d := c.Base
	d.Supadata = c.Supadata
	d.Groq = c.Groq
	d.Whisper1 = c.Whisper1
	d.Mistral = c.Mistral
	d.OpenAICompat = c.OpenAICompat
	d.CommandASR = c.CommandASR
	var mistralClients map[string]Mistral
	if len(c.Mistral) > 0 {
		mistralClients = make(map[string]Mistral, len(c.Mistral))
		for k, v := range c.Mistral {
			if v != nil {
				mistralClients[k] = v
			}
		}
	}
	var openAICompatClients map[string]Groq
	if len(c.OpenAICompat) > 0 {
		openAICompatClients = make(map[string]Groq, len(c.OpenAICompat))
		for k, v := range c.OpenAICompat {
			if v != nil {
				openAICompatClients[k] = v
			}
		}
	}
	var commandClients map[string]CommandASR
	if len(c.CommandASR) > 0 {
		commandClients = make(map[string]CommandASR, len(c.CommandASR))
		for k, v := range c.CommandASR {
			if v != nil {
				commandClients[k] = v
			}
		}
	}
	return &SourcesSnapshot{
		fetchers:     newFetchers(d),
		asr:          asrSpecs(d),
		mistral:      mistralClients,
		openAICompat: openAICompatClients,
		commandASR:   commandClients,
	}
}

func (p *Pipeline) currentSources() *SourcesSnapshot {
	if p == nil {
		return &SourcesSnapshot{}
	}
	if p.sourcesSnapshot != nil {
		if snap := p.sourcesSnapshot(); snap != nil {
			return snap
		}
	}
	return &SourcesSnapshot{
		fetchers:     p.fetchers,
		asr:          p.asr,
		mistral:      p.mistral,
		openAICompat: p.openAICompat,
		commandASR:   p.commandASR,
	}
}
