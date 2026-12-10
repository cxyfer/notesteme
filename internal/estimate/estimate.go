// Package estimate 實作新增影音前的費用估算引擎（ING-R8、COST-R5）：
// 包含併發 Probe 節流、片長邊界清理、平台字幕與 ASR／Supadata fallback 定價、Podcast 估算與總額彙總。
// 套件位於 internal/pipeline 之下，透過窄介面 Host 取得儲存、計價與平台 Probe 能力，不反向依賴核心管線。
package estimate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/podcast"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/transcript"
)

const (
	// Concurrency 是整個程序同時為估價 Probe 的上限（跨請求共用，見 Limiter）。
	Concurrency = 4
	// MaxItems 是一次估價最多 Probe 的影音數；播放清單超過時只估前面這些，其餘在 notes 說明。
	MaxItems = 100
	// MaxDurationS 是估價採用的長度上限（1000 小時）；feed 宣稱更長或不是有限值時視為不知道長度。
	MaxDurationS = 1000 * 3600
)

// Budget 是一次估價所有 Probe 的總時間上限；超過時還沒估到的影音標為未知。測試可調小它。
var Budget = 3 * time.Minute

// ErrBudget 是估價的總時間用完、還沒輪到 Probe 的影音。
var ErrBudget = errors.New("估價逾時，沒有取得這部影音的資訊。")

// Limiter 限制整個程序同時為估價進行的 Probe 數：多個估價請求同時進來時，yt-dlp 的並行數不會倍增。
type Limiter struct {
	once  sync.Once
	slots chan struct{}
}

// Sem 回傳（必要時惰性初始化）併發名額通道。
func (l *Limiter) Sem() chan struct{} {
	l.once.Do(func() { l.slots = make(chan struct{}, Concurrency) })
	return l.slots
}

// Acquire 取得一個 Probe 名額；ctx 已經結束或在等待時結束就回傳 false（不佔用名額）。
func Acquire(ctx context.Context, sem chan struct{}) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// Item 是估價結果中的一部影音。金額欄位為 nil 代表「不知道」，與 0（確定不用錢）不同。
type Item struct {
	Ref   string
	Title string
	// DurationS 為 nil 代表平台沒有提供長度。
	DurationS *float64
	// ExpectedSource 是預計使用的字幕來源；nil 代表沒有可用的來源。
	ExpectedSource *string
	// ASRUSD 是語音轉錄費用：用平台字幕時為 0；長度或單價未知時為 nil。
	ASRUSD *float64
	// SourceUSD 是其他付費字幕來源（Supadata）的費用；單價未知（credit 計價）或沒有用到時為 nil。
	SourceUSD *float64
	// LLMUSD 是 LLM 步驟的費用：用片長推估 token 數，依 COST-R5 估算；
	// 片長或單價未知、或有沒有估算方法的付費步驟時為 nil；沒有任何付費 LLM 步驟時為 0。
	LLMUSD *float64
	// TotalUSD 是已知金額的和；沒有任何已知金額時為 nil。
	TotalUSD         *float64
	RequiresCookie   bool
	AlreadyInLibrary bool
	Notes            []string
	// unknown 為 true 代表有金額不知道（長度、單價未知，或 Probe 失敗）。
	unknown bool
	// sc 是估算 LLM 費用用的步驟情境；probed 為 false 代表沒有取得影音的資訊（Probe 失敗），不估算 LLM 費用。
	sc     profile.StageContext
	probed bool
}

// Result 是估價的結果。
type Result struct {
	Items []Item
	// TotalUSD 是各部影音已知金額的和。
	TotalUSD   float64
	Currency   string
	PricesAsOf string
	Notes      []string
}

// ASRSource 描述單一 ASR 來源在估價時需要查詢的端點與 API key 狀態。
type ASRSource struct {
	CostProvider   string
	DefaultBaseURL string
	Endpoint       func() (baseURL, model string)
	Configured     func(context.Context) (bool, error)
}

// SupadataSource 描述 Supadata 來源在估價時的設定狀態查詢。
type SupadataSource struct {
	Configured func(context.Context) (bool, error)
}

