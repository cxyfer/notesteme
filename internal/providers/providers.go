// Package providers 是設定頁「服務與金鑰」的 provider 目錄與「測試連線」（SEC-R11、pages.md §12）。
//
// 目錄列出內建與設定檔定義的 provider：LLM（內建 anthropic、openai、gemini 與 llm.providers）、
// 語音轉錄（內建 groq 與 asr.providers，含 command）、字幕服務（內建 supadata）。
// 回傳的資訊只有識別資訊與停用公告，不含 API key、command 的參數與環境變數。
//
// 測試連線送一個帶認證、不產生費用的請求（列出模型或帳號資訊），走呼叫端提供的 netguard client、
// 不跟隨轉址、有逾時；command provider 只檢查指令存在且可以執行，不實際執行（SEC 待決問題）。
package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

// provider 的種類。
const (
	KindLLM        = "llm"
	KindASR        = "asr"
	KindTranscript = "transcript"
)

// provider 的定義來源。
const (
	DefinedInBuiltin    = "builtin"
	DefinedInConfigFile = "config_file"
	DefinedInDatabase   = "database"
)

// 內建的字幕來源與語音轉錄 provider id。
const (
	IDGroq     = "groq"
	IDWhisper1 = "whisper-1"
	IDSupadata = "supadata"
)

// TestTimeout 是一次測試連線的逾時。
const TestTimeout = 15 * time.Second

// maxDrain 是測試請求的回應最多讀取（並丟棄）的大小。
const maxDrain = 64 << 10

// 測試連線的動作。
const (
	ActionSetAPIKey   = llm.ActionSetAPIKey
	ActionEditConfig  = "修改設定檔"
	ActionCheckConfig = "檢查設定檔的 base_url"
)

// Deprecation 是一個模型的停用公告。
type Deprecation struct {
	// Model 是模型 ID。
	Model string `json:"model"`
	// After 是停止服務的日期（YYYY-MM-DD，provider 公告的日期）。
	After string `json:"after"`
	// Replacement 是 provider 建議的替代模型；沒有時省略。
	Replacement string `json:"replacement,omitempty"`
	// Message 是補充說明；沒有時省略。
	Message string `json:"message,omitempty"`
}

// Deprecations 是內建的模型停用公告，以 provider id 為 key。
//
// 只放能對照 provider 官方公告確認的資料，並在註解記下來源與查證日期；不要依記憶或第三方文章填入日期。
// 2026-12-04 查證：程式內建的模型（Groq 的 whisper-large-v3-turbo 與 OpenAI 的 whisper-1）目前都沒有官方停用公告，
// 所以維持為空陣列（SEC-config-secrets.md 第 116 行與 SEC-config-secrets.feature）。
var Deprecations = map[string][]Deprecation{}

// Info 是目錄中的一個 provider（read scope 唯讀資料面）。
type Info struct {
	ID        string
	Type      string
	Kind      string
	Editable  bool
	DefinedIn string
	// Testable 為 false 時不提供測試連線，原因在 UntestableReason。
	Testable         bool
	UntestableReason string
	Deprecations     []Deprecation
	// EnabledModels 非空時表示已限定模型範圍；空切片表示未限制。
	EnabledModels []ModelInfo
	ModelScoping  bool
}

// AdminInfo 是管理端明細（admin scope），含端點位址、限流、金鑰狀態與樂觀鎖版本。
type AdminInfo struct {
	Info
	BaseURL      string
	RPM          int
	TPM          int
	DefaultModel string
	HasAPIKey    bool
	APIKeyLast4  string
	HasEnvKey    bool
	Version      int64
	ScopeVersion int64
}

// CatalogKey 唯一識別目錄中的一個 (kind, id) 項目。
type CatalogKey struct {
	Kind string
	ID   string
}

