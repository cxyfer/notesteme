// Package pipeline 建立影音、決定各步驟怎麼執行，並把步驟的結果寫回資料庫。
//
// M1 只有確定性的步驟（plan 第 5 節）：metadata → transcript → normalize。
// 任務依 DAG 建立：上游完成後才建立下游任務；單次覆寫的 until 之後的步驟不建立（PIPE-R1）。
package pipeline

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/estimate"
	"github.com/cxyfer/notesteme/internal/hubclient"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/notify"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source/bilibili"
	"github.com/cxyfer/notesteme/internal/source/cmdasr"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/source/youtube"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/toolexec"
	"github.com/cxyfer/notesteme/internal/vault"
)

// YouTube 是步驟用到的 YouTube 功能（*youtube.Client 實作它）；測試可以替換。
type YouTube interface {
	Probe(ctx context.Context, videoID string) (*youtube.Info, error)
	FetchCaptions(ctx context.Context, videoID string, t youtube.Track, dir string) ([]byte, error)
	// Playlist 展開播放清單（ING-R4）。
	Playlist(ctx context.Context, playlistID string) ([]youtube.PlaylistEntry, error)
	Version(ctx context.Context) (string, error)
	// DownloadAudio 下載影片的最佳音訊到 dir，回傳檔案路徑（ASR 來源使用）。
	DownloadAudio(ctx context.Context, videoID, dir string) (string, error)
}

// Bilibili 是步驟用到的 Bilibili 功能（*bilibili.Client 實作它）；測試可以替換。
// part 從 1 起算。
type Bilibili interface {
	// Parts 展開影片的分P（ING-R3）。
	Parts(ctx context.Context, bvid string) ([]bilibili.PartEntry, error)
	Probe(ctx context.Context, bvid string, part int) (*bilibili.Info, error)
	// FetchCaptions 下載字幕軌；key 是 Probe 回報的原始鍵。
	FetchCaptions(ctx context.Context, bvid string, part int, key, dir string) ([]byte, error)
	Version(ctx context.Context) (string, error)
}

// Supadata 是 Supadata 字幕來源（*supadata.Client 實作它）；測試可以替換。
type Supadata interface {
	Fetch(ctx context.Context, videoURL, mode string, opts ...supadata.Option) (*supadata.Result, error)
}

// Groq 是 Groq 的語音轉錄來源（*groq.Client 實作它）；測試可以替換。
type Groq interface {
	Transcribe(ctx context.Context, audioPath, langHint string, opts ...groq.Option) (*groq.Result, error)
	// Configured 回報有沒有 API key；沒有時不下載音訊。讀取 key 失敗時回傳錯誤。
	Configured(ctx context.Context) (bool, error)
	// Endpoint 回傳實際使用的 base_url 與 model，它們影響結果，屬於快取鍵。
	Endpoint() (baseURL, model string)
	// MaxFileBytes 是單一音檔的大小上限；超過就要切塊（SRC-R12）。
	MaxFileBytes() int64
}

// Mistral 是設定檔中 type 為 mistral 的語音轉錄來源（*mistral.Client 實作它）；測試可以替換。
type Mistral interface {
	Transcribe(ctx context.Context, audioPath, langHint string, opts ...mistral.Option) (*mistral.Result, error)
	Configured(ctx context.Context) (bool, error)
	Endpoint() (baseURL, model string)
	TimingGranularity() string
	MaxFileBytes() int64
	MaxDurationS() float64
}

// CommandASR 是設定檔中 type 為 command 的語音轉錄來源（*cmdasr.Client 實作它）；測試可以替換。
type CommandASR interface {
	Transcribe(ctx context.Context, audioPath, dir, langHint string) (*cmdasr.Result, error)
	TimingGranularity() string
	Spec() config.ASRProvider
	CacheIdentity() string
}

