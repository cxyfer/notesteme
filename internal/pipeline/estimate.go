package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/estimate"
	"github.com/cxyfer/notesteme/internal/podcast"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/bilibili"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/transcript"
)

// EstimateItem 與 Estimate 沿用 internal/estimate 的資料型別，維持既有公開 API 相容。
type (
	EstimateItem = estimate.Item
	Estimate     = estimate.Result
)

// Estimate 估算新增這個請求會花多少錢，不建立影音，也不寫入資料庫（ING-R8）。
func (p *Pipeline) Estimate(ctx context.Context, req IngestRequest) (*Estimate, error) {
	req.Until = ""
	x, err := p.expandRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	lang, err := x.plan.eff.Language()
	if err != nil {
		return nil, err
	}
	var pod *estimate.PodcastRequest
	if x.podcast != nil {
		pod = &estimate.PodcastRequest{
			Canonical: x.podcast.canonical,
			Slug:      x.podcast.slug,
			FeedLang:  x.podcast.feed.Language,
			Episodes:  x.podcast.picked,
		}
	}
	return estimate.Run(ctx, &pipelineEstimateHost{p: p}, x.plan.eff, lang, x.targets, pod)
}

type pipelineEstimateHost struct {
	p *Pipeline
}

func (h *pipelineEstimateHost) ReadRepo() *store.Repo      { return h.p.st.Read() }
func (h *pipelineEstimateHost) Cost() *cost.Service        { return h.p.cost }
func (h *pipelineEstimateHost) Log() *slog.Logger          { return h.p.log }
func (h *pipelineEstimateHost) Limiter() *estimate.Limiter { return &h.p.estimates }
func (h *pipelineEstimateHost) CustomBase(provider string) bool {
	return h.p.customBase(provider)
}

func (h *pipelineEstimateHost) StagePromptBody(ctx context.Context, cfg profile.StageConfig) (string, error) {
	pr, err := h.p.stagePrompt(ctx, cfg)
	if err != nil {
		return "", err
	}
	return pr.Body, nil
}

func (h *pipelineEstimateHost) ResolveExecutor(eff profile.Effective, stage string, sc profile.StageContext) (profile.StageResolution, error) {
	return ResolveExecutor(eff, stage, sc)
}

func (h *pipelineEstimateHost) WrapBudgetTimeout(err error) error {
	return &UpstreamError{Msg: err.Error(), Err: err}
}

func (h *pipelineEstimateHost) Sources() estimate.SourceProbe {
	src := h.p.currentSources()
	out := estimate.SourceProbe{
		CommandASR:   make(map[string]bool, len(src.commandASR)),
		Mistral:      make(map[string]estimate.ASRSource, len(src.mistral)),
		OpenAICompat: make(map[string]bool, len(src.openAICompat)),
		ASR:          make(map[string]estimate.ASRSource, len(src.asr)),
	}
	for id, c := range src.commandASR {
		if c != nil {
			out.CommandASR[id] = true
		}
	}
	for id, mc := range src.mistral {
		if mc == nil {
			continue
		}
		mc := mc
		out.Mistral[id] = estimate.ASRSource{
			CostProvider: id,
			Endpoint:     mc.Endpoint,
			Configured:   mc.Configured,
		}
	}
	for id, c := range src.openAICompat {
		if c != nil {
			out.OpenAICompat[id] = true
		}
	}
	for id, spec := range src.asr {
		spec := spec
		out.ASR[id] = estimate.ASRSource{
			CostProvider:   spec.costProvider,
			DefaultBaseURL: spec.defaultBaseURL,
			Endpoint:       spec.client.Endpoint,
			Configured:     spec.client.Configured,
		}
	}
	if f, ok := src.fetchers[supadata.ID]; ok {
		out.Supadata = &estimate.SupadataSource{Configured: f.configured}
	}
	return out
}