// CatalogEntry 是統一快照中單一 provider 的完整目錄與執行輔助資料。
type CatalogEntry struct {
	Admin            AdminInfo
	EffectiveBaseURL string
	Pinger           Pinger
	ASRCommand       *config.ASRProvider
	// ResolvedKey 為該快照下已解析的生效金鑰，僅供 discover-models 沿用憑證與回顯掃描使用，永不外洩。
	ResolvedKey string
}

// CatalogSnapshot 是不可變的 provider 目錄快照，由外部協調器與 LLM／ASR 快照一同原子發布。
type CatalogSnapshot struct {
	Rev     int64
	Entries []CatalogEntry
	ByKey   map[CatalogKey]CatalogEntry
}

// Result 是成功的測試連線。
type Result struct {
	Latency time.Duration
	Message string
}

var (
	// ErrNotFound 表示目錄中沒有這個 provider（或指定的種類中沒有）。
	ErrNotFound = errors.New("找不到指定的 provider。")
	// ErrNotTestable 表示這個 provider 不提供測試連線（Info.UntestableReason）。
	ErrNotTestable = errors.New("這個 provider 不提供測試連線。")
	// ErrConfigFileOnly 表示目標為 command 類型，只能在設定檔定義或管理（SEC-R3）。
	ErrConfigFileOnly = errors.New("這個項目只能在設定檔中定義。")
	// ErrModelsUnsupported 表示該 provider 不支援模型探索或模型清單設定（例如 transcript）。
	ErrModelsUnsupported = errors.New("這個 provider 不支援模型清單設定。")
)

// LLM 是 LLM provider 的來源（*llm.Registry）。
type LLM interface {
	IDs() []string
	Provider(id string) (llm.ProviderConfig, bool)
	PingRequest(ctx context.Context, id string) (*http.Request, error)
	ModelsRequest(ctx context.Context, id string) (*http.Request, error)
}

// Pinger 組出內建字幕來源的測試請求（*groq.Client、*supadata.Client）。
type Pinger interface {
	PingRequest(ctx context.Context) (*http.Request, error)
}

// Catalog 是 provider 目錄。零值可用（只列出 asr.providers 以外的什麼都沒有）。
type Catalog struct {
	// LLM 是 LLM provider；LLMConfigured 是其中來自設定檔 llm.providers 的 id。
	LLM           LLM
	LLMConfigured map[string]bool
	// ASR 是設定檔 asr.providers（SEC-R3：command 只能在這裡定義）。
	ASR map[string]config.ASRProvider
	// Groq、Whisper1、Supadata 是內建的來源；nil 時測試回 needs_action（沒有設定 API key）。
	Groq     Pinger
	Whisper1 Pinger
	Supadata Pinger
	// Mistral 是設定檔 asr.providers 中 type 為 mistral 的來源（以 provider id 為 key）；nil 時測試回 needs_action。
	Mistral map[string]Pinger
	// OpenAICompatible 是設定檔 asr.providers 中 type 為 openai-compatible 的來源（以 provider id 為 key）；nil 時測試回 needs_action。
	OpenAICompatible map[string]Pinger
	// HTTP 是 netguard 的 client（ADR-0014）。nil 時 HTTP 類的測試是 permanent。
	HTTP *http.Client
	// Deprecations 是停用公告；nil 時用套件的 Deprecations。
	Deprecations map[string][]Deprecation
	// LookPath 找 command 的執行檔；nil 時用 exec.LookPath。
	LookPath func(string) (string, error)
	// Timeout 是測試連線的逾時；0 時用 TestTimeout。
	Timeout time.Duration
	// Now 量測延遲與模型快取過期時間；nil 時用 time.Now。
	Now func() time.Time
	// Snapshot 若非 nil，所有目錄查詢、測試連線與模型探索均由統一不可變快照讀取。
	Snapshot func() *CatalogSnapshot
	// AllowPrivate 是設定檔 network.allow_private，供 URL 靜態驗證比對明文 http:// 私有位址。
	AllowPrivate netguard.Allowlist

	modelsMu          sync.Mutex
	modelsGen         uint64
	modelsProviderGen map[modelsProviderKey]uint64
	modelsCache       map[modelsCacheKey]modelsCacheEntry

	discoverOnce sync.Once
	discoverSem  chan struct{}
}