// SourceProbe 是一次估價所需的來源快照。
type SourceProbe struct {
	CommandASR   map[string]bool
	Mistral      map[string]ASRSource
	OpenAICompat map[string]bool
	ASR          map[string]ASRSource
	Supadata     *SupadataSource
}

// ProbeOutcome 是平台 Probe 與字幕選軌後的估價輸入。
type ProbeOutcome struct {
	Title          string
	DurationS      *float64
	RequiresCookie bool
	Notes          []string
	StageContext   profile.StageContext
	// PlatformSource 非空表示已選用平台（或 Bilibili AI）字幕，不需走 ASR fallback。
	PlatformSource string
}

// PodcastRequest 描述待估價的 Podcast 集數集合。
type PodcastRequest struct {
	Canonical string
	Slug      string
	FeedLang  string
	Episodes  []podcast.Episode
}

// Host 定義估價引擎對外依賴的窄介面，由 internal/pipeline 實作注入。
type Host interface {
	ReadRepo() *store.Repo
	Cost() *cost.Service
	Log() *slog.Logger
	Limiter() *Limiter
	Sources() SourceProbe
	Probe(ctx context.Context, t source.Target, lang profile.Language) (ProbeOutcome, error)
	PodcastHasCaptions(feedLang string, ep podcast.Episode, lang profile.Language) bool
	StagePromptBody(ctx context.Context, cfg profile.StageConfig) (string, error)
	ResolveExecutor(eff profile.Effective, stage string, sc profile.StageContext) (profile.StageResolution, error)
	CustomBase(provider string) bool
	WrapBudgetTimeout(err error) error
}

// Run 執行估價流程（不建立影音、不寫入資料庫）：展開後的 targets 或 podcast 經由 Probe／feed 取得長度與字幕來源，
// 再計算 ASR／Supadata／LLM 費用並彙總總額。
func Run(ctx context.Context, h Host, eff profile.Effective, lang profile.Language, targets []source.Target, pod *PodcastRequest) (*Result, error) {
	e := newEstimator(h, lang, eff)
	out := &Result{Currency: "USD", PricesAsOf: cost.PricesAsOf, Notes: []string{}}
	if pod == nil && len(targets) > MaxItems {
		out.Notes = append(out.Notes, fmt.Sprintf("共 %d 部影音，只估算前 %d 部。", len(targets), MaxItems))
		targets = targets[:MaxItems]
	}
	var err error
	if pod != nil {
		if out.Items, err = e.podcastItems(ctx, pod); err != nil {
			return nil, err
		}
	} else if out.Items, err = e.probeItems(ctx, targets); err != nil {
		return nil, err
	}

	for i := range out.Items {
		if err := e.llm(ctx, &out.Items[i]); err != nil {
			return nil, err
		}
	}
	unknown := false
	for _, it := range out.Items {
		if it.TotalUSD != nil {
			out.TotalUSD += *it.TotalUSD
		}
		if it.unknown {
			unknown = true
		}
	}
	out.TotalUSD = RoundUSD(out.TotalUSD)
	if e.allFailed {
		out.Notes = append(out.Notes, "所有影音都無法取得資訊，原因見各項的說明。")
	}
	if unknown {
		out.Notes = append(out.Notes, "部分金額未知")
	}
	return out, nil
}

// asrEstimateState 是一次估價中單一 ASR 來源的快取狀態（延遲查詢一次，多個 goroutine 共用安全）。
type asrEstimateState struct {
	once       sync.Once
	spec       ASRSource
	ready      bool
	model      string
	note       string
	customBase bool
}

type mistralEstState struct {
	ready      bool
	model      string
	customBase bool
	note       string
}

type estimator struct {
	h         Host
	src       SourceProbe
	lang      profile.Language
	eff       profile.Effective
	allFailed bool

	asr map[string]*asrEstimateState

	supadataOnce  sync.Once
	supadataReady bool
	supadataNote  string

	mistralMu    sync.Mutex
	mistralCache map[string]mistralEstState
}