func (h *pipelineEstimateHost) Probe(ctx context.Context, t source.Target, lang profile.Language) (estimate.ProbeOutcome, error) {
	ad, err := h.p.adapterFor(t.Platform)
	if err != nil {
		return estimate.ProbeOutcome{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, resolveProbeTimeout)
	defer cancel()
	item := store.Item{Platform: t.Platform, ExternalID: t.ExternalID, Part: t.Part, URL: t.URL}
	info, err := ad.probe(pctx, item)
	if err != nil {
		if ctx.Err() != nil {
			return estimate.ProbeOutcome{}, ctx.Err()
		}
		return estimate.ProbeOutcome{}, probeFailure(err)
	}
	out := estimate.ProbeOutcome{Title: info.Title}
	if info.DurationS != nil {
		d := float64(*info.DurationS)
		out.DurationS = &d
	}
	if info.Live {
		out.Notes = append(out.Notes, "這是直播或還沒首播的影音，要等結束後才會處理；長度與費用以結束後為準。")
	}
	if t.Platform == source.PlatformYouTube && slices.Contains(cookieAvailabilities, info.Availability) {
		out.RequiresCookie = true
		out.Notes = append(out.Notes, "這部影音需要 cookie 才能取得。")
	}

	originalLang, _ := inferOriginalLang(t.Platform, info.Language, info.Tracks, lang)
	chosen, decisions := selectTracks(t.Platform, info.Tracks, originalLang, lang)
	out.StageContext = estimate.ContextFor(t.Platform, originalLang, chosen != nil && chosen.Kind == transcript.KindManual, len(info.Chapters), false)
	if chosen != nil {
		out.PlatformSource = transcript.PlatformSource(t.Platform, chosen.Kind)
		return out, nil
	}
	// Bilibili 的 AI 字幕需要登入才看得到（SRC-R8）：步驟會等 cookie，上傳之後才會用 bilibili-ai。
	if t.Platform == source.PlatformBilibili && info.NeedsLogin &&
		slices.ContainsFunc(lang.CaptionPriority, func(r transcript.Rule) bool { return r.Kind == transcript.KindAuto }) {
		out.RequiresCookie = true
		out.Notes = append(out.Notes, bilibili.MsgAICaptionsNeedLogin)
		out.PlatformSource = transcript.SourceBilibiliAI
		return out, nil
	}
	// 剛發布的 YouTube 影片，自動字幕可能還沒生成：實際會先等待，最多 24 小時才改用其他來源（SRC-R6）。
	if _, waiting := h.p.waitForAutoCaptions(item, lang, info, decisions); waiting {
		out.Notes = append(out.Notes, "這部影片剛發布，自動字幕可能還沒生成；處理時會先等待，最多 24 小時之後才改用其他來源。")
	}
	return out, nil
}

func (h *pipelineEstimateHost) PodcastHasCaptions(feedLang string, ep podcast.Episode, lang profile.Language) bool {
	if !source.Implemented(transcript.SourcePodcastTranscript) {
		return false
	}
	ts := make([]podcastTranscript, 0, len(ep.Transcripts))
	for _, t := range ep.Transcripts {
		ts = append(ts, podcastTranscript{URL: t.URL, Type: t.Type, Language: t.Language, Rel: t.Rel})
	}
	tracks := podcastTracks(ts, feedLang)
	originalLang, _ := inferOriginalLang(source.PlatformPodcast, podcast.Lang(feedLang), tracks, lang)
	chosen, _ := selectTracks(source.PlatformPodcast, tracks, originalLang, lang)
	return chosen != nil
}

// probeFailure 把平台 Probe 的錯誤對應成使用者看得到的錯誤（同展開播放清單）：
// 影音不存在是 422，其他是 *UpstreamError（502）。
func probeFailure(err error) error {
	class, _ := errclass.ClassOf(err)
	switch class {
	case errclass.ClassPermanent:
		return invalidf("找不到這部影音，可能已刪除、不是公開的或有地區限制。")
	case errclass.ClassNeedsAction:
		var ce *errclass.Error
		if errors.As(err, &ce) && ce.Message != "" {
			return &UpstreamError{Msg: ce.Message, Err: err}
		}
		return &UpstreamError{Msg: "無法執行 yt-dlp，請確認已安裝（可執行 notesteme doctor）。", Err: err}
	case errclass.ClassRetryable, errclass.ClassWait, errclass.ClassBudgetBlocked:
	}
	return &UpstreamError{Msg: "yt-dlp 讀取影音資訊失敗，請稍後再試。", Err: err}
}
