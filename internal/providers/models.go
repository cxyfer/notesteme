package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/llm"
)

const (
	// ModelsCacheTTL 是記憶體模型清單快取的存活時間（5 分鐘）。
	ModelsCacheTTL = 5 * time.Minute
	// maxModelsBody 是上游模型清單回應的讀取上限（512 KiB）。
	maxModelsBody = 512 << 10
	// maxModels 是單一 provider 最多回傳的模型數上限。
	maxModels = 500
)

// ModelInfo 是上游 provider 回傳的可用模型資訊（不含敏感資訊）。
type ModelInfo struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

// ModelsResult 是 Catalog.Models 的回傳結果。
type ModelsResult struct {
	Provider string
	Kind     string
	Models   []ModelInfo
	Cached   bool
}

type modelsCacheKey struct {
	kind    string
	id      string
	keyHash [32]byte
}

type modelsCacheEntry struct {
	models    []ModelInfo
	fetchedAt time.Time
}

type modelsFormat int

const (
	formatOpenAI modelsFormat = iota
	formatAnthropic
	formatGemini
)

// Models 取得指定 provider 的可用模型清單（帶 5 分鐘短期快取，依 kind、id 與 API key 雜湊區分）。
// 沒有遠端模型端點的 provider（command ASR、supadata）回傳空的 models 陣列與 cached: false。
// 錯誤分類與 Test 相同：缺 key 或 401/403 為 needs_action；429/5xx/逾時/連線/netguard 擋下為 retryable，
// 訊息與 log 都不含 API key、請求網址與上游回應原文。
func (c *Catalog) Models(ctx context.Context, id, kind string) (ModelsResult, error) {
	in, ok := c.Get(id, kind)
	if !ok {
		return ModelsResult{}, ErrNotFound
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}

	req, format, hasRemote, err := c.modelsRequest(ctx, in)
	if err != nil {
		return ModelsResult{}, err
	}
	if !hasRemote {
		return ModelsResult{Provider: in.ID, Kind: in.Kind, Models: []ModelInfo{}, Cached: false}, nil
	}

	cacheKey := modelsCacheKey{kind: in.Kind, id: in.ID, keyHash: requestKeyHash(req)}
	if cached, ok := c.cachedModels(cacheKey, now()); ok {
		return ModelsResult{Provider: in.ID, Kind: in.Kind, Models: cached, Cached: true}, nil
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, err := c.doRequest(reqCtx, id, timeout, req, maxModelsBody)
	if err != nil {
		return ModelsResult{}, err
	}
	rawModels, err := parseModelsBody(id, format, body)
	if err != nil {
		return ModelsResult{}, err
	}
	models := normalizeModels(rawModels, c.deprecationsFor(in.ID))
	c.storeCachedModels(cacheKey, models, now())
	return ModelsResult{Provider: in.ID, Kind: in.Kind, Models: models, Cached: false}, nil
}

func (c *Catalog) modelsRequest(ctx context.Context, in Info) (*http.Request, modelsFormat, bool, error) {
	switch {
	case in.Kind == KindTranscript:
		return nil, formatOpenAI, false, nil
	case in.Kind == KindASR && in.DefinedIn == DefinedInConfigFile:
		switch c.ASR[in.ID].Type {
		case config.ASRTypeCommand:
			return nil, formatOpenAI, false, nil
		case config.ASRTypeMistral:
			var p Pinger
			if c.Mistral != nil {
				p = c.Mistral[in.ID]
			}
			req, err := pingerModelsRequest(ctx, in.ID, p, "ASR provider "+in.ID)
			return req, formatOpenAI, true, err
		case config.ASRTypeOpenAICompatible:
			var p Pinger
			if c.OpenAICompatible != nil {
				p = c.OpenAICompatible[in.ID]
			}
			req, err := pingerModelsRequest(ctx, in.ID, p, "ASR provider "+in.ID)
			return req, formatOpenAI, true, err
		default:
			return nil, formatOpenAI, false, nil
		}
	case in.Kind == KindLLM:
		cfg, _ := c.LLM.Provider(in.ID)
		req, err := c.LLM.ModelsRequest(ctx, in.ID)
		if err != nil {
			return nil, formatOpenAI, true, err
		}
		switch cfg.Type {
		case llm.TypeAnthropic:
			return req, formatAnthropic, true, nil
		case llm.TypeGemini:
			return req, formatGemini, true, nil
		default:
			return req, formatOpenAI, true, nil
		}
	case in.ID == IDGroq:
		req, err := pingerModelsRequest(ctx, in.ID, c.Groq, "Groq")
		return req, formatOpenAI, true, err
	case in.ID == IDWhisper1:
		req, err := pingerModelsRequest(ctx, in.ID, c.Whisper1, "OpenAI Whisper")
		return req, formatOpenAI, true, err
	default:
		return nil, formatOpenAI, false, nil
	}
}

func pingerModelsRequest(ctx context.Context, id string, p Pinger, name string) (*http.Request, error) {
	if p == nil {
		return nil, &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: id, Err: errclass.ErrNotConfigured,
			Message: fmt.Sprintf("%s 沒有設定 API key。", name), Actions: []string{ActionSetAPIKey},
		}
	}
	if ml, ok := p.(interface {
		ModelsRequest(context.Context) (*http.Request, error)
	}); ok {
		return ml.ModelsRequest(ctx)
	}
	return p.PingRequest(ctx)
}