func newEstimator(h Host, lang profile.Language, eff profile.Effective) *estimator {
	src := h.Sources()
	asr := make(map[string]*asrEstimateState, len(src.ASR))
	for id, spec := range src.ASR {
		asr[id] = &asrEstimateState{spec: spec}
	}
	return &estimator{h: h, src: src, lang: lang, eff: eff, asr: asr}
}

func (e *estimator) mistralState(ctx context.Context, id string) (ready bool, model string, customBase bool, note string) {
	e.mistralMu.Lock()
	if st, ok := e.mistralCache[id]; ok {
		e.mistralMu.Unlock()
		return st.ready, st.model, st.customBase, st.note
	}
	e.mistralMu.Unlock()

	mc, has := e.src.Mistral[id]
	var st mistralEstState
	if !has || mc.Endpoint == nil {
		st.note = "已略過 " + id + "：來源沒有註冊。"
	} else {
		var base string
		base, st.model = mc.Endpoint()
		defBase := mc.DefaultBaseURL
		if defBase == "" {
			defBase = mistral.DefaultBaseURL
		}
		st.customBase = strings.TrimRight(base, "/") != strings.TrimRight(defBase, "/")
		ok, err := mc.Configured(ctx)
		switch {
		case err != nil:
			if log := e.h.Log(); log != nil {
				log.DebugContext(ctx, "估價時讀取 ASR API key 失敗，視為沒有設定", "provider", id, "error", err.Error())
			}
			st.note = "已略過 " + id + "：無法確認 API key。"
		case !ok:
			st.note = "已略過 " + id + "：沒有設定 API key。"
		default:
			st.ready = true
		}
	}

	e.mistralMu.Lock()
	if e.mistralCache == nil {
		e.mistralCache = map[string]mistralEstState{}
	}
	e.mistralCache[id] = st
	e.mistralMu.Unlock()
	return st.ready, st.model, st.customBase, st.note
}

func (e *estimator) asrState(ctx context.Context, id string) (ready bool, spec ASRSource, model, note string, customBase bool) {
	st, ok := e.asr[id]
	if !ok {
		return false, ASRSource{}, "", fmt.Sprintf("已略過 %s：來源沒有註冊。", id), false
	}
	st.once.Do(func() {
		base, m := st.spec.Endpoint()
		st.model = m
		// 自訂的 base_url 可能是其他相容服務（例如自架的 Whisper），內建單價不適用。
		st.customBase = strings.TrimRight(base, "/") != strings.TrimRight(st.spec.DefaultBaseURL, "/")
		configured, err := st.spec.Configured(ctx)
		switch {
		case err != nil:
			if log := e.h.Log(); log != nil {
				log.DebugContext(ctx, "估價時讀取 ASR API key 失敗，視為沒有設定", "source", id, "error", err.Error())
			}
			st.note = fmt.Sprintf("已略過 %s：無法確認 API key。", id)
		case !configured:
			st.note = fmt.Sprintf("已略過 %s：沒有設定 API key。", id)
		default:
			st.ready = true
		}
	})
	return st.ready, st.spec, st.model, st.note, st.customBase
}

func (e *estimator) supadataState(ctx context.Context) (ready bool, note string) {
	e.supadataOnce.Do(func() {
		if e.src.Supadata == nil {
			e.supadataNote = "已略過 supadata：沒有設定 API key。"
			return
		}
		if e.src.Supadata.Configured == nil {
			e.supadataReady = true
			return
		}
		switch ok, err := e.src.Supadata.Configured(ctx); {
		case err != nil:
			if log := e.h.Log(); log != nil {
				log.DebugContext(ctx, "估價時讀取 Supadata API key 失敗，視為沒有設定", "error", err.Error())
			}
			e.supadataNote = "已略過 supadata：無法確認 API key。"
		case !ok:
			e.supadataNote = "已略過 supadata：沒有設定 API key。"
		default:
			e.supadataReady = true
		}
	})
	return e.supadataReady, e.supadataNote
}

