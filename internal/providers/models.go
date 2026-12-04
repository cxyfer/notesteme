package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	// maxModelsBody 是上游模型清單回應的讀取上限（2 MiB，容納 OpenRouter 等未分頁的完整回應）。
	maxModelsBody = 2 << 20
	// maxModels 是單一 provider 最多回傳的模型數上限。
	maxModels = 500
	// maxModelPages 是分頁查詢上游模型清單的頁數上限（每頁 100 筆，最多 5 頁）。
	maxModelPages = 5
)

// ModelInfo 是上游 provider 回傳的可用模型資訊（不含敏感資訊）。
type ModelInfo struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

// ModelsResult 是 Catalog.Models 的回傳結果。
type ModelsResult struct {
	Provider     string
	ProviderType string
	Kind         string
	Models       []ModelInfo
	Cached       bool
}

type modelsProviderKey struct {
	kind string
	id   string
}

type modelsGenSnapshot struct {
	global uint64
	byKey  uint64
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
	formatMistral
)

func (c *Catalog) ensureProviderGenLocked(pk modelsProviderKey) {
	if c.modelsProviderGen == nil {
		c.modelsProviderGen = make(map[modelsProviderKey]uint64)
	}
	c.modelsProviderGen[pk]++
}

// InvalidateModels 清除指定 provider（id 為空時為全部）的記憶體模型清單快取。
func (c *Catalog) InvalidateModels(id string) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if id == "" {
		c.modelsGen++
		clear(c.modelsCache)
		return
	}
	for _, k := range kindOrder {
		c.ensureProviderGenLocked(modelsProviderKey{kind: k, id: id})
	}
	for k := range c.modelsCache {
		if k.id == id {
			delete(c.modelsCache, k)
		}
	}
}

func (c *Catalog) currentModelsGen(kind, id string) modelsGenSnapshot {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	return modelsGenSnapshot{
		global: c.modelsGen,
		byKey:  c.modelsProviderGen[modelsProviderKey{kind: kind, id: id}],
	}
}

func (c *Catalog) evictModels(kind, id string) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	c.ensureProviderGenLocked(modelsProviderKey{kind: kind, id: id})
	for k := range c.modelsCache {
		if k.kind == kind && k.id == id {
			delete(c.modelsCache, k)
		}
	}
}

func (c *Catalog) evictModelsIfGen(snap modelsGenSnapshot, kind, id string) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	pk := modelsProviderKey{kind: kind, id: id}
	if c.modelsGen != snap.global || c.modelsProviderGen[pk] != snap.byKey {
		return
	}
	c.ensureProviderGenLocked(pk)
	for k := range c.modelsCache {
		if k.kind == kind && k.id == id {
			delete(c.modelsCache, k)
		}
	}
}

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

	// 在讀取金鑰前先取得世代快照，避免讀取與使快取失效交錯時把舊金鑰的結果寫回快取。
	snap := c.currentModelsGen(in.Kind, in.ID)
	req, format, hasRemote, err := c.modelsRequest(ctx, in)
	if err != nil {
		c.evictModelsIfGen(snap, in.Kind, in.ID)
		return ModelsResult{}, err
	}
	if !hasRemote {
		return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: []ModelInfo{}, Cached: false}, nil
	}

	cacheKey := modelsCacheKey{kind: in.Kind, id: in.ID, keyHash: requestKeyHash(req)}
	if cached, ok := c.cachedModels(snap, cacheKey, now()); ok {
		return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: cached, Cached: true}, nil
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawModels, err := c.fetchModelsPages(reqCtx, id, timeout, req, format)
	if err != nil {
		var ce *errclass.Error
		if errors.As(err, &ce) && ce.Class == errclass.ClassNeedsAction {
			c.evictModelsIfGen(snap, in.Kind, in.ID)
		}
		return ModelsResult{}, err
	}
	models := normalizeModels(rawModels, in, format, c.deprecationsFor(in.ID))
	c.storeCachedModels(snap, cacheKey, models, now())
	return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: models, Cached: false}, nil
}