func (c *Catalog) currentSnapshot() *CatalogSnapshot {
	if c == nil || c.Snapshot == nil {
		return nil
	}
	return c.Snapshot()
}

// List 依 id、再依種類（kindOrder）排序列出所有 provider。
func (c *Catalog) List() []Info {
	if snap := c.currentSnapshot(); snap != nil {
		out := make([]Info, 0, len(snap.Entries))
		for _, e := range snap.Entries {
			out = append(out, cloneInfo(e.Admin.Info))
		}
		return out
	}
	var out []Info
	for _, k := range kindOrder {
		out = append(out, c.listKind(k)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return slices.Index(kindOrder, out[i].Kind) < slices.Index(kindOrder, out[j].Kind)
	})
	return out
}

// ListAdmin 回傳管理端明細（含 DB provider 的端點、限流、金鑰狀態與版本）。
func (c *Catalog) ListAdmin() []AdminInfo {
	if snap := c.currentSnapshot(); snap != nil {
		out := make([]AdminInfo, 0, len(snap.Entries))
		for _, e := range snap.Entries {
			a := e.Admin
			a.Info = cloneInfo(a.Info)
			out = append(out, a)
		}
		return out
	}
	list := c.List()
	out := make([]AdminInfo, 0, len(list))
	for _, in := range list {
		out = append(out, AdminInfo{Info: in})
	}
	return out
}

// GetAdmin 回傳指定 id（與選填 kind）的管理端明細。
func (c *Catalog) GetAdmin(id, kind string) (AdminInfo, bool) {
	if entry, ok := c.getSnapshotEntry(id, kind); ok {
		a := entry.Admin
		a.Info = cloneInfo(a.Info)
		return a, true
	}
	if c.currentSnapshot() != nil {
		return AdminInfo{}, false
	}
	in, ok := c.Get(id, kind)
	if !ok {
		return AdminInfo{}, false
	}
	return AdminInfo{Info: in}, true
}