func (e *estimator) probeItems(ctx context.Context, targets []source.Target) ([]Item, error) {
	items := make([]Item, len(targets))
	errs := make([]error, len(targets))
	bctx, cancel := context.WithTimeout(ctx, Budget)
	defer cancel()
	sem := e.h.Limiter().Sem()
	var wg sync.WaitGroup
	for i, t := range targets {
		if !Acquire(bctx, sem) {
			items[i] = Item{Ref: source.Ref(t.Platform, t.ExternalID, t.Part), Notes: []string{}}
			errs[i] = ErrBudget
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			items[i], errs[i] = e.probeItem(bctx, t)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, err := range errs {
		if le := (*LibraryError)(nil); errors.As(err, &le) {
			return nil, err
		}
	}
	failed := 0
	for i, err := range errs {
		if err == nil {
			continue
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = ErrBudget
		}
		if len(targets) == 1 {
			if errors.Is(err, ErrBudget) {
				return nil, e.h.WrapBudgetTimeout(err)
			}
			return nil, err
		}
		// 多部影音：一部失敗不讓整份估價失敗，在該項說明。
		failed++
		items[i].unknown = true
		items[i].Notes = append(items[i].Notes, err.Error())
	}
	if failed == len(targets) && failed > 0 {
		e.allFailed = true
	}
	return items, nil
}

func (e *estimator) probeItem(ctx context.Context, t source.Target) (Item, error) {
	it := Item{Ref: source.Ref(t.Platform, t.ExternalID, t.Part), Notes: []string{}}
	in, err := e.inLibrary(ctx, t)
	if err != nil {
		return it, err
	}
	it.AlreadyInLibrary = in
	out, err := e.h.Probe(ctx, t, e.lang)
	if err != nil {
		return it, err
	}
	it.Title = out.Title
	it.SetDuration(out.DurationS)
	it.RequiresCookie = out.RequiresCookie
	if len(out.Notes) > 0 {
		it.Notes = append(it.Notes, out.Notes...)
	}
	it.probed = true
	it.sc = out.StageContext
	if out.PlatformSource != "" {
		e.platformCaptions(&it, out.PlatformSource)
		return it, nil
	}
	e.fallback(ctx, &it, t.Platform)
	return it, nil
}

func (e *estimator) podcastItems(ctx context.Context, s *PodcastRequest) ([]Item, error) {
	key, existing, err := e.h.ReadRepo().PeekPodcastFeedKey(ctx, s.Canonical, s.Slug)
	if err != nil {
		return nil, &LibraryError{Err: err}
	}
	items := make([]Item, 0, len(s.Episodes))
	for _, ep := range s.Episodes {
		externalID := podcast.ExternalID(key, ep.GUID)
		it := Item{Ref: source.Ref(source.PlatformPodcast, externalID, 0), Title: ep.Title, Notes: []string{}}
		if existing {
			if it.AlreadyInLibrary, err = e.inLibrary(ctx, source.Target{Platform: source.PlatformPodcast, ExternalID: externalID}); err != nil {
				return nil, err
			}
		}
		it.SetDuration(ep.DurationS)
		it.probed = true
		it.sc = ContextFor(source.PlatformPodcast, podcast.Lang(s.FeedLang), false, 0, true)
		if e.h.PodcastHasCaptions(s.FeedLang, ep, e.lang) {
			e.platformCaptions(&it, transcript.SourcePodcastTranscript)
		} else {
			e.fallback(ctx, &it, source.PlatformPodcast)
		}
		items = append(items, it)
	}
	return items, nil
}

// SetDuration 記錄影音的長度。長度來自不可信的 feed 或平台：不是有限值、負數或超過 MaxDurationS 時
// 視為不知道長度（DurationS 為 nil），在 notes 說明，金額也不會因此變成無限大。
func (it *Item) SetDuration(d *float64) {
	if d == nil {
		return
	}
	if math.IsNaN(*d) || math.IsInf(*d, 0) || *d < 0 || *d > MaxDurationS {
		it.Notes = append(it.Notes, "影音宣稱的長度不合理，視為不知道長度。")
		return
	}
	v := *d
	it.DurationS = &v
}

func (e *estimator) inLibrary(ctx context.Context, t source.Target) (bool, error) {
	it, err := e.h.ReadRepo().ItemByKey(ctx, t.Platform, t.ExternalID, t.Part)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		return false, &LibraryError{Err: err}
	}
	return it.DeletedAt == nil, nil
}

// LibraryError 是查詢媒體庫失敗：整份估價失敗，不會只記在單一項目的 notes。
type LibraryError struct{ Err error }

func (e *LibraryError) Error() string { return "查詢媒體庫失敗：" + e.Err.Error() }
func (e *LibraryError) Unwrap() error { return e.Err }

func (e *estimator) llm(ctx context.Context, it *Item) error {
	if !it.probed {
		return nil
	}
	est, err := EstimateLLM(ctx, e.h, e.eff, it.sc, it.Title, it.DurationS)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if log := e.h.Log(); log != nil {
			log.DebugContext(ctx, "估算 LLM 費用失敗，視為未知", "ref", it.Ref, "error", err.Error())
		}
		est = LLMEstimate{Unknown: 1}
	}
	if est.Unknown > 0 {
		it.LLMUSD = nil
		it.unknown = true
		if it.DurationS == nil {
			it.Notes = append(it.Notes, "不知道影音的長度，無法估算 LLM 費用。")
		} else {
			it.Notes = append(it.Notes, "部分 LLM 步驟找不到單價或沒有估算方法，無法估算 LLM 費用。")
		}
	} else {
		it.LLMUSD = USD(est.USD.USD())
		if est.USD > 0 {
			it.Notes = append(it.Notes, "LLM 費用依片長推估字幕長度，是估算值。")
		}
	}
	it.Finish()
	return nil
}