func requestKeyHash(req *http.Request) [32]byte {
	var key string
	switch {
	case req.Header.Get("x-api-key") != "":
		key = req.Header.Get("x-api-key")
	case req.Header.Get(llm.GeminiKeyHeader) != "":
		key = req.Header.Get(llm.GeminiKeyHeader)
	case strings.HasPrefix(req.Header.Get("Authorization"), "Bearer "):
		key = strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	default:
		key = req.Header.Get("Authorization")
	}
	return sha256.Sum256([]byte(key))
}

func (c *Catalog) cachedModels(key modelsCacheKey, now time.Time) ([]ModelInfo, bool) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.modelsCache == nil {
		return nil, false
	}
	entry, ok := c.modelsCache[key]
	if !ok {
		return nil, false
	}
	elapsed := now.Sub(entry.fetchedAt)
	if elapsed < 0 || elapsed >= ModelsCacheTTL {
		delete(c.modelsCache, key)
		return nil, false
	}
	return slices.Clone(entry.models), true
}

func (c *Catalog) storeCachedModels(key modelsCacheKey, models []ModelInfo, now time.Time) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.modelsCache == nil {
		c.modelsCache = make(map[modelsCacheKey]modelsCacheEntry)
	}
	// 清掉同一個 (kind, id) 的舊金鑰快取與已過期項目，確保更換 key 後舊快取立即失效。
	for k, e := range c.modelsCache {
		elapsed := now.Sub(e.fetchedAt)
		if (k.kind == key.kind && k.id == key.id) || elapsed < 0 || elapsed >= ModelsCacheTTL {
			delete(c.modelsCache, k)
		}
	}
	c.modelsCache[key] = modelsCacheEntry{
		models:    slices.Clone(models),
		fetchedAt: now,
	}
}

func parseModelsBody(id string, format modelsFormat, body []byte) ([]ModelInfo, error) {
	invalidJSON := func() error {
		return &errclass.Error{
			Class: errclass.ClassRetryable, Source: id, Detail: "invalid json",
			Message: fmt.Sprintf("provider %s 回傳了無法解析的模型清單。", id),
		}
	}
	switch format {
	case formatAnthropic:
		var payload struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Data))
		for _, m := range payload.Data {
			out = append(out, ModelInfo{ID: m.ID, DisplayName: m.DisplayName})
		}
		return out, nil
	case formatGemini:
		var payload struct {
			Models []struct {
				Name        string `json:"name"`
				DisplayName string `json:"displayName"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Models))
		for _, m := range payload.Models {
			out = append(out, ModelInfo{
				ID:          strings.TrimPrefix(m.Name, "models/"),
				DisplayName: m.DisplayName,
			})
		}
		return out, nil
	default:
		var payload struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Data))
		for _, m := range payload.Data {
			out = append(out, ModelInfo{ID: m.ID})
		}
		return out, nil
	}
}

func normalizeModels(raw []ModelInfo, deps []Deprecation) []ModelInfo {
	deprecated := make(map[string]bool, len(deps))
	for _, d := range deps {
		if d.Model != "" {
			deprecated[d.Model] = true
		}
	}
	seen := make(map[string]int, len(raw))
	out := make([]ModelInfo, 0, len(raw))
	for _, m := range raw {
		id := sanitizeModelText(m.ID)
		if id == "" {
			continue
		}
		name := sanitizeModelText(m.DisplayName)
		if idx, exists := seen[id]; exists {
			if out[idx].DisplayName == "" && name != "" {
				out[idx].DisplayName = name
			}
			continue
		}
		seen[id] = len(out)
		out = append(out, ModelInfo{
			ID:          id,
			DisplayName: name,
			Deprecated:  deprecated[id],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	if len(out) > maxModels {
		out = out[:maxModels]
	}
	return out
}

func sanitizeModelText(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(cleaned)
}
