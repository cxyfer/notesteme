package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/llm"
)

const (
	// discoverMaxConcurrency 是同時進行上游模型探索的併發上限。
	discoverMaxConcurrency = 4
	// discoverQueueWait 是等待併發槽位的上限；逾時立即回 502。
	discoverQueueWait = 2 * time.Second
)

// ErrInvalidAPIKey 表示呼叫端傳入的 API key 含有換行、控制字元或僅為空白。
var ErrInvalidAPIKey = errors.New("API key 不可包含換行或控制字元。")

// DiscoverRequest 是 POST /api/providers/discover-models 的探索輸入參數。
type DiscoverRequest struct {
	// ProviderID 選填：探索既有 provider（含編輯中或 builtin/config_file）時帶入。
	ProviderID string
	Kind       string
	Type       string
	// BaseURL 為 nil 且帶 ProviderID 時明確沿用既有生效位址；空字串 "" 展開為官方預設位址。
	BaseURL *string
	// APIKey 選填：未提供且帶 ProviderID 時，僅在 (kind, type, effectiveBaseURL) 與既有設定完全一致才沿用既有憑證。
	APIKey string
}

// DiscoverResult 是管理用即時模型探索的回傳結果（繞過 5 分鐘快取並回報延遲）。
type DiscoverResult struct {
	Provider     string
	ProviderType string
	Kind         string
	Models       []ModelInfo
	Latency      time.Duration
}

func (c *Catalog) acquireDiscoverSlot(ctx context.Context, sourceID string) (func(), error) {
	c.discoverOnce.Do(func() {
		c.discoverSem = make(chan struct{}, discoverMaxConcurrency)
	})
	waitCtx, cancel := context.WithTimeout(ctx, discoverQueueWait)
	defer cancel()
	select {
	case c.discoverSem <- struct{}{}:
		return func() { <-c.discoverSem }, nil
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &errclass.Error{
			Class:   errclass.ClassRetryable,
			Source:  sourceID,
			Detail:  "discover busy",
			Message: "目前同時探索模型的請求過多，請稍後再試。",
		}
	}
}