func (e *estimator) platformCaptions(it *Item, src string) {
	it.ExpectedSource = &src
	it.ASRUSD = USD(0)
	it.Finish()
}

// AsrPlatform 回報 ASR 來源是否支援這個平台的音訊取得。
func AsrPlatform(platform string) bool {
	return platform == source.PlatformYouTube || platform == source.PlatformPodcast
}

// SupadataPlatform 回報 Supadata 是否處理這個平台：它只收影片網址（Podcast 的網址是 feed，不適用）。
func SupadataPlatform(platform string) bool {
	return platform == source.PlatformYouTube || platform == source.PlatformBilibili
}

func (e *estimator) fallback(ctx context.Context, it *Item, platform string) {
	for _, id := range e.lang.Fallback {
		// 自訂 ASR provider（command、mistral、openai-compatible）可能覆蓋內建 ID，必須優先分派。
		if e.src.CommandASR[id] {
			if !AsrPlatform(platform) {
				continue
			}
			src := id
			it.ExpectedSource = &src
			it.ASRUSD = USD(0)
			it.Finish()
			return
		}
		if _, hasMistral := e.src.Mistral[id]; hasMistral {
			ready, model, customBase, note := e.mistralState(ctx, id)
			if !ready {
				it.Notes = append(it.Notes, note)
				continue
			}
			if !AsrPlatform(platform) {
				continue
			}
			src := id
			it.ExpectedSource = &src
			e.asrPriceFor(ctx, it, id, model, customBase)
			it.Finish()
			return
		}
		_, hasASR := e.asr[id]
		if e.src.OpenAICompat[id] || (id != supadata.ID && hasASR) {
			ready, spec, model, note, customBase := e.asrState(ctx, id)
			if !ready {
				it.Notes = append(it.Notes, note)
				continue
			}
			if !AsrPlatform(platform) {
				continue
			}
			src := id
			it.ExpectedSource = &src
			e.asrPriceFor(ctx, it, spec.CostProvider, model, customBase)
			it.Finish()
			return
		}
		if id == supadata.ID {
			if !SupadataPlatform(platform) {
				continue
			}
			if ready, note := e.supadataState(ctx); !ready {
				it.Notes = append(it.Notes, note)
				continue
			}
			src := supadata.ID
			it.ExpectedSource = &src
			it.ASRUSD = USD(0)
			e.supadataPrice(ctx, it)
			it.Finish()
			return
		}
	}
	it.ASRUSD = USD(0)
	it.Notes = append(it.Notes, "沒有可用的字幕來源")
	it.Finish()
}

