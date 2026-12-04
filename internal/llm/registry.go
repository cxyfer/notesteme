package llm

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/errclass"
)

// ProviderConfig 是一個 LLM provider 的設定（設定檔 llm.providers.<id> 或 DB api_providers，LLM 規格的介面）。
type ProviderConfig struct {
	ID      string
	Type    string // TypeAnthropic、TypeOpenAI 或 TypeGemini
	BaseURL string
	Limits  Limits
	// LimitKey 是該版本在 Limiter 中使用的限流鍵（例如 "<id>@<configRev>"）；空字串時退回 ID。
	LimitKey string
	// DrainingBatch 為 true 表示此 DB provider 已被設定檔同名遮蔽，僅為消化既有開放中 Batch 暫留，不得再提交新 Batch。
	DrainingBatch bool
}

// EffectiveLimitKey 回傳限流器應使用的鍵值（版本化 LimitKey 優先，未設定時為 ID）。
func (c ProviderConfig) EffectiveLimitKey() string {
	if c.LimitKey != "" {
		return c.LimitKey
	}
	return c.ID
}

// ProviderVersion 識別單一 LLM provider 在快照當下的來源與單調版本，供 Batch 提交前在交易內核對。
type ProviderVersion struct {
	DefinedIn string // "builtin"、"config_file"、"database"
	Revision  int64  // database 為 api_providers.version；builtin/config_file 為 service key 單調版本
}

// RuntimeEntry 是統一不可變快照中單一 LLM provider 的執行期綁定項目。
type RuntimeEntry struct {
	Config    ProviderConfig
	DefinedIn string
	ConfigRev int64
	CredRev   int64
	APIKey    string
	Client    *HTTPClient
	HasEnvKey bool
}

// RuntimeSnapshot 是不可變的 LLM provider 執行期快照，由外部協調器透過單一 atomic.Pointer 發布。
type RuntimeSnapshot struct {
	Rev     int64
	Entries map[string]RuntimeEntry
}

// ProviderIDPattern 是 provider id 允許的字元：id 會變成環境變數名稱的一部分。
var ProviderIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Builtin 回傳內建的 provider：anthropic、openai（L6），以及 M3 的 gemini（GEM-R1，只用於 stages.note.engine: gemini）。
func Builtin() map[string]ProviderConfig {
	return map[string]ProviderConfig{
		"anthropic": {ID: "anthropic", Type: TypeAnthropic, BaseURL: DefaultAnthropicBaseURL},
		"openai":    {ID: "openai", Type: TypeOpenAI, BaseURL: DefaultOpenAIBaseURL},
		"gemini":    {ID: "gemini", Type: TypeGemini, BaseURL: DefaultGeminiBaseURL},
	}
}

// KeyEnvVar 回傳 provider 的 API key 環境變數（L6）：NOTESTEME_<ID 大寫，- 換成 _>_API_KEY。
func KeyEnvVar(id string) string {
	return "NOTESTEME_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_API_KEY"
}

// Registry 是可用的 LLM provider：內建的加上設定檔的（同名時設定檔的取代內建的），以及 API key 的來源與限流。
type Registry struct {
	providers map[string]ProviderConfig

	// HTTP 是對外連線用的 client，必須是 netguard 的（ADR-0014）。
	HTTP *http.Client
	// Env 是程序的環境變數；API key 先看環境變數（SEC-R1）。
	Env map[string]string
	// StoredKey 讀取資料庫加密存放的 API key（PUT /api/settings/services，SEC-R4）；每次呼叫時才讀，存完即生效。可以是 nil。
	StoredKey func(ctx context.Context, id string) (string, bool, error)
	// Clock 給 Retry-After 的日期格式與限流用。
	Clock clock.Clock
	// Limiter 是程序內共用的限流。
	Limiter *Limiter
	// NewClient 讓單元測試替換 provider 的 client；nil 時用 HTTPClient。
	NewClient func(cfg ProviderConfig, key string) Client
	// Snapshot 若非 nil，所有查詢與請求改由統一不可變快照無鎖讀取。
	Snapshot func() *RuntimeSnapshot

	// shared 是第一次 Client 時由 HTTP 建立的 LLM 用 client（NewHTTP）：所有 provider、所有 chunk 共用一個連線池。
	httpOnce sync.Once
	shared   *http.Client
	// sharedGemini 同 shared，但等待回應標頭的逾時是 GeminiRequestTimeout（GEM-R4）。
	sharedGemini *http.Client
	// clients 依 provider 快取 HTTPClient；API key 改變時換新的。
	mu      sync.Mutex
	clients map[string]*HTTPClient
}

