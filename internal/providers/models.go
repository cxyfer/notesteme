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
	"unicode/utf8"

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
	Scoped       bool
}

type modelsProviderKey struct {
	kind string
	id   string
}

type modelsGenSnapshot struct {
	global uint64
	byKey  uint64
	stale  bool
}

type modelsCacheKey struct {
	kind    string
	id      string
	snapRev int64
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

// InvalidateModelsFor 清除指定 (kind, id) 的記憶體模型清單快取並遞增其世代計數。
func (c *Catalog) InvalidateModelsFor(kind, id string) {
	if kind == "" {
		c.InvalidateModels(id)
		return
	}
	c.evictModels(kind, id)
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
	if snap.stale {
		return
	}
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

// Models 取得指定 provider 的可用模型清單（有效範圍：若已設定 enabled_models 則直接回傳，零上游請求；
// 否則走 5 分鐘短期快取向上游探索，並執行翻頁前與正規化後雙階段憑證回顯掃描）。
// 沒有遠端模型端點的 provider（command ASR、supadata）回傳空的 models 陣列與 cached: false。
// 錯誤分類與 Test 相同：缺 key 或 401/403 為 needs_action；429/5xx/逾時/連線/netguard 擋下/憑證回顯為 retryable，
// 訊息與 log 都不含 API key、請求網址與上游回應原文。
func (c *Catalog) Models(ctx context.Context, id, kind string) (ModelsResult, error) {
	// 先取世代快照再讀 CatalogSnapshot，並將快取鍵綁定至該次發布的 snapRev，
	// 杜絕「讀取舊端點 → 併發 PATCH 推進世代 → 舊端點以新世代寫回快取」之競態。
	var in Info
	var snapEntry *CatalogEntry
	var snapRev int64
	var genSnap modelsGenSnapshot
	if curSnap := c.currentSnapshot(); curSnap != nil {
		e, ok := lookupEntryInSnapshot(curSnap, id, kind)
		if !ok {
			return ModelsResult{}, ErrNotFound
		}
		in = cloneInfo(e.Admin.Info)
		snapEntry = &e
		snapRev = curSnap.Rev
		genSnap = c.currentModelsGen(in.Kind, in.ID)
		// 若在取 genSnap 前快照已前進，再驗證當前快照仍為同版本（否則視為已過期世代）。
		if latest := c.currentSnapshot(); latest != nil && latest.Rev != snapRev {
			genSnap.stale = true
		}
	} else {
		var ok bool
		in, ok = c.Get(id, kind)
		if !ok {
			return ModelsResult{}, ErrNotFound
		}
		genSnap = c.currentModelsGen(in.Kind, in.ID)
	}
	if in.ModelScoping && len(in.EnabledModels) > 0 {
		scoped := applyDeprecations(in.EnabledModels, c.deprecationsFor(in.ID))
		return ModelsResult{
			Provider:     in.ID,
			ProviderType: in.Type,
			Kind:         in.Kind,
			Models:       scoped,
			Cached:       false,
			Scoped:       true,
		}, nil
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}

	snap := genSnap
	var (
		req       *http.Request
		format    modelsFormat
		hasRemote bool
		err       error
	)
	if snapEntry != nil {
		req, format, hasRemote, err = c.modelsRequestFromEntry(ctx, *snapEntry)
	} else {
		req, format, hasRemote, err = c.modelsRequest(ctx, in)
	}
	if err != nil {
		c.evictModelsIfGen(snap, in.Kind, in.ID)
		return ModelsResult{}, err
	}
	if !hasRemote {
		return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: []ModelInfo{}, Cached: false, Scoped: false}, nil
	}

	apiKey := requestAPIKey(req)
	cacheKey := modelsCacheKey{kind: in.Kind, id: in.ID, snapRev: snapRev, keyHash: sha256.Sum256([]byte(apiKey))}
	if cached, ok := c.cachedModels(snap, cacheKey, now()); ok {
		return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: cached, Cached: true, Scoped: false}, nil
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawModels, err := c.fetchModelsPages(reqCtx, in.ID, timeout, req, format, apiKey)
	if err != nil {
		var ce *errclass.Error
		if errors.As(err, &ce) && ce.Class == errclass.ClassNeedsAction {
			c.evictModelsIfGen(snap, in.Kind, in.ID)
		}
		return ModelsResult{}, err
	}
	models := normalizeModels(rawModels, in, format, c.deprecationsFor(in.ID))
	// 階段二：normalizeModels 移除控制字元與前後空白後再次掃描最終輸出，攔截被控制字元拆散重組的憑證回顯。
	if err := checkCredentialEcho(reqCtx, in.ID, apiKey, models, ""); err != nil {
		return ModelsResult{}, err
	}
	c.storeCachedModels(snap, cacheKey, models, now())
	return ModelsResult{Provider: in.ID, ProviderType: in.Type, Kind: in.Kind, Models: models, Cached: false, Scoped: false}, nil
}

func applyDeprecations(models []ModelInfo, deps []Deprecation) []ModelInfo {
	deprecated := make(map[string]bool, len(deps))
	for _, d := range deps {
		if d.Model != "" {
			deprecated[d.Model] = true
		}
	}
	out := make([]ModelInfo, len(models))
	for i, m := range models {
		m.Deprecated = deprecated[m.ID]
		out[i] = m
	}
	return out
}

func (c *Catalog) modelsRequestFromEntry(ctx context.Context, entry CatalogEntry) (*http.Request, modelsFormat, bool, error) {
	in := entry.Admin.Info
	switch {
	case in.Kind == KindTranscript:
		return nil, formatOpenAI, false, nil
	case entry.ASRCommand != nil:
		return nil, formatOpenAI, false, nil
	case in.Kind == KindLLM:
		if entry.ResolvedKey == "" {
			return nil, formatOpenAI, true, &errclass.Error{
				Class: errclass.ClassNeedsAction, Source: "llm:" + in.ID, Detail: "沒有 API key",
				Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", in.ID), Actions: []string{ActionSetAPIKey},
				Err: errclass.ErrNotConfigured,
			}
		}
		req, err := llm.BuildModelsRequest(ctx, in.ID, in.Type, entry.EffectiveBaseURL, entry.ResolvedKey, 100)
		if err != nil {
			return nil, formatOpenAI, true, err
		}
		return req, formatForProvider(in.Kind, in.Type), true, nil
	case in.Kind == KindASR:
		name := "ASR provider " + in.ID
		if in.DefinedIn == DefinedInBuiltin {
			if in.ID == IDGroq {
				name = "Groq"
			} else if in.ID == IDWhisper1 {
				name = "OpenAI Whisper"
			}
		}
		if in.Type != config.ASRTypeMistral && in.Type != config.ASRTypeOpenAICompatible && in.Type != IDGroq {
			return nil, formatOpenAI, false, nil
		}
		req, err := pingerModelsRequest(ctx, in.ID, entry.Pinger, name)
		return req, formatForProvider(in.Kind, in.Type), true, err
	default:
		return nil, formatOpenAI, false, nil
	}
}

func formatForProvider(kind, typ string) modelsFormat {
	if kind == KindLLM {
		switch typ {
		case llm.TypeAnthropic:
			return formatAnthropic
		case llm.TypeGemini:
			return formatGemini
		default:
			return formatOpenAI
		}
	}
	if typ == config.ASRTypeMistral {
		return formatMistral
	}
	return formatOpenAI
}

func (c *Catalog) fetchModelsPages(ctx context.Context, id string, timeout time.Duration, req *http.Request, format modelsFormat, apiKey string) ([]ModelInfo, error) {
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
		// 階段一：在送出下一頁請求前掃描本頁原始欄位與 nextCursor，防止上游藉分頁游標回顯並帶出金鑰。
		if err := checkCredentialEcho(ctx, id, apiKey, items, nextCursor); err != nil {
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

func requestAPIKey(req *http.Request) string {
	switch {
	case req.Header.Get("x-api-key") != "":
		return req.Header.Get("x-api-key")
	case req.Header.Get(llm.GeminiKeyHeader) != "":
		return req.Header.Get(llm.GeminiKeyHeader)
	case strings.HasPrefix(req.Header.Get("Authorization"), "Bearer "):
		return strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	default:
		return req.Header.Get("Authorization")
	}
}

func requestKeyHash(req *http.Request) [32]byte {
	return sha256.Sum256([]byte(requestAPIKey(req)))
}

// checkCredentialEcho 檢查上游回傳的模型 ID、顯示名稱與分頁游標是否回顯 API key。
// 命中時回傳固定 502（retryable）訊息，不寫入快取且不暴露憑證或上游原文；並於掃描期間檢查 ctx.Err()。
func checkCredentialEcho(ctx context.Context, id, apiKey string, models []ModelInfo, nextCursor string) error {
	if apiKey == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	echoErr := func() error {
		return &errclass.Error{
			Class:   errclass.ClassRetryable,
			Source:  id,
			Detail:  "credential echo",
			Message: fmt.Sprintf("provider %s 回傳了異常的模型清單。", id),
		}
	}
	if nextCursor != "" {
		hit, err := containsCredentialEcho(ctx, nextCursor, apiKey)
		if err != nil {
			return err
		}
		if hit {
			return echoErr()
		}
	}
	for _, m := range models {
		if err := ctx.Err(); err != nil {
			return err
		}
		hitID, err := containsCredentialEcho(ctx, m.ID, apiKey)
		if err != nil {
			return err
		}
		if hitID {
			return echoErr()
		}
		hitName, err := containsCredentialEcho(ctx, m.DisplayName, apiKey)
		if err != nil {
			return err
		}
		if hitName {
			return echoErr()
		}
	}
	return nil
}

// containsCredentialEcho 判定 field 是否包含憑證回顯：
//   - len(apiKey) >= 8：大小寫敏感子字串比對，攔截一切前後綴與拼接回顯；
//   - len(apiKey) < 8：全等或獨立 token 邊界（前後非英數字元）比對，避免誤殺正常短模型名（如 o1）同時封堵直接回吐短測試金鑰；
//     內圈即時檢查 ctx.Err()，避免長欄位掃描延遲取消。
func containsCredentialEcho(ctx context.Context, field, apiKey string) (bool, error) {
	if field == "" || apiKey == "" {
		return false, nil
	}
	if len(apiKey) >= 8 {
		return strings.Contains(field, apiKey), nil
	}
	if field == apiKey {
		return true, nil
	}
	offset := 0
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		idx := strings.Index(field[offset:], apiKey)
		if idx < 0 {
			return false, nil
		}
		start := offset + idx
		end := start + len(apiKey)
		beforeOK := start == 0 || !isAlnumByteOrRune(lastRuneBefore(field, start))
		afterOK := end == len(field) || !isAlnumByteOrRune(firstRuneAt(field, end))
		if beforeOK && afterOK {
			return true, nil
		}
		offset = start + 1
	}
}

func isAlnumByteOrRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func lastRuneBefore(s string, pos int) rune {
	r, _ := utf8.DecodeLastRuneInString(s[:pos])
	return r
}

func firstRuneAt(s string, pos int) rune {
	r, _ := utf8.DecodeRuneInString(s[pos:])
	return r
}

func lookupEntryInSnapshot(snap *CatalogSnapshot, id, kind string) (CatalogEntry, bool) {
	if snap == nil {
		return CatalogEntry{}, false
	}
	if kind != "" {
		e, ok := snap.ByKey[CatalogKey{Kind: kind, ID: id}]
		return e, ok
	}
	for _, k := range KindOrder() {
		if e, ok := snap.ByKey[CatalogKey{Kind: k, ID: id}]; ok {
			return e, true
		}
	}
	return CatalogEntry{}, false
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
	if snap.stale {
		return
	}
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.modelsGen != snap.global || c.modelsProviderGen[modelsProviderKey{kind: key.kind, id: key.id}] != snap.byKey {
		return
	}
	if key.snapRev > 0 {
		if cur := c.currentSnapshot(); cur != nil && cur.Rev != key.snapRev {
			return
		}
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
