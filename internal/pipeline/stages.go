package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/transcript"
)

// implVersion 回傳步驟目前生效的 impl_version：有覆寫用覆寫值，否則用 internal/profile 宣告的預設值。
func (p *Pipeline) implVersion(stage string) int {
	p.implMu.RLock()
	defer p.implMu.RUnlock()
	if v, ok := p.impl[stage]; ok {
		return v
	}
	return profile.DefaultImplVersion(stage)
}

// SetImplVersion 覆寫步驟的 impl_version，之後新建立的快取鍵與 stage run 都用這個值（PIPE-R6）。
// 只給驗收測試的 harness 使用（經 app.Server.SetImplVersion）；不對應任何 HTTP 端點。
func (p *Pipeline) SetImplVersion(stage string, v int) error {
	if !ValidStage(stage) {
		return invalidf("不認識的步驟 %q。", stage)
	}
	if v < 1 {
		return invalidf("impl_version 必須至少是 1，收到 %d。", v)
	}
	p.implMu.Lock()
	defer p.implMu.Unlock()
	if p.impl == nil {
		p.impl = map[string]int{}
	}
	p.impl[stage] = v
	return nil
}

// resourceClass 是步驟使用的資源類別（ADR-0004）。
// transcriptASR 只對 transcript 有意義：true 代表這個任務很可能要走 ASR 來源（見 transcriptNeedsASR）。
// LLM 步驟走 api 或 agent 時是 llm；opencc 與 publish 是本機的確定性處理（publish 有 git vault 時，
// applyChain 依 StageResolution.Vaults 改成 download，ADR-0020 第 3 點；這裡不知道 vault 的設定）。
// M3 的步驟依 ADR-0020 第 3 點：sponsorblock 是 download；chapters、note 走 api 或 agent 時是 llm；
// frames 的任務由 FRM 的切片依 tasks.kind 分類，這裡先給候選擷取的 frames 類別。
// M4 的 summary 走 api 或 agent 時是 llm（ADR-0021 第 6 點）。
func resourceClass(stage, executor string, transcriptASR bool) queue.ResourceClass {
	switch {
	case stage == StageChapters || stage == StageNote || stage == StageSummary || stage == StageProofread:
		if executor == ExecutorAPI || executor == ExecutorAgent {
			return queue.ResourceLLM
		}
		return queue.ResourceLocal
	case stage == StageFrames:
		return queue.ResourceFrames
	case IsLLMStage(stage):
		if executor == ExecutorAPI || executor == ExecutorAgent {
			return queue.ResourceLLM
		}
		return queue.ResourceLocal
	case stage == StageNormalize || stage == StagePublish:
		return queue.ResourceLocal
	case stage == StageTranscript && transcriptASR:
		return queue.ResourceASR
	}
	return queue.ResourceDownload
}

// isASR 回報字幕來源是不是內建 ASR（語音轉錄）；動態設定的 ASR provider 由 Pipeline.isASRSource 判斷。
func isASR(sourceID string) bool {
	return sourceID == groq.ID || sourceID == groq.OpenAIWhisperID
}

func isASRSourceIn(src *SourcesSnapshot, sourceID string) bool {
	if isASR(sourceID) {
		return true
	}
	if src == nil {
		return false
	}
	return src.fetchers[sourceID].isASR
}

func (p *Pipeline) isASRSource(sourceID string) bool {
	if p == nil {
		return isASR(sourceID)
	}
	return isASRSourceIn(p.currentSources(), sourceID)
}

func isPaidSourceIn(src *SourcesSnapshot, sourceID string) bool {
	if src == nil {
		return paidSource(sourceID)
	}
	if src.commandASR[sourceID] != nil {
		return false
	}
	if paidSource(sourceID) {
		return true
	}
	return src.fetchers[sourceID].paid
}

func (p *Pipeline) isPaidSource(sourceID string) bool {
	if p == nil {
		return paidSource(sourceID)
	}
	return isPaidSourceIn(p.currentSources(), sourceID)
}

func (p *Pipeline) sourceSupports(id, platform string) bool {
	if p != nil {
		if f, ok := p.currentSources().fetchers[id]; ok {
			return f.supports == nil || f.supports(platform)
		}
	}
	return id != supadata.ID || supadataSupports(platform)
}

// transcriptNeedsASR 回報 transcript 任務是否歸為 asr 資源類別：
// language.fallback 的第一個來源是 ASR，而且平台字幕不符合 caption_priority（用不到平台字幕）。
// 選軌依平台：本機影音有自己的規則（見 selectTracks）。
// 這是建立任務時的推定（PIPE 規格待決問題）：實際走哪個來源要等 transcript 執行時才知道。
// tracks 與 originalLang 是剛取得的平台字幕軌與原文語言；從 transcript 重跑時不知道字幕軌，呼叫端不使用這個判斷。
func transcriptNeedsASR(platform string, lang Language, tracks []transcript.Track, originalLang string) bool {
	var p *Pipeline
	return needsASRWith(platform, lang, tracks, originalLang, isASR, p.sourceSupports)
}

func (p *Pipeline) transcriptNeedsASR(platform string, lang Language, tracks []transcript.Track, originalLang string) bool {
	return needsASRWith(platform, lang, tracks, originalLang, p.isASRSource, p.sourceSupports)
}

func needsASRWith(platform string, lang Language, tracks []transcript.Track, originalLang string, asrFn func(string) bool, supportsFn func(id, platform string) bool) bool {
	if platform == source.PlatformSubtitle {
		return false
	}
	// 不支援這個平台的來源（例如本機影音的內建 Supadata）不會被執行，不算「第一個來源」。
	first := slices.IndexFunc(lang.Fallback, func(id string) bool { return supportsFn(id, platform) })
	if first < 0 || !asrFn(lang.Fallback[first]) {
		return false
	}
	chosen, _ := selectTracks(platform, tracks, originalLang, lang)
	return chosen == nil
}

// cacheKey 計算步驟的快取鍵（plan 第 5.1 節）：
// (item, stage, impl_version, 上游 artifact hash, provider, model, prompt sha256, params sha256)。
// yt-dlp 等外部工具的版本只寫進來源紀錄，不放進快取鍵，否則每次更新工具都會讓快取失效。
type cacheKey struct {
	Item     string `json:"item"`
	Stage    string `json:"stage"`
	Impl     int    `json:"impl_version"`
	Upstream string `json:"upstream"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Prompt   string `json:"prompt"`
	Params   string `json:"params"`
}

func (k cacheKey) String() string {
	b, _ := json.Marshal(k)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