// NewRegistry 建立 Registry；configured 是設定檔的 provider（可以是 nil）。
func NewRegistry(configured map[string]ProviderConfig, clk clock.Clock) *Registry {
	if clk == nil {
		clk = clock.Real{}
	}
	all := Builtin()
	for id, c := range configured {
		c.ID = id
		if c.BaseURL == "" {
			if b, ok := all[id]; ok && b.Type == c.Type {
				c.BaseURL = b.BaseURL
			} else if c.Type == TypeAnthropic {
				c.BaseURL = DefaultAnthropicBaseURL
			} else if c.Type == TypeGemini {
				c.BaseURL = DefaultGeminiBaseURL
			} else {
				c.BaseURL = DefaultOpenAIBaseURL
			}
		}
		all[id] = c
	}
	return &Registry{providers: all, Clock: clk, Limiter: NewLimiter(clk)}
}

func (r *Registry) currentSnapshot() *RuntimeSnapshot {
	if r == nil || r.Snapshot == nil {
		return nil
	}
	return r.Snapshot()
}

// HasLLMProvider 回報 provider 是否存在（pipeline.ProviderCatalog，PRF-R4）。
func (r *Registry) HasLLMProvider(id string) bool {
	if snap := r.currentSnapshot(); snap != nil {
		_, ok := snap.Entries[id]
		return ok
	}
	_, ok := r.providers[id]
	return ok
}

// LLMProviderType 回傳 provider 的 type（pipeline.ProviderTypes，GEM-R1）。
func (r *Registry) LLMProviderType(id string) (string, bool) {
	if snap := r.currentSnapshot(); snap != nil {
		e, ok := snap.Entries[id]
		return e.Config.Type, ok
	}
	c, ok := r.providers[id]
	return c.Type, ok
}