// DiscoverModels 繞過快取即時向上游探索可用模型，支援尚未存檔的新建表單、編輯中表單與既有 builtin/config_file provider。
func (c *Catalog) DiscoverModels(ctx context.Context, req DiscoverRequest) (DiscoverResult, error) {
	now := c.Now
	if now == nil {
		now = (clock.Real{}).Now
	}

	kind := strings.TrimSpace(req.Kind)
	typ := strings.TrimSpace(req.Type)
	sourceID := strings.TrimSpace(req.ProviderID)
	definedIn := DefinedInDatabase
	var effectiveURL string
	// 先檢查原始輸入是否含換行或控制字元（含前後換行或 tab），再做空白裁切，與 POST/PATCH 一致。
	if strings.IndexFunc(req.APIKey, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return DiscoverResult{}, ErrInvalidAPIKey
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if req.APIKey != "" && apiKey == "" {
		return DiscoverResult{}, ErrInvalidAPIKey
	}

	if sourceID != "" {
		var existing CatalogEntry
		var ok bool
		if c.currentSnapshot() != nil {
			existing, ok = c.getSnapshotEntry(sourceID, kind)
		} else {
			if info, found := c.Get(sourceID, kind); found {
				existing = CatalogEntry{
					Admin:            AdminInfo{Info: info},
					EffectiveBaseURL: EffectiveBaseURL(info.Kind, info.Type, ""),
				}
				ok = true
			}
		}
		if !ok {
			return DiscoverResult{}, ErrNotFound
		}
		in := existing.Admin.Info
		if in.Type == config.ASRTypeCommand {
			return DiscoverResult{}, ErrConfigFileOnly
		}
		if in.Kind == KindTranscript {
			return DiscoverResult{}, ErrModelsUnsupported
		}
		if kind == "" {
			kind = in.Kind
		}
		if typ == "" {
			typ = in.Type
		}
		definedIn = in.DefinedIn

		if req.BaseURL == nil {
			effectiveURL = existing.EffectiveBaseURL
			if effectiveURL == "" {
				effectiveURL = EffectiveBaseURL(kind, typ, "")
			}
		} else {
			rawURL := strings.TrimSpace(*req.BaseURL)
			if err := ValidateBaseURL(rawURL, c.AllowPrivate); err != nil {
				return DiscoverResult{}, err
			}
			effectiveURL = EffectiveBaseURL(kind, typ, rawURL)
		}

		if apiKey == "" {
			sameTarget := kind == in.Kind && typ == in.Type && effectiveURL == existing.EffectiveBaseURL
			if !sameTarget {
				return DiscoverResult{}, &errclass.Error{
					Class:   errclass.ClassNeedsAction,
					Source:  sourceID,
					Message: "變更連線位址或協定類型時請重新輸入 API key，系統不會將已儲存的金鑰送到新的網址。",
					Actions: []string{ActionSetAPIKey},
				}
			}
			apiKey = existing.ResolvedKey
			if apiKey == "" && c.currentSnapshot() == nil {
				// 單元測試未接協調器快照時，退回沿用既有請求建構器取得憑證。
				if legacyReq, _, hasRemote, err := c.modelsRequest(ctx, in); err != nil {
					return DiscoverResult{}, err
				} else if hasRemote && legacyReq != nil {
					apiKey = requestAPIKey(legacyReq)
				}
			}
			if apiKey == "" {
				return DiscoverResult{}, missingAPIKeyError(sourceID, kind, definedIn)
			}
		}
	} else {
		sourceID = typ
		if req.BaseURL != nil {
			rawURL := strings.TrimSpace(*req.BaseURL)
			if err := ValidateBaseURL(rawURL, c.AllowPrivate); err != nil {
				return DiscoverResult{}, err
			}
			effectiveURL = EffectiveBaseURL(kind, typ, rawURL)
		} else {
			effectiveURL = EffectiveBaseURL(kind, typ, "")
		}
		if apiKey == "" {
			return DiscoverResult{}, missingAPIKeyError(sourceID, kind, definedIn)
		}
	}

	release, err := c.acquireDiscoverSlot(ctx, sourceID)
	if err != nil {
		return DiscoverResult{}, err
	}
	defer release()

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var httpReq *http.Request
	switch kind {
	case KindLLM:
		httpReq, err = llm.BuildModelsRequest(reqCtx, sourceID, typ, effectiveURL, apiKey, 100)
	case KindASR:
		httpReq, err = buildASRModelsRequest(reqCtx, sourceID, effectiveURL, apiKey)
	default:
		return DiscoverResult{}, ErrModelsUnsupported
	}
	if err != nil {
		return DiscoverResult{}, err
	}

	format := formatForProvider(kind, typ)
	start := now()
	rawModels, err := c.fetchModelsPages(reqCtx, sourceID, timeout, httpReq, format, apiKey)
	if err != nil {
		return DiscoverResult{}, err
	}
	info := Info{
		ID:        sourceID,
		Type:      typ,
		Kind:      kind,
		DefinedIn: definedIn,
	}
	models := normalizeModels(rawModels, info, format, c.deprecationsFor(sourceID))
	// 階段二：正規化後再次執行憑證回顯掃描。
	if err := checkCredentialEcho(reqCtx, sourceID, apiKey, models, ""); err != nil {
		return DiscoverResult{}, err
	}
	return DiscoverResult{
		Provider:     req.ProviderID,
		ProviderType: typ,
		Kind:         kind,
		Models:       models,
		Latency:      now().Sub(start),
	}, nil
}

func buildASRModelsRequest(ctx context.Context, id, effectiveBaseURL, apiKey string) (*http.Request, error) {
	u := strings.TrimRight(effectiveBaseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "組出請求失敗", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req, nil
}

func missingAPIKeyError(id, kind, definedIn string) error {
	if kind == KindLLM {
		return &errclass.Error{
			Class:   errclass.ClassNeedsAction,
			Source:  "llm:" + id,
			Detail:  "沒有 API key",
			Message: fmt.Sprintf("LLM provider %s 沒有設定 API key。", id),
			Actions: []string{ActionSetAPIKey},
			Err:     errclass.ErrNotConfigured,
		}
	}
	name := "ASR provider " + id
	if definedIn == DefinedInBuiltin {
		if id == IDGroq {
			name = "Groq"
		} else if id == IDWhisper1 {
			name = "OpenAI Whisper"
		}
	}
	return &errclass.Error{
		Class:   errclass.ClassNeedsAction,
		Source:  id,
		Detail:  "沒有 API key",
		Message: fmt.Sprintf("%s 沒有設定 API key。", name),
		Actions: []string{ActionSetAPIKey},
		Err:     errclass.ErrNotConfigured,
	}
}