func (e *estimator) asrPriceFor(ctx context.Context, it *Item, providerID, model string, customBase bool) {
	if it.DurationS == nil {
		it.unknown = true
		it.Notes = append(it.Notes, "不知道影音的長度，無法估算語音轉錄費用。")
		return
	}
	est, priced, err := e.unitEstimate(ctx, cost.Call{
		Stage: profile.StageTranscript, Provider: providerID, Model: model, CustomBase: customBase,
		Unit: cost.UnitAudioHour, Units: *it.DurationS / 3600,
	})
	switch {
	case err != nil:
		if log := e.h.Log(); log != nil {
			log.DebugContext(ctx, "估價時讀取 ASR 的單價失敗", "provider", providerID, "error", err.Error())
		}
		it.unknown = true
		it.Notes = append(it.Notes, "無法讀取 "+model+" 的單價，無法估算語音轉錄費用。")
	case !priced && customBase:
		it.unknown = true
		it.Notes = append(it.Notes, ProviderDisplayName(providerID)+" 使用自訂的 base_url，沒有內建單價，也沒有設定單價，無法估算語音轉錄費用。")
	case !priced:
		it.unknown = true
		it.Notes = append(it.Notes, "沒有 "+model+" 的單價，無法估算語音轉錄費用。")
	default:
		it.ASRUSD = USD(est.USD())
	}
}

// ProviderDisplayName 回傳語音轉錄供應商的顯示名稱。
func ProviderDisplayName(id string) string {
	switch id {
	case groq.ID:
		return "Groq"
	case "openai", groq.OpenAIWhisperID:
		return groq.OpenAIDisplayName
	default:
		return id
	}
}

func (e *estimator) supadataPrice(ctx context.Context, it *Item) {
	var durS float64
	if it.DurationS != nil {
		durS = *it.DurationS
	}
	est, priced, err := e.unitEstimate(ctx, cost.Call{
		Stage: profile.StageTranscript, Provider: supadata.ID, Model: supadata.PriceModel,
		Unit: cost.UnitCredit, Units: supadata.EstimateCredits(e.lang.Supadata.Mode, durS),
	})
	switch {
	case err != nil:
		if log := e.h.Log(); log != nil {
			log.DebugContext(ctx, "估價時讀取 Supadata 的單價失敗", "error", err.Error())
		}
		it.unknown = true
		it.Notes = append(it.Notes, "無法讀取 Supadata 的單價，無法換算成金額。")
	case !priced:
		it.unknown = true
		it.Notes = append(it.Notes, "Supadata 以 credit 計價，沒有內建單價，無法換算成金額。")
	default:
		it.SourceUSD = USD(est.USD())
		if e.lang.Supadata.Mode != supadata.ModeNative {
			it.Notes = append(it.Notes, "Supadata 的 credit 依片長以 AI 產生字幕的用量推估，是估算值。")
		}
	}
}

func (e *estimator) unitEstimate(ctx context.Context, c cost.Call) (cost.Micro, bool, error) {
	if svc := e.h.Cost(); svc != nil {
		return svc.Estimate(ctx, e.h.ReadRepo(), c)
	}
	if c.CustomBase {
		return 0, false, nil
	}
	price, ok := cost.Lookup(c.Provider, c.Model, c.Unit)
	if !ok {
		return 0, false, nil
	}
	m, _ := cost.FromUSD(c.Units * price.USDPerUnit)
	return m, true, nil
}

// Finish 算出項目的總額：已知金額的和，沒有任何已知金額時為 nil。
func (it *Item) Finish() {
	var sum float64
	known := false
	for _, v := range []*float64{it.ASRUSD, it.SourceUSD, it.LLMUSD} {
		if v != nil {
			sum, known = sum+*v, true
		}
	}
	if known {
		it.TotalUSD = USD(sum)
	}
}

// USD 把金額四捨五入到 1e-6 美元（避免浮點誤差顯示成 0.30000000000000004）。
func USD(v float64) *float64 {
	r := RoundUSD(v)
	return &r
}

// RoundUSD 將金額四捨五入至 1e-6 美元。
func RoundUSD(v float64) float64 { return math.Round(v*1e6) / 1e6 }