// IDs 依字母順序列出 provider id。
func (r *Registry) IDs() []string {
	if snap := r.currentSnapshot(); snap != nil {
		ids := make([]string, 0, len(snap.Entries))
		for id := range snap.Entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids
	}
	ids := make([]string, 0, len(r.providers))
	for id := range r.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Provider 回傳 provider 的設定。
func (r *Registry) Provider(id string) (ProviderConfig, bool) {
	if snap := r.currentSnapshot(); snap != nil {
		e, ok := snap.Entries[id]
		return e.Config, ok
	}
	c, ok := r.providers[id]
	return c, ok
}

// Client 回傳 provider 的 client。每次呼叫都重新讀取 API key（或單次讀取統一快照）。
// provider 不存在時是 permanent；沒有 API key 時是 needs_action，動作「設定 API key」（LLM-R12）。
func (r *Registry) Client(ctx context.Context, id string) (Client, error) {
	c, _, _, release, err := r.ClientWithConfigAndVersion(ctx, id)
	if err != nil {
		return nil, err
	}
	release()
	return c, nil
}

// ClientWithConfig 單次原子讀取統一快照，回傳一致版本的 Client、ProviderConfig（含版本化 LimitKey）與限流租約 release。
// 呼叫端必須在請求（含驗證重試）結束後 defer release()。
func (r *Registry) ClientWithConfig(ctx context.Context, id string) (Client, ProviderConfig, func(), error) {
	c, cfg, _, release, err := r.ClientWithConfigAndVersion(ctx, id)
	return c, cfg, release, err
}

// ClientWithConfigAndVersion 同 ClientWithConfig，另外回傳快照當下的 ProviderVersion（供 Batch 交易內核對）。
func (r *Registry) ClientWithConfigAndVersion(ctx context.Context, id string) (Client, ProviderConfig, ProviderVersion, func(), error) {
	for {
		snap := r.currentSnapshot()
		if snap == nil {
			break
		}
		entry, ok := snap.Entries[id]
		if !ok {
			return nil, ProviderConfig{}, ProviderVersion{}, func() {}, &errclass.Error{
				Class: errclass.ClassPermanent, Source: "llm", Detail: "找不到 LLM provider " + id,
				Message: fmt.Sprintf("找不到 LLM provider「%s」。", id),
			}
		}
		if entry.APIKey == "" {
			return nil, ProviderConfig{}, ProviderVersion{}, func() {}, &errclass.Error{
				Class: errclass.ClassNeedsAction, Source: "llm:" + id, Detail: "沒有 API key（" + KeyEnvVar(id) + "）",
				Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", id), Actions: []string{ActionSetAPIKey},
				Err: errclass.ErrNotConfigured,
			}
		}
		limitKey := entry.Config.EffectiveLimitKey()
		release := r.Limiter.Acquire(limitKey)
		// 確認快照未在讀取與 Acquire 之間切換並觸發退場回收，避免晚到的請求在舊 key 上重建幽靈桶。
		if cur := r.currentSnapshot(); cur != snap {
			release()
			if cur == nil || cur.Entries[id].Config.EffectiveLimitKey() != limitKey {
				r.Limiter.DeleteKey(limitKey)
			}
			continue
		}
		var client Client
		if r.NewClient != nil {
			client = r.NewClient(entry.Config, entry.APIKey)
		} else if entry.Client != nil {
			client = entry.Client
		} else {
			client = r.newHTTPClient(entry.Config, entry.APIKey)
		}
		ver := ProviderVersion{DefinedIn: entry.DefinedIn, Revision: entry.CredRev}
		return client, entry.Config, ver, release, nil
	}
	cfg, ok := r.providers[id]
	if !ok {
		return nil, ProviderConfig{}, ProviderVersion{}, func() {}, &errclass.Error{
			Class: errclass.ClassPermanent, Source: "llm", Detail: "找不到 LLM provider " + id,
			Message: fmt.Sprintf("找不到 LLM provider「%s」。", id),
		}
	}
	key, err := r.apiKey(ctx, id)
	if err != nil {
		return nil, ProviderConfig{}, ProviderVersion{}, func() {}, err
	}
	var client Client
	if r.NewClient != nil {
		client = r.NewClient(cfg, key)
	} else {
		client = r.httpClient(cfg, key)
	}
	release := r.Limiter.Acquire(cfg.EffectiveLimitKey())
	return client, cfg, ProviderVersion{DefinedIn: "builtin", Revision: 0}, release, nil
}

// apiKey 讀取 provider 的 API key：環境變數優先，其次是資料庫。沒有 key 時是 needs_action，動作「設定 API key」（LLM-R12）。
func (r *Registry) apiKey(ctx context.Context, id string) (string, error) {
	key := strings.TrimSpace(r.Env[KeyEnvVar(id)])
	if key == "" && r.StoredKey != nil {
		k, ok, err := r.StoredKey(ctx, id)
		if err != nil {
			return "", err
		}
		if ok {
			key = strings.TrimSpace(k)
		}
	}
	if key == "" {
		return "", &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: "llm:" + id, Detail: "沒有 API key（" + KeyEnvVar(id) + "）",
			Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", id), Actions: []string{ActionSetAPIKey},
			Err: errclass.ErrNotConfigured,
		}
	}
	return key, nil
}

// PingRequest 組出測試連線用的請求（設定頁的「測試連線」，SEC-R11）：列出模型的 GET 請求，
// 帶認證但不產生費用（anthropic：GET /v1/models?limit=1；openai 相容：GET <base>/models；gemini：GET /v1beta/models?pageSize=1）。
// provider 不存在時是 permanent，沒有 API key 時與 Client 相同是 needs_action。請求還沒送出；呼叫端負責逾時與 netguard。
func (r *Registry) PingRequest(ctx context.Context, id string) (*http.Request, error) {
	return r.listModelsRequest(ctx, id, 1)
}