// Deps 是 Pipeline 的依賴。
type Deps struct {
	Store *store.Store
	Clock clock.Clock
	// DataDir 是資料目錄；產出寫在其下的 artifacts/，暫存檔在 tmp/。
	DataDir string
	Log     *slog.Logger
	YouTube YouTube
	// Bilibili 是 Bilibili 的來源；nil 代表沒有設定，新增 Bilibili 影片時回 501。
	Bilibili Bilibili
	// Supadata 是 Supadata 字幕來源（SRC-R3）；nil 代表沒有設定 API key，fallback 列出它時記為 not_configured。
	Supadata Supadata
	// Groq 是 Groq 語音轉錄來源（SRC-R3）；nil 代表來源沒有註冊，fallback 列出它時記為 not_configured。
	// 沒有 API key 時，client 仍然存在，Transcribe 會回報 ErrNoKey（同樣記為 not_configured）。
	Groq Groq
	// Whisper1 是 OpenAI 官方 Whisper（whisper-1）語音轉錄來源；nil 代表來源沒有註冊。
	Whisper1 Groq
	// Mistral 是設定檔 asr.providers 中 type 為 mistral 的語音轉錄來源，以 provider id 為 key。
	Mistral map[string]Mistral
	// OpenAICompat 是設定檔 asr.providers 中 type 為 openai-compatible 的語音轉錄來源，以 provider id 為 key。
	OpenAICompat map[string]Groq
	// CommandASR 是設定檔 asr.providers 中 type 為 command 的語音轉錄來源，以 provider id 為 key。
	CommandASR map[string]CommandASR
	// HTTP 是對外 HTTP 的 client（netguard 的 Transport，ADR-0014）；nil 時辨識網址不會抓取任何內容。
	HTTP *http.Client
	// CheckURL 在不連線的情況下預檢網址的目的地會不會被封鎖（netguard.CheckURL）；新增 Podcast 單集時用來提早回報（GRD-R2）。
	// 防護造成的錯誤（netguard.PolicyMessage 認得的）會讓新增失敗；解析失敗等其他錯誤只記 log。nil 代表略過預檢。
	CheckURL func(ctx context.Context, rawURL string) error
	// Media 是 ffprobe 與 ffmpeg 的包裝（ING-05）；nil 代表不支援本機影音的探測與前處理。
	Media *media.Tool
	// Files 是程式內讀取本機檔案的守衛（serve 為 inbox、media_roots 與 <data>/uploads；standalone 不受限制）；
	// nil 代表不支援讀取本機檔案。
	Files *pathguard.Guard
	// Wake 在建立了新任務時呼叫，讓 worker 醒來；可以是 nil。
	Wake func()
	// Version 是 notesteme 的版本，寫進來源紀錄。
	Version string
	// TrashRetention 是垃圾桶保留的時間，垃圾桶列表用它算出 purge_at（DEL-R4）；0 代表預設的 30 天。
	// 由 DEL-B2 接上設定檔的 library.trash_retention_days。
	TrashRetention time.Duration
	// ImplVersions 覆寫步驟的 impl_version（PIPE-R6），key 是步驟名稱；只給測試使用，nil 代表全用預設值。
	ImplVersions map[string]int
	// Providers 回答 LLM provider 存不存在（PRF-R4）；nil 代表不檢查 provider 是否存在。
	Providers ProviderCatalog
	// TxProviders 在寫入交易內建立與該交易一致的 ProviderCatalog（含 api_providers 表與 SourceCatalog）；
	// nil 時退回使用 Providers。
	TxProviders func(ctx context.Context, r *store.Repo) (ProviderCatalog, error)
	// SourcesSnapshot 若非 nil，ASR 轉錄、佇列分類、估價與重跑估算均從統一不可變快照無鎖讀取來源。
	SourcesSnapshot func() *SourcesSnapshot
	// Outputs 回答設定檔的 vault 與 hook 存不存在（VAULT-R1、R10）；nil 代表不檢查。
	Outputs OutputCatalog
	// Vaults、Hooks 是設定檔定義的 vault 與 hook（VAULT-R1、R10），以 id 為鍵；nil 代表沒有定義。
	Vaults map[string]vault.Def
	Hooks  map[string]vault.Hook
	// Runner 執行 git 與 hook（VAULT-R7、R11）；Env 是 notesteme 的環境變數（PATH、vault 的憑證、hook 的 env_allowlist）。
	Runner toolexec.Runner
	Env    map[string]string
	// Prompts 解析 prompt 引用（PRM、PRF-R4）；nil 代表不檢查 prompt 是否存在，也不記錄 prompt 版本。
	Prompts PromptResolver
	// LLM 是 LLM provider 的 client、API key 與限流（LLM 規格）；nil 代表 api executor 的 LLM 步驟以 permanent 失敗。
	LLM *llm.Registry
	// SponsorBlock 查詢 SponsorBlock 的片段（SPB-R2）；nil 代表沒有設定，sponsorblock 步驟以 permanent 失敗。
	SponsorBlock SponsorBlockLookup
	// SponsorBlockBaseURL 是設定檔的 sponsorblock.base_url，寫進來源紀錄（SPB-R6）。
	SponsorBlockBaseURL string
	// Notify 在步驟狀態寫回的同一個交易中寫入通知事件（NOTIFY-R3）；nil 代表不通知。
	Notify *notify.Outbox
	// Cost 為付費的 LLM 請求記帳、預留與檢查預算（COST）；nil 代表不記帳（單元測試的最小組裝）。
	Cost *cost.Service
	// Hub 是 Client 對 Hub 的連線（HSHR）；nil 或沒有 hub.url 時不分享、不重新生成、不查詢。
	Hub *hubclient.Client
	// HubPrecheck 回報 ASR 前查詢是否開啟（HSHR-R12）；nil 代表關閉。
	HubPrecheck func(ctx context.Context) (bool, error)
	// SecretValues 回傳資料庫中所有 secret 的明文（API key、cookie、Hub token），只用於匯出與分享前的洩漏掃描；
	// nil 代表沒有。
	SecretValues func(ctx context.Context) ([]string, error)
	// OnBatchSettled 在一個批次進入終態（ended/cancelled/failed）提交後呼叫，讓協調器可立即重建快照切回設定檔遮蔽。
	OnBatchSettled func(ctx context.Context, providerID string)
}