func (c *Catalog) fetchModelsPages(ctx context.Context, id string, timeout time.Duration, req *http.Request, format modelsFormat) ([]ModelInfo, error) {
	var all []ModelInfo
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 0; page < maxModelPages; page++ {
		pageReq := req.Clone(ctx)
		if cursor != "" {
			q := pageReq.URL.Query()
			switch format {
			case formatAnthropic:
				q.Set("after_id", cursor)
			case formatGemini:
				q.Set("pageToken", cursor)
			}
			pageReq.URL.RawQuery = q.Encode()
		}
		body, err := c.doRequest(ctx, id, timeout, pageReq, maxModelsBody)
		if err != nil {
			return nil, err
		}
		items, nextCursor, err := parseModelsPage(id, format, body)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if nextCursor == "" || seenCursors[nextCursor] {
			break
		}
		seenCursors[nextCursor] = true
		cursor = nextCursor
	}
	return all, nil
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
			return req, formatMistral, true, err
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

func (c *Catalog) cachedModels(snap modelsGenSnapshot, key modelsCacheKey, now time.Time) ([]ModelInfo, bool) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.modelsGen != snap.global || c.modelsProviderGen[modelsProviderKey{kind: key.kind, id: key.id}] != snap.byKey || c.modelsCache == nil {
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

func (c *Catalog) storeCachedModels(snap modelsGenSnapshot, key modelsCacheKey, models []ModelInfo, now time.Time) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.modelsGen != snap.global || c.modelsProviderGen[modelsProviderKey{kind: key.kind, id: key.id}] != snap.byKey {
		return
	}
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

func parseModelsPage(id string, format modelsFormat, body []byte) ([]ModelInfo, string, error) {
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
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
			return nil, "", invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Data))
		for _, m := range payload.Data {
			out = append(out, ModelInfo{ID: m.ID, DisplayName: m.DisplayName})
		}
		var next string
		if payload.HasMore {
			next = strings.TrimSpace(payload.LastID)
		}
		return out, next, nil
	case formatGemini:
		var payload struct {
			Models []struct {
				Name                       string   `json:"name"`
				DisplayName                string   `json:"displayName"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.Models == nil {
			return nil, "", invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Models))
		for _, m := range payload.Models {
			// Gemini 回傳含 embedding 等非生成模型；若明確列出支援方法且不含 generateContent 則排除（GEM-R4）。
			if len(m.SupportedGenerationMethods) > 0 && !slices.Contains(m.SupportedGenerationMethods, "generateContent") {
				continue
			}
			out = append(out, ModelInfo{
				ID:          strings.TrimPrefix(m.Name, "models/"),
				DisplayName: m.DisplayName,
			})
		}
		return out, strings.TrimSpace(payload.NextPageToken), nil
	case formatMistral:
		var payload struct {
			Data []struct {
				ID           string `json:"id"`
				Capabilities *struct {
					AudioTranscription bool `json:"audio_transcription"`
				} `json:"capabilities"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
			return nil, "", invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Data))
		for _, m := range payload.Data {
			if m.Capabilities != nil {
				if !m.Capabilities.AudioTranscription {
					continue
				}
			} else if !isMistralFallbackASRModel(m.ID) {
				continue
			}
			out = append(out, ModelInfo{ID: m.ID})
		}
		return out, "", nil
	default:
		var payload struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
			return nil, "", invalidJSON()
		}
		out := make([]ModelInfo, 0, len(payload.Data))
		for _, m := range payload.Data {
			out = append(out, ModelInfo{ID: m.ID})
		}
		return out, "", nil
	}
}

func normalizeModels(raw []ModelInfo, in Info, format modelsFormat, deps []Deprecation) []ModelInfo {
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
		if format == formatOpenAI {
			if in.Kind == KindLLM && isNonChatOpenAIModel(id, in.DefinedIn == DefinedInBuiltin) {
				continue
			}
			if in.Kind == KindASR && in.DefinedIn == DefinedInBuiltin && !isBuiltinASRModel(in.ID, id) {
				continue
			}
		}
		if format == formatGemini && isUnsupportedGeminiNoteModel(id) {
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

// isNonChatOpenAIModel 過濾 OpenAI /models 回傳的非聊天模型（embedding、TTS、圖片、Whisper、即時語音、轉錄等），
// 對內建 OpenAI provider 並排除不支援 json_schema Structured Outputs 的舊型號，同時保留自訂或本地端點回傳的模型 ID。
func isNonChatOpenAIModel(id string, builtin bool) bool {
	lower := strings.ToLower(id)
	if lower == "babbage-002" || lower == "davinci-002" {
		return true
	}
	for _, sub := range []string{"-moderation", "-transcribe", "-tts", "-realtime"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, prefix := range []string{
		"text-embedding-",
		"dall-e-",
		"tts-",
		"whisper-",
		"gpt-image-",
		"sora-",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if !builtin {
		return false
	}
	for _, sub := range []string{"-audio", "-search"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	if lower == "gpt-4" {
		return true
	}
	for _, prefix := range []string{
		"gpt-3.5-",
		"gpt-4-turbo",
		"gpt-4-0",
		"gpt-4-1106",
		"chatgpt-",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// isBuiltinASRModel 將內建 ASR provider 的模型清單限縮為對應執行器支援的語音轉錄模型：
// 內建 whisper-1 固定送出 response_format=verbose_json，僅保留 whisper 系列；groq 保留 whisper 與 transcribe。
func isBuiltinASRModel(providerID, id string) bool {
	lower := strings.ToLower(id)
	if providerID == IDWhisper1 {
		return strings.Contains(lower, "whisper")
	}
	return strings.Contains(lower, "whisper") || strings.Contains(lower, "transcribe")
}

// isUnsupportedGeminiNoteModel 排除不支援影片＋結構化輸出的 Gemini 語音、影像或純文字模型。
func isUnsupportedGeminiNoteModel(id string) bool {
	lower := strings.ToLower(id)
	if lower == "aqa" || strings.HasPrefix(lower, "aqa-") {
		return true
	}
	for _, sub := range []string{"-tts", "-image"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, prefix := range []string{"imagen-", "veo-", "gemma-"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isMistralFallbackASRModel(id string) bool {
	lower := strings.ToLower(id)
	return strings.Contains(lower, "voxtral") || strings.Contains(lower, "transcribe")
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