// ModelsRequest 組出取得可用模型清單的請求（anthropic：GET /v1/models?limit=100；
// openai 相容：GET <base>/models；gemini：GET /v1beta/models?pageSize=100）。
// provider 不存在時是 permanent，沒有 API key 時與 Client 相同是 needs_action。
func (r *Registry) ModelsRequest(ctx context.Context, id string) (*http.Request, error) {
	return r.listModelsRequest(ctx, id, 100)
}

func (r *Registry) listModelsRequest(ctx context.Context, id string, limit int) (*http.Request, error) {
	var cfg ProviderConfig
	var key string
	if snap := r.currentSnapshot(); snap != nil {
		entry, ok := snap.Entries[id]
		if !ok {
			return nil, &errclass.Error{
				Class: errclass.ClassPermanent, Source: "llm", Detail: "找不到 LLM provider " + id,
				Message: fmt.Sprintf("找不到 LLM provider「%s」。", id),
			}
		}
		if entry.APIKey == "" {
			return nil, &errclass.Error{
				Class: errclass.ClassNeedsAction, Source: "llm:" + id, Detail: "沒有 API key（" + KeyEnvVar(id) + "）",
				Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", id), Actions: []string{ActionSetAPIKey},
				Err: errclass.ErrNotConfigured,
			}
		}
		cfg, key = entry.Config, entry.APIKey
	} else {
		var ok bool
		cfg, ok = r.providers[id]
		if !ok {
			return nil, &errclass.Error{
				Class: errclass.ClassPermanent, Source: "llm", Detail: "找不到 LLM provider " + id,
				Message: fmt.Sprintf("找不到 LLM provider「%s」。", id),
			}
		}
		var err error
		key, err = r.apiKey(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	return BuildModelsRequest(ctx, cfg.ID, cfg.Type, cfg.BaseURL, key, limit)
}

// BuildModelsRequest 組出指定協定與位址的模型清單 GET 請求（不含連線與轉址控制）。
func BuildModelsRequest(ctx context.Context, id, typ, baseURL, key string, limit int) (*http.Request, error) {
	base := strings.TrimRight(baseURL, "/")
	var url string
	switch typ {
	case TypeAnthropic:
		url = fmt.Sprintf("%s/v1/models?limit=%d", base, limit)
	case TypeGemini:
		url = fmt.Sprintf("%s/v1beta/models?pageSize=%d", base, limit)
	default:
		url = base + "/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: "llm:" + id, Detail: "組出請求失敗", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	switch typ {
	case TypeAnthropic:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", AnthropicVersion)
	case TypeGemini:
		req.Header.Set(GeminiKeyHeader, key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req, nil
}

// NewHTTPClientForConfig 建立共用 Registry 連線池的 HTTPClient，供快照建構器預先綁定於不可變快照。
func (r *Registry) NewHTTPClientForConfig(cfg ProviderConfig, key string) *HTTPClient {
	return r.newHTTPClient(cfg, key)
}

func (r *Registry) newHTTPClient(cfg ProviderConfig, key string) *HTTPClient {
	r.httpOnce.Do(func() {
		r.shared = NewHTTP(r.HTTP)
		r.sharedGemini = newHTTPWithTimeout(r.HTTP, GeminiRequestTimeout)
	})
	hc := r.shared
	if cfg.Type == TypeGemini {
		hc = r.sharedGemini
	}
	return &HTTPClient{ID: cfg.ID, Type: cfg.Type, BaseURL: cfg.BaseURL, APIKey: key, HTTP: hc, Now: r.Clock.Now}
}

// httpClient 回傳 provider 的 HTTPClient：設定與 key 都沒變時重用，連線池一律共用 shared。
func (r *Registry) httpClient(cfg ProviderConfig, key string) *HTTPClient {
	r.httpOnce.Do(func() {
		r.shared = NewHTTP(r.HTTP)
		r.sharedGemini = newHTTPWithTimeout(r.HTTP, GeminiRequestTimeout)
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[cfg.ID]; ok && c.APIKey == key && c.Type == cfg.Type && c.BaseURL == cfg.BaseURL {
		return c
	}
	if r.clients == nil {
		r.clients = map[string]*HTTPClient{}
	}
	c := r.newHTTPClient(cfg, key)
	r.clients[cfg.ID] = c
	return c
}