// Pipeline 是影音處理的入口：API 呼叫 Ingest 與查詢方法，worker 呼叫 Handle。
type Pipeline struct {
	st      *store.Store
	clock   clock.Clock
	dataDir string
	log     *slog.Logger
	yt      YouTube
	bili    Bilibili
	// fetchers 是可以執行的 fallback 來源（SRC-R3），依來源 ID。
	fetchers map[string]fallbackFetcher
	// asr 是已註冊的內建與 OpenAI 相容 ASR 來源規格，給估價與重跑估算使用（依來源 ID）。
	asr          map[string]asrSpec
	mistral      map[string]Mistral
	openAICompat map[string]Groq
	commandASR   map[string]CommandASR
	http         *http.Client
	checkFn      func(ctx context.Context, rawURL string) error
	media        *media.Tool
	files        *pathguard.Guard
	wake         func()
	version      string
	// trashRetention 是垃圾桶保留的時間（已套用預設值）。
	trashRetention time.Duration
	// tasks 結束永久刪除時殘留的任務（DEL-R6）；可以是 nil，見 SetTaskCanceller。
	tasks TaskCanceller
	// beforeRerunTx 只給測試使用：Rerun 讀取影音之後、開啟寫入交易之前呼叫，用來重現與垃圾桶的競態。
	beforeRerunTx func()

	// impl 是 impl_version 的覆寫（PIPE-R6）；worker 與測試介面並行存取，用 implMu 保護。
	implMu sync.RWMutex
	impl   map[string]int

	// trashLocks 讓同一部影音的移到垃圾桶（含 commit 之後的善後）與還原互斥（DEL-R2、R5）。
	trashLocks itemLocks

	// uploadHolds 讓備份期間的永久刪除延後刪除上傳原始檔（OPS-R1），見 HoldUploads。
	uploadHolds uploadHolds

	// estimates 限制估價同時進行的 Probe 數（跨請求共用）。
	estimates estimate.Limiter

	// previewSlots 限制每個 Pipeline 實例同時進行的樣式預覽（ffmpeg）數量；previewCache 快取無影片的合成畫布預覽。
	previewSlots chan struct{}
	previewCache *previewCache

	// providers、prompts 是驗證與 Compose 查詢外部資源用的（見 Deps）；可以是 nil。
	providers       ProviderCatalog
	txProviders     func(ctx context.Context, r *store.Repo) (ProviderCatalog, error)
	sourcesSnapshot func() *SourcesSnapshot
	onBatchSettled  func(ctx context.Context, providerID string)
	outputs         OutputCatalog
	prompts         PromptResolver
	// vaults、hooks 見 Deps.Vaults、Deps.Hooks。
	vaults map[string]vault.Def
	hooks  map[string]vault.Hook
	runner toolexec.Runner
	env    map[string]string
	// vaultLocks 讓同一個 vault 的發布互斥。
	vaultLocks itemLocks
	llm        *llm.Registry
	// sponsor、sponsorBase 見 Deps.SponsorBlock、Deps.SponsorBlockBaseURL。
	sponsor     SponsorBlockLookup
	sponsorBase string
	// agentLimit 回傳資源類別的並行上限，Agent 領取時用（AGT-R2）；nil 時用 queue.DefaultLimit。
	agentLimit func(class queue.ResourceClass) int
	// notify 見 Deps.Notify。
	notify *notify.Outbox
	// cost 見 Deps.Cost。
	cost *cost.Service
	// batchAPIFor 替換 Batch API 的 client（只給測試，SetBatchAPI）；nil 時用 provider 的 HTTP client。
	batchAPIFor func(ctx context.Context, provider string) (BatchAPI, error)
	// hub、hubPrecheck 見 Deps.Hub、Deps.HubPrecheck。
	hub         *hubclient.Client
	hubPrecheck func(ctx context.Context) (bool, error)
	// secretValues 見 Deps.SecretValues。
	secretValues func(ctx context.Context) ([]string, error)
}