func (c *Catalog) getSnapshotEntry(id, kind string) (CatalogEntry, bool) {
	snap := c.currentSnapshot()
	if snap == nil {
		return CatalogEntry{}, false
	}
	if kind != "" {
		e, ok := snap.ByKey[CatalogKey{Kind: kind, ID: id}]
		return e, ok
	}
	for _, k := range kindOrder {
		if e, ok := snap.ByKey[CatalogKey{Kind: k, ID: id}]; ok {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

func cloneInfo(in Info) Info {
	in.Deprecations = append([]Deprecation{}, in.Deprecations...)
	if len(in.EnabledModels) > 0 {
		in.EnabledModels = slices.Clone(in.EnabledModels)
	} else {
		in.EnabledModels = []ModelInfo{}
	}
	return in
}

// kindOrder 是同一個 id 出現在多個種類時，單一 id 的查詢順序：asr.providers 先（維持 GET /api/providers/{id} 原本的行為）、
// 其次 LLM、最後字幕服務（SEC 待決問題）。
var kindOrder = []string{KindASR, KindLLM, KindTranscript}

// KindOrder 回傳目錄查詢與排序使用的種類優先序複本。
func KindOrder() []string { return slices.Clone(kindOrder) }

func (c *Catalog) listKind(kind string) []Info {
	var out []Info
	switch kind {
	case KindLLM:
		if c.LLM == nil {
			return nil
		}
		for _, id := range c.LLM.IDs() {
			p, _ := c.LLM.Provider(id)
			def := DefinedInBuiltin
			if c.LLMConfigured[id] {
				def = DefinedInConfigFile
			}
			out = append(out, c.info(Info{ID: id, Type: p.Type, Kind: KindLLM, DefinedIn: def, Testable: true}))
		}
	case KindASR:
		if _, shadowed := c.ASR[IDGroq]; !shadowed {
			out = append(out, c.info(Info{ID: IDGroq, Type: IDGroq, Kind: KindASR, DefinedIn: DefinedInBuiltin, Testable: true}))
		}
		if _, shadowed := c.ASR[IDWhisper1]; !shadowed {
			out = append(out, c.info(Info{ID: IDWhisper1, Type: config.ASRTypeOpenAICompatible, Kind: KindASR, DefinedIn: DefinedInBuiltin, Testable: true}))
		}
		for id, p := range c.ASR {
			in := Info{ID: id, Type: p.Type, Kind: KindASR, DefinedIn: DefinedInConfigFile, Testable: true}
			if p.Type != config.ASRTypeCommand && p.Type != config.ASRTypeMistral && p.Type != config.ASRTypeOpenAICompatible {
				in.Testable = false
				in.UntestableReason = "這種 provider 還沒有接上處理流程，無法測試連線。"
			}
			out = append(out, c.info(in))
		}
	case KindTranscript:
		out = append(out, c.info(Info{ID: IDSupadata, Type: IDSupadata, Kind: KindTranscript, DefinedIn: DefinedInBuiltin, Testable: true}))
	}
	return out
}

func (c *Catalog) deprecationsFor(id string) []Deprecation {
	deps := c.Deprecations
	if deps == nil {
		deps = Deprecations
	}
	return deps[id]
}

func (c *Catalog) info(in Info) Info {
	in.Deprecations = append([]Deprecation{}, c.deprecationsFor(in.ID)...)
	if in.EnabledModels == nil {
		in.EnabledModels = []ModelInfo{}
	}
	return in
}

// Get 回傳 id 的 provider；kind 為空時依 kindOrder 取第一個。
func (c *Catalog) Get(id, kind string) (Info, bool) {
	if snap := c.currentSnapshot(); snap != nil {
		if e, ok := c.getSnapshotEntry(id, kind); ok {
			return cloneInfo(e.Admin.Info), true
		}
		return Info{}, false
	}
	kinds := kindOrder
	if kind != "" {
		kinds = []string{kind}
	}
	for _, k := range kinds {
		for _, in := range c.listKind(k) {
			if in.ID == id {
				return in, true
			}
		}
	}
	return Info{}, false
}

// Test 測試 provider 的連線。錯誤：
//   - ErrNotFound、ErrNotTestable。
//   - *errclass.Error：needs_action（沒有 API key、key 被拒絕、找不到 command 的指令）帶 Message 與 Actions；
//     retryable（provider 失敗、逾時、連線失敗、被 netguard 擋下）帶 Message。
//
// 訊息不含 API key、請求網址與 provider 回應的內容。
func (c *Catalog) Test(ctx context.Context, id, kind string) (Result, error) {
	var in Info
	var snapEntry *CatalogEntry
	if c.currentSnapshot() != nil {
		e, ok := c.getSnapshotEntry(id, kind)
		if !ok {
			return Result{}, ErrNotFound
		}
		in = cloneInfo(e.Admin.Info)
		snapEntry = &e
	} else {
		var ok bool
		in, ok = c.Get(id, kind)
		if !ok {
			return Result{}, ErrNotFound
		}
	}
	if !in.Testable {
		return Result{}, ErrNotTestable
	}
	now := c.Now
	if now == nil {
		now = (clock.Real{}).Now
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := now()
	var err error
	if snapEntry != nil {
		switch {
		case snapEntry.ASRCommand != nil:
			err = c.testCommand(id, *snapEntry.ASRCommand)
			if err == nil {
				return Result{Latency: now().Sub(start), Message: "找到指令且可以執行；沒有實際執行。"}, nil
			}
			return Result{}, err
		case in.Kind == KindLLM:
			if snapEntry.ResolvedKey == "" {
				err = &errclass.Error{
					Class: errclass.ClassNeedsAction, Source: "llm:" + id, Detail: "沒有 API key",
					Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", id), Actions: []string{ActionSetAPIKey},
					Err: errclass.ErrNotConfigured,
				}
			} else {
				var req *http.Request
				req, err = llm.BuildModelsRequest(ctx, id, in.Type, snapEntry.EffectiveBaseURL, snapEntry.ResolvedKey, 1)
				if err == nil {
					err = c.do(ctx, id, timeout, req)
				}
			}
		case in.ID == IDGroq && in.DefinedIn == DefinedInBuiltin:
			err = c.ping(ctx, id, timeout, snapEntry.Pinger, "Groq")
		case in.ID == IDWhisper1 && in.DefinedIn == DefinedInBuiltin:
			err = c.ping(ctx, id, timeout, snapEntry.Pinger, "OpenAI Whisper")
		case in.ID == IDSupadata && in.DefinedIn == DefinedInBuiltin:
			err = c.ping(ctx, id, timeout, snapEntry.Pinger, "Supadata")
		case in.Kind == KindASR:
			err = c.ping(ctx, id, timeout, snapEntry.Pinger, "ASR provider "+id)
		default:
			return Result{}, ErrNotTestable
		}
	} else {
		switch {
		case in.Kind == KindASR && in.DefinedIn == DefinedInConfigFile:
			switch c.ASR[id].Type {
			case config.ASRTypeCommand:
				err = c.testCommand(id, c.ASR[id])
				if err == nil {
					return Result{Latency: now().Sub(start), Message: "找到指令且可以執行；沒有實際執行。"}, nil
				}
				return Result{}, err
			case config.ASRTypeMistral:
				var p Pinger
				if c.Mistral != nil {
					p = c.Mistral[id]
				}
				err = c.ping(ctx, id, timeout, p, "ASR provider "+id)
			case config.ASRTypeOpenAICompatible:
				var p Pinger
				if c.OpenAICompatible != nil {
					p = c.OpenAICompatible[id]
				}
				err = c.ping(ctx, id, timeout, p, "ASR provider "+id)
			default:
				return Result{}, ErrNotTestable
			}
		case in.Kind == KindLLM:
			var req *http.Request
			req, err = c.LLM.PingRequest(ctx, id)
			if err == nil {
				err = c.do(ctx, id, timeout, req)
			}
		case in.ID == IDGroq:
			err = c.ping(ctx, id, timeout, c.Groq, "Groq")
		case in.ID == IDWhisper1:
			err = c.ping(ctx, id, timeout, c.Whisper1, "OpenAI Whisper")
		case in.ID == IDSupadata:
			err = c.ping(ctx, id, timeout, c.Supadata, "Supadata")
		default:
			return Result{}, ErrNotTestable
		}
	}
	if err != nil {
		var ce *errclass.Error
		if errors.As(err, &ce) && ce.Class == errclass.ClassNeedsAction {
			c.evictModels(in.Kind, in.ID)
		}
		return Result{}, err
	}
	return Result{Latency: now().Sub(start), Message: "連線成功。"}, nil
}

func (c *Catalog) ping(ctx context.Context, id string, timeout time.Duration, p Pinger, name string) error {
	if p == nil {
		return &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: id, Err: errclass.ErrNotConfigured,
			Message: fmt.Sprintf("%s 沒有設定 API key。", name), Actions: []string{ActionSetAPIKey},
		}
	}
	req, err := p.PingRequest(ctx)
	if err != nil {
		return err
	}
	return c.do(ctx, id, timeout, req)
}

// do 送出測試請求並依狀態碼分類。不跟隨轉址（標頭帶有 API key），回應只讀取有限的大小並丟棄。
func (c *Catalog) do(ctx context.Context, id string, timeout time.Duration, req *http.Request) error {
	_, err := c.doRequest(ctx, id, timeout, req, 0)
	return err
}

// doRequest 送出 provider 請求（經 netguard client、不跟隨轉址），依狀態碼與連線錯誤做一致的遮蔽分類。
// maxBody <= 0 時丟棄回應（最多讀 maxDrain）；maxBody > 0 時在 2xx 下讀取最多 maxBody 位元組，超過回 retryable。
func (c *Catalog) doRequest(ctx context.Context, id string, timeout time.Duration, req *http.Request, maxBody int64) ([]byte, error) {
	if c.HTTP == nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Message: "沒有可用的對外連線。"}
	}
	hc := *c.HTTP
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		return nil, c.classifyTransportErr(ctx, id, timeout, err)
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if code < 200 || code >= 300 {
		var errBody []byte
		if code == http.StatusBadRequest {
			errBody, _ = io.ReadAll(io.LimitReader(resp.Body, maxDrain))
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain))
		}
		switch {
		case code == http.StatusUnauthorized || code == http.StatusForbidden ||
			(code == http.StatusBadRequest && bytes.Contains(errBody, []byte("API_KEY_INVALID"))):
			return nil, &errclass.Error{
				Class: errclass.ClassNeedsAction, Source: id, Detail: fmt.Sprintf("HTTP %d", code),
				Message: fmt.Sprintf("provider %s 拒絕了 API key（HTTP %d）。", id, code), Actions: []string{ActionSetAPIKey},
			}
		case code == http.StatusTooManyRequests || code >= 500:
			return nil, &errclass.Error{
				Class: errclass.ClassRetryable, Source: id, Detail: fmt.Sprintf("HTTP %d", code),
				Message: fmt.Sprintf("provider %s 暫時無法使用（HTTP %d），請稍後再試。", id, code),
			}
		default:
			return nil, &errclass.Error{
				Class: errclass.ClassRetryable, Source: id, Detail: fmt.Sprintf("HTTP %d", code),
				Message: fmt.Sprintf("provider %s 拒絕了測試請求（HTTP %d），請確認設定檔的 base_url。", id, code),
			}
		}
	}
	if maxBody <= 0 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain))
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, c.classifyTransportErr(ctx, id, timeout, err)
	}
	if int64(len(body)) > maxBody {
		return nil, &errclass.Error{
			Class: errclass.ClassRetryable, Source: id, Detail: "response too large",
			Message: "回應超過大小上限。",
		}
	}
	return body, nil
}