// New 建立 Pipeline。
func New(d Deps) *Pipeline {
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	wake := d.Wake
	if wake == nil {
		wake = func() {}
	}
	var impl map[string]int
	if len(d.ImplVersions) > 0 {
		impl = make(map[string]int, len(d.ImplVersions))
		for k, v := range d.ImplVersions {
			impl[k] = v
		}
	}
	retention := d.TrashRetention
	if retention <= 0 {
		retention = DefaultTrashRetention
	}
	var mistralClients map[string]Mistral
	if len(d.Mistral) > 0 {
		mistralClients = make(map[string]Mistral, len(d.Mistral))
		for k, v := range d.Mistral {
			if v != nil {
				mistralClients[k] = v
			}
		}
	}
	var openAICompatClients map[string]Groq
	if len(d.OpenAICompat) > 0 {
		openAICompatClients = make(map[string]Groq, len(d.OpenAICompat))
		for k, v := range d.OpenAICompat {
			if v != nil {
				openAICompatClients[k] = v
			}
		}
	}
	var commandClients map[string]CommandASR
	if len(d.CommandASR) > 0 {
		commandClients = make(map[string]CommandASR, len(d.CommandASR))
		for k, v := range d.CommandASR {
			if v != nil {
				commandClients[k] = v
			}
		}
	}
	return &Pipeline{trashRetention: retention, impl: impl, st: d.Store, clock: d.Clock, dataDir: d.DataDir, log: log, yt: d.YouTube, bili: d.Bilibili, fetchers: newFetchers(d), asr: asrSpecs(d), mistral: mistralClients, openAICompat: openAICompatClients, commandASR: commandClients, http: d.HTTP, checkFn: d.CheckURL, media: d.Media, files: d.Files, wake: wake, version: d.Version, providers: d.Providers, txProviders: d.TxProviders, sourcesSnapshot: d.SourcesSnapshot, onBatchSettled: d.OnBatchSettled, outputs: d.Outputs, prompts: d.Prompts, llm: d.LLM, sponsor: d.SponsorBlock, sponsorBase: d.SponsorBlockBaseURL, notify: d.Notify, vaults: d.Vaults, hooks: d.Hooks, runner: d.Runner, env: d.Env, cost: d.Cost,
		hub: d.Hub, hubPrecheck: d.HubPrecheck, secretValues: d.SecretValues,
		previewSlots: make(chan struct{}, maxPreviews), previewCache: newPreviewCache()}
}

// settingKey 是全域設定區段在 settings 表中的 key。
func settingKey(section string) string { return "settings." + section }

// globalSections 是可以用 PUT /api/settings/{section} 設定的全域設定區段（D16）。body 都是物件；
// outputs、glossary 是陣列，不開放全域設定。
var globalSections = []string{"language", "timing", "llm", "agent", "subtitle_rules", "stages", "supadata"}

// globalConfig 讀出全域設定（資料庫），形狀與 Effective 相同：{"language": {...}}。沒有設定過的區段不在其中。
func (p *Pipeline) globalConfig(ctx context.Context) (map[string]any, error) {
	return globalConfigIn(ctx, p.st.Read())
}

// globalConfigIn 在給定的 Repo（唯讀或交易）上讀出全域設定；prompt 刪除前的檢查要在同一個交易內讀（P7）。
func globalConfigIn(ctx context.Context, r *store.Repo) (map[string]any, error) {
	out := map[string]any{}
	for _, s := range globalSections {
		raw, ok, err := r.Setting(ctx, settingKey(s))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, err
		}
		out[s] = v
	}
	return out, nil
}

// GetSettings 回傳全域設定區段的生效值（內建預設加上使用者設定）。
// 沒有內建預設的區段（timing、llm、agent、subtitle_rules）回傳存下來的值，沒存過就是空物件；
// 它們的預設值由使用它們的切片在 accessor 中補上。其他區段回傳 *NotImplementedError。
func (p *Pipeline) GetSettings(ctx context.Context, section string) (map[string]any, error) {
	if !slices.Contains(globalSections, section) {
		return nil, &NotImplementedError{What: "設定區段 " + section}
	}
	global, err := p.globalConfig(ctx)
	if err != nil {
		return nil, err
	}
	eff, err := BuildEffective(global)
	if err != nil {
		return nil, err
	}
	if v, ok := eff[section].(map[string]any); ok {
		return v, nil
	}
	return map[string]any{}, nil
}

// SetSettings 以 body 取代全域設定的某個區段。於交易內依交易版 ProviderCatalog 驗證 schema 與合成後設定（含雙向 GEM-R1 與 fallback 來源），通過才存入。
func (p *Pipeline) SetSettings(ctx context.Context, section string, body map[string]any) (map[string]any, error) {
	if !slices.Contains(globalSections, section) {
		return nil, &NotImplementedError{What: "設定區段 " + section}
	}
	err := p.st.Tx(ctx, func(r *store.Repo) error {
		deps, err := p.txValidateDeps(ctx, r)
		if err != nil {
			return err
		}
		if fs := ValidateLayer(ctx, map[string]any{section: body}, KindGlobal, deps); len(fs) > 0 {
			return invalidFields(fs)
		}
		global, err := globalConfigIn(ctx, r)
		if err != nil {
			return err
		}
		global[section] = body
		eff, err := BuildEffective(global)
		if err != nil {
			return err
		}
		if cfs := ValidateComposedEffective(eff, deps); len(cfs) > 0 {
			return invalidFields(cfs)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		return r.SetSetting(ctx, settingKey(section), string(raw))
	})
	if err != nil {
		return nil, err
	}
	return p.GetSettings(ctx, section)
}