func (c *Catalog) classifyTransportErr(ctx context.Context, id string, timeout time.Duration, err error) error {
	e := &errclass.Error{Class: errclass.ClassRetryable, Source: id, Err: err}
	switch {
	case errors.Is(err, netguard.ErrBlockedAddress) || errors.Is(err, netguard.ErrUnsupportedScheme):
		e.Message = fmt.Sprintf("連到 provider %s 的請求被對外連線的保護擋下：目的位址不在允許的範圍內。", id)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		e.Message = fmt.Sprintf("provider %s 在 %d 秒內沒有回應。", id, int(math.Ceil(timeout.Seconds())))
	default:
		e.Message = fmt.Sprintf("無法連線到 provider %s。", id)
	}
	return e
}

// testCommand 只檢查 command 的第一個元素是存在且可以執行的檔案，不執行它（SEC 待決問題）。
// 訊息不含指令與路徑：設定檔的內容可能有敏感資訊。
func (c *Catalog) testCommand(id string, p config.ASRProvider) error {
	notFound := &errclass.Error{
		Class: errclass.ClassNeedsAction, Source: id, Err: errclass.ErrNotConfigured,
		Message: fmt.Sprintf("找不到 command provider %s 的指令，或沒有執行權限。", id), Actions: []string{ActionEditConfig},
	}
	if len(p.Command) == 0 || strings.TrimSpace(p.Command[0]) == "" || strings.Contains(p.Command[0], "{") {
		return notFound
	}
	bin := p.Command[0]
	if strings.ContainsRune(bin, os.PathSeparator) || strings.Contains(bin, "/") {
		st, err := os.Stat(bin)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
			return notFound
		}
		return nil
	}
	look := c.LookPath
	if look == nil {
		look = toolexec.SystemLookPath
	}
	if _, err := look(bin); err != nil {
		return notFound
	}
	return nil
}
