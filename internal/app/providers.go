package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cxyfer/notesteme/internal/api"
	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/providers"
	"github.com/cxyfer/notesteme/internal/secrets"
	"github.com/cxyfer/notesteme/internal/source/cmdasr"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

var (
	dbProviderIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reservedProviderIDs = map[string]bool{
		"discover-models": true,
		"models":          true,
		"preview":         true,
		"test":            true,
	}
	builtinProviderIDs = map[string]bool{
		"anthropic":          true,
		"openai":             true,
		"gemini":             true,
		providers.IDGroq:     true,
		groq.OpenAIWhisperID: true,
		supadata.ID:          true,
	}
)

// providerRuntimeSnapshot 是單一不可變執行期快照：透過唯一 atomic.Pointer 同步發布 LLM、ASR 與 Catalog。
type providerRuntimeSnapshot struct {
	rev     int64
	llm     *llm.RuntimeSnapshot
	sources *pipeline.SourcesSnapshot
	catalog *providers.CatalogSnapshot
}

// ProviderCoordinator 統籌 DB provider CRUD、模型範圍設定、Services 換鍵與統一快照原子發布。
type ProviderCoordinator struct {
	store        *store.Store
	services     *secrets.Services
	cfg          *config.Config
	envVars      map[string]string
	credHTTP     *http.Client
	allowPrivate netguard.Allowlist
	runner       toolexec.Runner
	log          *slog.Logger

	llmReg     *llm.Registry
	catalog    *providers.Catalog
	sourceBase pipeline.Deps

	// pipeline 在 pipeline.New 後由 AttachPipeline 注入（用於引用檢查與雙向 GEM-R1 驗證）。
	pipeline *pipeline.Pipeline

	writeMu  sync.Mutex
	snapSeq  int64
	limitSeq int64
	runtime  atomic.Pointer[providerRuntimeSnapshot]
}

// nextConfigRev 在持有 writeMu 下分配程序內嚴格單調遞增的限流桶版本，
// 不與資料庫 row version 混用，確保重啟後初次 PATCH 絕不與既有 bucket 鍵名碰撞。
func (c *ProviderCoordinator) nextConfigRev() int64 {
	c.limitSeq++
	return c.limitSeq
}

// newProviderCoordinator 建立協調器並串接統一快照至 llmReg 與 catalog。
func newProviderCoordinator(
	st *store.Store,
	svc *secrets.Services,
	cfg *config.Config,
	envVars map[string]string,
	credHTTP *http.Client,
	allowPrivate netguard.Allowlist,
	runner toolexec.Runner,
	log *slog.Logger,
	llmReg *llm.Registry,
	sourceBase pipeline.Deps,
) *ProviderCoordinator {
	c := &ProviderCoordinator{
		store:        st,
		services:     svc,
		cfg:          cfg,
		envVars:      envVars,
		credHTTP:     credHTTP,
		allowPrivate: allowPrivate,
		runner:       runner,
		log:          log,
		llmReg:       llmReg,
		sourceBase:   sourceBase,
	}
	c.catalog = &providers.Catalog{
		ASR:          cfg.ASRProviders,
		HTTP:         credHTTP,
		LLM:          llmReg,
		AllowPrivate: allowPrivate,
		Snapshot: func() *providers.CatalogSnapshot {
			if s := c.runtime.Load(); s != nil {
				return s.catalog
			}
			return nil
		},
	}
	llmReg.Snapshot = func() *llm.RuntimeSnapshot {
		if s := c.runtime.Load(); s != nil {
			return s.llm
		}
		return nil
	}
	return c
}

// AttachPipeline 綁定 Pipeline 實例，供刪除引用檢查與 PATCH LLM 協定變更驗證使用。
func (c *ProviderCoordinator) AttachPipeline(pl *pipeline.Pipeline) {
	c.pipeline = pl
}

// SourcesSnapshot 回傳統一不可變快照中的 ASR／字幕來源子快照。
func (c *ProviderCoordinator) SourcesSnapshot() *pipeline.SourcesSnapshot {
	if s := c.runtime.Load(); s != nil {
		return s.sources
	}
	return nil
}

// Catalog 回傳底層 providers.Catalog。
func (c *ProviderCoordinator) Catalog() *providers.Catalog { return c.catalog }

// Init 啟動時載入 DB providers、模型範圍與憑證，建立並發布初始統一快照。
// 若 skipDB 為 true（部分 migration 啟動測試且 schema < 40），略過查詢新表視為空清單。
func (c *ProviderCoordinator) Init(ctx context.Context, skipDB bool) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	snap, _, err := c.buildSnapshotIn(ctx, c.store.Read(), skipDB, nil, true)
	if err != nil {
		return err
	}
	c.snapSeq = snap.rev
	c.runtime.Store(snap)
	return nil
}

// RefreshAfterBatchSettled 在批次進入終態後呼叫：若該 provider 正處於設定檔遮蔽暫緩狀態，立即重建快照切回設定檔定義。
func (c *ProviderCoordinator) RefreshAfterBatchSettled(ctx context.Context, providerID string) {
	if !c.isShadowed(providerID) {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	nextSnap, retiredKeys, err := c.buildSnapshotIn(ctx, c.store.Read(), false, nil, false)
	if err != nil {
		if c.log != nil {
			c.log.WarnContext(ctx, "批次結算後重建 provider 快照失敗", slog.String("id", providerID), slog.Any("error", err))
		}
		return
	}
	c.publishSnapshot(nextSnap, retiredKeys, false, providers.CatalogKey{Kind: providers.KindLLM, ID: providerID})
}

// isShadowed 檢查一個 DB provider ID 是否與內建、白名單槽位或設定檔定義衝突（含精確 ID 與環境變數名稱）。
func (c *ProviderCoordinator) isShadowed(id string) bool {
	if builtinProviderIDs[id] || secrets.ValidServiceProvider(id) {
		return true
	}
	envKey := config.ASRProviderKeyEnvVar(id)
	for b := range builtinProviderIDs {
		if config.ASRProviderKeyEnvVar(b) == envKey {
			return true
		}
	}
	for _, sp := range []string{"groq", "supadata", "anthropic", "openai", "gemini", "mistral", "openai-compatible"} {
		if config.ASRProviderKeyEnvVar(sp) == envKey {
			return true
		}
	}
	if c.cfg != nil {
		for cid := range c.cfg.LLMProviders {
			if cid == id || config.ASRProviderKeyEnvVar(cid) == envKey {
				return true
			}
		}
		for cid := range c.cfg.ASRProviders {
			if cid == id || config.ASRProviderKeyEnvVar(cid) == envKey {
				return true
			}
		}
	}
	return false
}

// buildSnapshotIn 在指定 Repo（啟動讀取或寫入交易內）建構候選統一快照。
// changedLLMConfig 記錄本次連線設定／限流／DB 金鑰有實質異動而需推進 configRev 與 limitKey 的 LLM ID；
// 純 scope 更新或 Services 換鍵傳 nil，沿用原 configRev 與 limitKey 不重置限流桶。
func (c *ProviderCoordinator) buildSnapshotIn(
	ctx context.Context,
	r *store.Repo,
	skipDB bool,
	changedLLMConfig map[string]bool,
	logShadowed bool,
) (*providerRuntimeSnapshot, []string, error) {
	var (
		dbProviders []store.APIProvider
		scopes      []store.ProviderModelScope
		err         error
	)
	if !skipDB {
		dbProviders, err = r.ListAPIProviders(ctx)
		if err != nil {
			return nil, nil, err
		}
		scopes, err = r.ListProviderModelScopes(ctx)
		if err != nil {
			return nil, nil, err
		}
	}

	type scopeKey struct{ source, kind, id string }
	scopeMap := make(map[scopeKey]store.ProviderModelScope, len(scopes))
	for _, sc := range scopes {
		scopeMap[scopeKey{sc.Source, sc.Kind, sc.ProviderID}] = sc
	}

	prev := c.runtime.Load()
	nextRev := c.snapSeq + 1
	var retiredLimitKeys []string

	// 讀取固定服務商 provider_api_key（從同一個 Repo / 交易讀取，保證原子一致性）。
	// skipDB（部分 migration 啟動測試且 schema < 40）時一併略過讀取 secrets 新欄位。
	serviceKey := func(id string) (string, error) {
		if skipDB || c.services == nil {
			return "", nil
		}
		k, ok, err := c.services.ReadProviderKeyIn(ctx, r, id)
		if errors.Is(err, secrets.ErrUnknownProvider) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !ok {
			return "", nil
		}
		return strings.TrimSpace(k), nil
	}

	// 1. 組裝 LLM RuntimeEntries（內建 → config_file → 非 shadowed 之 DB）
	llmEntries := make(map[string]llm.RuntimeEntry)
	builtinLLM := llm.Builtin()

	// 先加入內建與設定檔 LLM
	type staticLLM struct {
		cfg       llm.ProviderConfig
		definedIn string
	}
	staticLLMs := make(map[string]staticLLM, len(builtinLLM)+len(c.cfg.LLMProviders))
	for id, b := range builtinLLM {
		staticLLMs[id] = staticLLM{cfg: b, definedIn: providers.DefinedInBuiltin}
	}
	if c.cfg != nil {
		for id, p := range c.cfg.LLMProviders {
			base := p.BaseURL
			if base == "" {
				if b, ok := builtinLLM[id]; ok && b.Type == p.Type {
					base = b.BaseURL
				} else {
					base = providers.OfficialDefaultBaseURL(providers.KindLLM, p.Type)
				}
			}
			staticLLMs[id] = staticLLM{
				cfg: llm.ProviderConfig{
					ID: id, Type: p.Type, BaseURL: base, Limits: llm.Limits{RPM: p.RPM, TPM: p.TPM},
				},
				definedIn: providers.DefinedInConfigFile,
			}
		}
	}

	for id, st := range staticLLMs {
		envKey := strings.TrimSpace(c.envVars[llm.KeyEnvVar(id)])
		resolvedKey := envKey
		hasEnv := envKey != ""
		if resolvedKey == "" && secrets.ValidServiceProvider(id) {
			k, err := serviceKey(id)
			if err != nil {
				return nil, nil, err
			}
			resolvedKey = k
		}
		credRev, err := r.ServiceKeyRevision(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		var cfgRev int64
		var client *llm.HTTPClient
		if prev != nil {
			if pe, ok := prev.llm.Entries[id]; ok && pe.DefinedIn == st.definedIn &&
				pe.APIKey == resolvedKey && pe.Config.Type == st.cfg.Type &&
				pe.Config.BaseURL == st.cfg.BaseURL && pe.Config.Limits == st.cfg.Limits {
				cfgRev = pe.ConfigRev
				client = pe.Client
			} else {
				cfgRev = c.nextConfigRev()
			}
		} else {
			cfgRev = c.nextConfigRev()
		}
		cfg := st.cfg
		cfg.LimitKey = fmt.Sprintf("%s@%d", id, cfgRev)
		if client == nil && resolvedKey != "" {
			client = c.llmReg.NewHTTPClientForConfig(cfg, resolvedKey)
		}
		llmEntries[id] = llm.RuntimeEntry{
			Config:    cfg,
			DefinedIn: st.definedIn,
			ConfigRev: cfgRev,
			CredRev:   credRev,
			APIKey:    resolvedKey,
			Client:    client,
			HasEnvKey: hasEnv,
		}
	}

	// 2. 組裝內建與設定檔 ASR／字幕來源
	var (
		supadataClient pipeline.Supadata
		groqClient     pipeline.Groq
		whisperClient  pipeline.Groq
		mistralMap     = make(map[string]pipeline.Mistral)
		openAICompat   = make(map[string]pipeline.Groq)
		commandMap     = make(map[string]pipeline.CommandASR)
		asrPingers     = make(map[string]providers.Pinger)
		asrKeys        = make(map[string]string)
		asrEffURLs     = make(map[string]string)
	)

	var shadowedASR map[string]config.ASRProvider
	if c.cfg != nil {
		shadowedASR = c.cfg.ASRProviders
	}

	// Supadata（內建 transcript）
	supadataEnv := strings.TrimSpace(c.envVars[config.EnvSupadataAPIKey])
	supadataDB, err := serviceKey(supadata.ID)
	if err != nil {
		return nil, nil, err
	}
	supadataKey := supadataEnv
	if supadataKey == "" {
		supadataKey = supadataDB
	}
	if supadataEnv != "" || c.services != nil {
		sc := &supadata.Client{HTTP: c.credHTTP, APIKey: supadataKey}
		supadataClient = sc
		asrPingers[supadata.ID] = sc
		asrKeys[supadata.ID] = supadataKey
	}

	// 內建 Groq
	if _, shadowed := shadowedASR[groq.ID]; !shadowed {
		gk := strings.TrimSpace(c.envVars[config.EnvGroqAPIKey])
		if gk == "" {
			gk, err = serviceKey(groq.ID)
			if err != nil {
				return nil, nil, err
			}
		}
		gc := &groq.Client{HTTP: c.credHTTP, APIKey: gk}
		groqClient = gc
		asrPingers[groq.ID] = gc
		asrKeys[groq.ID] = gk
		asrEffURLs[groq.ID] = providers.NormalizeURL(groq.DefaultBaseURL)
	}

	// 內建 Whisper-1（共用 openai key）
	if _, shadowed := shadowedASR[groq.OpenAIWhisperID]; !shadowed {
		wk := strings.TrimSpace(c.envVars[config.EnvOpenAIAPIKey])
		if wk == "" {
			wk, err = serviceKey("openai")
			if err != nil {
				return nil, nil, err
			}
		}
		wc := &groq.Client{
			HTTP:           c.credHTTP,
			ID:             groq.OpenAIWhisperID,
			Name:           groq.OpenAIDisplayName,
			DefaultBaseURL: groq.OpenAIDefaultBaseURL,
			DefaultModel:   groq.OpenAIDefaultModel,
			MaxBytes:       groq.OpenAIMaxFileBytes,
			APIKey:         wk,
		}
		whisperClient = wc
		asrPingers[groq.OpenAIWhisperID] = wc
		asrKeys[groq.OpenAIWhisperID] = wk
		asrEffURLs[groq.OpenAIWhisperID] = providers.NormalizeURL(groq.OpenAIDefaultBaseURL)
	}

	// 設定檔 ASR providers
	var lookPath func(string) (string, error)
	if pathVar, ok := c.envVars["PATH"]; ok {
		lookPath = func(name string) (string, error) {
			return toolexec.LookPath(name, pathVar)
		}
	}
	if c.cfg != nil {
		for id, p := range c.cfg.ASRProviders {
			switch p.Type {
			case config.ASRTypeMistral:
				mk := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(id)])
				if mk == "" {
					mk = strings.TrimSpace(c.envVars[config.EnvMistralAPIKey])
				}
				if mk == "" {
					if k, err := serviceKey(id); err != nil {
						return nil, nil, err
					} else if k != "" {
						mk = k
					} else if fk, err := serviceKey("mistral"); err != nil {
						return nil, nil, err
					} else {
						mk = fk
					}
				}
				mc := &mistral.Client{
					ID:      id,
					HTTP:    c.credHTTP,
					BaseURL: p.BaseURL,
					Model:   p.Model,
					APIKey:  mk,
				}
				mistralMap[id] = mc
				asrPingers[id] = mc
				asrKeys[id] = mk
				asrEffURLs[id] = providers.EffectiveBaseURL(providers.KindASR, config.ASRTypeMistral, p.BaseURL)
			case config.ASRTypeOpenAICompatible:
				okKey := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(id)])
				if okKey == "" && id == groq.ID {
					okKey = strings.TrimSpace(c.envVars[config.EnvGroqAPIKey])
				}
				if okKey == "" && (id == "openai" || id == groq.OpenAIWhisperID) {
					okKey = strings.TrimSpace(c.envVars[config.EnvOpenAIAPIKey])
				}
				if okKey == "" {
					if k, err := serviceKey(id); err != nil {
						return nil, nil, err
					} else if k != "" {
						okKey = k
					} else if id == groq.OpenAIWhisperID {
						if fk, err := serviceKey("openai"); err != nil {
							return nil, nil, err
						} else {
							okKey = fk
						}
					}
				}
				baseURL := strings.TrimSpace(p.BaseURL)
				effBase := providers.EffectiveBaseURL(providers.KindASR, config.ASRTypeOpenAICompatible, baseURL)
				var maxBytes int64
				if providers.IsOfficialDefaultBaseURL(providers.KindASR, config.ASRTypeOpenAICompatible, baseURL) || id == groq.OpenAIWhisperID {
					maxBytes = groq.OpenAIMaxFileBytes
				}
				gc := &groq.Client{
					HTTP:           c.credHTTP,
					ID:             id,
					Name:           openAICompatDisplayName(id),
					DefaultBaseURL: groq.OpenAIDefaultBaseURL,
					DefaultModel:   groq.OpenAIDefaultModel,
					MaxBytes:       maxBytes,
					BaseURL:        baseURL,
					Model:          strings.TrimSpace(p.Model),
					APIKey:         okKey,
				}
				openAICompat[id] = gc
				asrPingers[id] = gc
				asrKeys[id] = okKey
				asrEffURLs[id] = effBase
			case config.ASRTypeCommand:
				commandMap[id] = &cmdasr.Client{
					Provider: p,
					Runner:   c.runner,
					Env:      c.envVars,
					LookPath: lookPath,
				}
			}
		}
	}

	// 3. 整合 DB 管理的 API providers（若被 config_file／內建遮蔽則記 warn 並完全隔離不註冊）
	type dbRuntimeMeta struct {
		dbp         store.APIProvider
		effURL      string
		hasDBKey    bool
		apiKeyLast4 string
		hasEnvKey   bool
		resolvedKey string
		pinger      providers.Pinger
	}
	activeDB := make([]dbRuntimeMeta, 0, len(dbProviders))

	for _, dbp := range dbProviders {
		keepForOpenBatch := false
		if c.isShadowed(dbp.ID) {
			// Codex #3：若被設定檔同名遮蔽的 DB LLM provider 仍有開放中 Batch（submitted / cancelling），
			// 在批次完成前保留原 DB 定義供 PollBatch 使用，並標記 DrainingBatch 禁止再提交新 Batch。
			if !skipDB && dbp.Kind == providers.KindLLM {
				openBatches, berr := r.OpenBatchesByProvider(ctx, dbp.ID)
				if berr != nil {
					return nil, nil, berr
				}
				if len(openBatches) > 0 {
					keepForOpenBatch = true
					if logShadowed && c.log != nil {
						c.log.WarnContext(ctx, "DB 管理的 LLM provider 尚有開放中批次，暫緩設定檔同名遮蔽直到批次結束",
							slog.String("id", dbp.ID), slog.Int("open_batches", len(openBatches)))
					}
				}
			}
			if !keepForOpenBatch {
				if logShadowed && c.log != nil {
					c.log.WarnContext(ctx, "DB 管理的 API provider 已被設定檔或內建項目遮蔽，略過載入",
						slog.String("id", dbp.ID), slog.String("kind", dbp.Kind))
				}
				continue
			}
		}
		var dbKey string
		var hasDBKey bool
		if c.services != nil {
			k, ok, err := c.services.ReadDBProviderKeyIn(ctx, r, dbp.ID)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				dbKey = strings.TrimSpace(k)
				hasDBKey = dbKey != ""
			}
		}
		official := providers.IsOfficialDefaultBaseURL(dbp.Kind, dbp.Type, dbp.BaseURL)
		envKey := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(dbp.ID)])
		hasEnvKey := official && envKey != ""
		// 自訂端點一律忽略主機環境變數金鑰（防金鑰外洩代理），僅用專屬 db_provider_api_key。
		resolvedKey := dbKey
		if hasEnvKey {
			resolvedKey = envKey
		}
		effURL := providers.EffectiveBaseURL(dbp.Kind, dbp.Type, dbp.BaseURL)

		meta := dbRuntimeMeta{
			dbp:         dbp,
			effURL:      effURL,
			hasDBKey:    hasDBKey,
			apiKeyLast4: secrets.DBKeyLast4(dbKey),
			hasEnvKey:   hasEnvKey,
			resolvedKey: resolvedKey,
		}

		switch dbp.Kind {
		case providers.KindLLM:
			var cfgRev int64
			var client *llm.HTTPClient
			if prev != nil {
				if pe, ok := prev.llm.Entries[dbp.ID]; ok && pe.DefinedIn == providers.DefinedInDatabase &&
					!changedLLMConfig[dbp.ID] && pe.CredRev == dbp.Version && pe.APIKey == resolvedKey &&
					pe.Config.Type == dbp.Type && pe.Config.BaseURL == effURL &&
					pe.Config.Limits.RPM == dbp.RPM && pe.Config.Limits.TPM == dbp.TPM {
					cfgRev = pe.ConfigRev
					client = pe.Client
				} else {
					cfgRev = c.nextConfigRev()
				}
			} else {
				cfgRev = c.nextConfigRev()
			}
			cfg := llm.ProviderConfig{
				ID:            dbp.ID,
				Type:          dbp.Type,
				BaseURL:       effURL,
				Limits:        llm.Limits{RPM: dbp.RPM, TPM: dbp.TPM},
				LimitKey:      fmt.Sprintf("%s@%d", dbp.ID, cfgRev),
				DrainingBatch: keepForOpenBatch,
			}
			if client == nil && resolvedKey != "" {
				client = c.llmReg.NewHTTPClientForConfig(cfg, resolvedKey)
			}
			llmEntries[dbp.ID] = llm.RuntimeEntry{
				Config:    cfg,
				DefinedIn: providers.DefinedInDatabase,
				ConfigRev: cfgRev,
				CredRev:   dbp.Version,
				APIKey:    resolvedKey,
				Client:    client,
				HasEnvKey: hasEnvKey,
			}
		case providers.KindASR:
			// DB ASR 嚴格零全域 fallback，只使用自身綁定憑證（resolvedKey）。
			switch dbp.Type {
			case config.ASRTypeMistral:
				mc := &mistral.Client{
					ID:      dbp.ID,
					HTTP:    c.credHTTP,
					BaseURL: dbp.BaseURL,
					Model:   dbp.DefaultModel,
					APIKey:  resolvedKey,
				}
				mistralMap[dbp.ID] = mc
				meta.pinger = mc
			case config.ASRTypeOpenAICompatible:
				var maxBytes int64
				if official {
					maxBytes = groq.OpenAIMaxFileBytes
				}
				gc := &groq.Client{
					HTTP:           c.credHTTP,
					ID:             dbp.ID,
					Name:           "ASR provider " + dbp.ID,
					DefaultBaseURL: groq.OpenAIDefaultBaseURL,
					DefaultModel:   groq.OpenAIDefaultModel,
					MaxBytes:       maxBytes,
					BaseURL:        dbp.BaseURL,
					Model:          dbp.DefaultModel,
					APIKey:         resolvedKey,
				}
				openAICompat[dbp.ID] = gc
				meta.pinger = gc
			}
		}
		activeDB = append(activeDB, meta)
	}

	// 依最終 llmEntries 統一比對前一份快照，只回收實際已退場或更換 LimitKey 的限流桶（絕不誤刪仍在沿用的桶）。
	if prev != nil {
		for id, pe := range prev.llm.Entries {
			oldKey := pe.Config.EffectiveLimitKey()
			if ne, ok := llmEntries[id]; !ok || ne.Config.EffectiveLimitKey() != oldKey {
				retiredLimitKeys = append(retiredLimitKeys, oldKey)
			}
		}
	}

	// 4. 組裝 CatalogSnapshot（唯讀 Info + 管理端 AdminInfo + source-qualified scopes）
	scopeFor := func(source, kind, id string) ([]providers.ModelInfo, bool, int64) {
		sc, ok := scopeMap[scopeKey{source, kind, id}]
		if !ok {
			return []providers.ModelInfo{}, false, 0
		}
		if len(sc.EnabledModels) == 0 {
			return []providers.ModelInfo{}, false, sc.Version
		}
		out := make([]providers.ModelInfo, len(sc.EnabledModels))
		for i, m := range sc.EnabledModels {
			out[i] = providers.ModelInfo{ID: m.ID, DisplayName: m.DisplayName}
		}
		return out, true, sc.Version
	}

	depsFor := func(id string) []providers.Deprecation {
		if d := providers.Deprecations[id]; len(d) > 0 {
			return slices.Clone(d)
		}
		return []providers.Deprecation{}
	}

	var entries []providers.CatalogEntry

	// 內建與設定檔 LLM
	for id, st := range staticLLMs {
		le := llmEntries[id]
		models, scoping, sver := scopeFor(st.definedIn, providers.KindLLM, id)
		entries = append(entries, providers.CatalogEntry{
			Admin: providers.AdminInfo{
				Info: providers.Info{
					ID:            id,
					Type:          st.cfg.Type,
					Kind:          providers.KindLLM,
					Editable:      false,
					DefinedIn:     st.definedIn,
					Testable:      true,
					Deprecations:  depsFor(id),
					EnabledModels: models,
					ModelScoping:  scoping,
				},
				ScopeVersion: sver,
			},
			EffectiveBaseURL: providers.NormalizeURL(st.cfg.BaseURL),
			ResolvedKey:      le.APIKey,
		})
	}

	// 內建 ASR：groq、whisper-1
	if _, shadowed := shadowedASR[groq.ID]; !shadowed {
		models, scoping, sver := scopeFor(providers.DefinedInBuiltin, providers.KindASR, groq.ID)
		entries = append(entries, providers.CatalogEntry{
			Admin: providers.AdminInfo{
				Info: providers.Info{
					ID:            groq.ID,
					Type:          groq.ID,
					Kind:          providers.KindASR,
					Editable:      false,
					DefinedIn:     providers.DefinedInBuiltin,
					Testable:      true,
					Deprecations:  depsFor(groq.ID),
					EnabledModels: models,
					ModelScoping:  scoping,
				},
				ScopeVersion: sver,
			},
			EffectiveBaseURL: asrEffURLs[groq.ID],
			Pinger:           asrPingers[groq.ID],
			ResolvedKey:      asrKeys[groq.ID],
		})
	}
	if _, shadowed := shadowedASR[groq.OpenAIWhisperID]; !shadowed {
		models, scoping, sver := scopeFor(providers.DefinedInBuiltin, providers.KindASR, groq.OpenAIWhisperID)
		entries = append(entries, providers.CatalogEntry{
			Admin: providers.AdminInfo{
				Info: providers.Info{
					ID:            groq.OpenAIWhisperID,
					Type:          config.ASRTypeOpenAICompatible,
					Kind:          providers.KindASR,
					Editable:      false,
					DefinedIn:     providers.DefinedInBuiltin,
					Testable:      true,
					Deprecations:  depsFor(groq.OpenAIWhisperID),
					EnabledModels: models,
					ModelScoping:  scoping,
				},
				ScopeVersion: sver,
			},
			EffectiveBaseURL: asrEffURLs[groq.OpenAIWhisperID],
			Pinger:           asrPingers[groq.OpenAIWhisperID],
			ResolvedKey:      asrKeys[groq.OpenAIWhisperID],
		})
	}

	// 設定檔 ASR
	if c.cfg != nil {
		for id, p := range c.cfg.ASRProviders {
			testable := p.Type == config.ASRTypeCommand || p.Type == config.ASRTypeMistral || p.Type == config.ASRTypeOpenAICompatible
			reason := ""
			if !testable {
				reason = "這種 provider 還沒有接上處理流程，無法測試連線。"
			}
			models, scoping, sver := scopeFor(providers.DefinedInConfigFile, providers.KindASR, id)
			ce := providers.CatalogEntry{
				Admin: providers.AdminInfo{
					Info: providers.Info{
						ID:               id,
						Type:             p.Type,
						Kind:             providers.KindASR,
						Editable:         false,
						DefinedIn:        providers.DefinedInConfigFile,
						Testable:         testable,
						UntestableReason: reason,
						Deprecations:     depsFor(id),
						EnabledModels:    models,
						ModelScoping:     scoping,
					},
					ScopeVersion: sver,
				},
				EffectiveBaseURL: asrEffURLs[id],
				Pinger:           asrPingers[id],
				ResolvedKey:      asrKeys[id],
			}
			if p.Type == config.ASRTypeCommand {
				cp := p
				ce.ASRCommand = &cp
			}
			entries = append(entries, ce)
		}
	}

	// 內建 Transcript：supadata
	entries = append(entries, providers.CatalogEntry{
		Admin: providers.AdminInfo{
			Info: providers.Info{
				ID:            supadata.ID,
				Type:          supadata.ID,
				Kind:          providers.KindTranscript,
				Editable:      false,
				DefinedIn:     providers.DefinedInBuiltin,
				Testable:      true,
				Deprecations:  depsFor(supadata.ID),
				EnabledModels: []providers.ModelInfo{},
				ModelScoping:  false,
			},
			ScopeVersion: 0,
		},
		Pinger:      asrPingers[supadata.ID],
		ResolvedKey: asrKeys[supadata.ID],
	})

	// DB providers（LLM 與 ASR）；若因開放中 Batch 暫緩遮蔽，覆蓋同 (Kind, ID) 之既有項目避免重複列。
	for _, m := range activeDB {
		models, scoping, sver := scopeFor(providers.DefinedInDatabase, m.dbp.Kind, m.dbp.ID)
		entry := providers.CatalogEntry{
			Admin: providers.AdminInfo{
				Info: providers.Info{
					ID:            m.dbp.ID,
					Type:          m.dbp.Type,
					Kind:          m.dbp.Kind,
					Editable:      true,
					DefinedIn:     providers.DefinedInDatabase,
					Testable:      true,
					Deprecations:  depsFor(m.dbp.ID),
					EnabledModels: models,
					ModelScoping:  scoping,
				},
				BaseURL:      m.dbp.BaseURL,
				RPM:          m.dbp.RPM,
				TPM:          m.dbp.TPM,
				DefaultModel: m.dbp.DefaultModel,
				HasAPIKey:    m.hasDBKey,
				APIKeyLast4:  m.apiKeyLast4,
				HasEnvKey:    m.hasEnvKey,
				Version:      m.dbp.Version,
				ScopeVersion: sver,
			},
			EffectiveBaseURL: m.effURL,
			Pinger:           m.pinger,
			ResolvedKey:      m.resolvedKey,
		}
		replaced := false
		for i := range entries {
			if entries[i].Admin.Kind == m.dbp.Kind && entries[i].Admin.ID == m.dbp.ID {
				entries[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			entries = append(entries, entry)
		}
	}

	kindOrder := providers.KindOrder()
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Admin.ID != entries[j].Admin.ID {
			return entries[i].Admin.ID < entries[j].Admin.ID
		}
		return slices.Index(kindOrder, entries[i].Admin.Kind) < slices.Index(kindOrder, entries[j].Admin.Kind)
	})
	byKey := make(map[providers.CatalogKey]providers.CatalogEntry, len(entries))
	for _, e := range entries {
		byKey[providers.CatalogKey{Kind: e.Admin.Kind, ID: e.Admin.ID}] = e
	}

	snap := &providerRuntimeSnapshot{
		rev: nextRev,
		llm: &llm.RuntimeSnapshot{
			Rev:     nextRev,
			Entries: llmEntries,
		},
		sources: pipeline.NewSourcesSnapshot(pipeline.SourceClients{
			Base:         c.sourceBase,
			Supadata:     supadataClient,
			Groq:         groqClient,
			Whisper1:     whisperClient,
			Mistral:      mistralMap,
			OpenAICompat: openAICompat,
			CommandASR:   commandMap,
		}),
		catalog: &providers.CatalogSnapshot{
			Rev:     nextRev,
			Entries: entries,
			ByKey:   byKey,
		},
	}
	return snap, retiredLimitKeys, nil
}

// publishSnapshot 必須在持有 writeMu 且交易提交成功後呼叫：單次原子發布並安全回收舊限流桶與模型快取。
func (c *ProviderCoordinator) publishSnapshot(next *providerRuntimeSnapshot, retiredLimitKeys []string, invalidateAll bool, invalidateKeys ...providers.CatalogKey) {
	c.snapSeq = next.rev
	c.runtime.Store(next)
	for _, lk := range retiredLimitKeys {
		c.llmReg.Limiter.DeleteKey(lk)
	}
	if invalidateAll {
		c.catalog.InvalidateModels("")
	} else {
		for _, k := range invalidateKeys {
			c.catalog.InvalidateModelsFor(k.Kind, k.ID)
		}
	}
}

// ---- 交易版 ProviderCatalog（供 Pipeline 11 條快照寫入與 Agent 轉 API 交易驗證使用） ----

type txProviderCatalog struct {
	llmTypes        map[string]string
	fallbackSources map[string]bool
}

func (t txProviderCatalog) HasLLMProvider(id string) bool {
	_, ok := t.llmTypes[id]
	return ok
}

func (t txProviderCatalog) LLMProviderType(id string) (string, bool) {
	typ, ok := t.llmTypes[id]
	return typ, ok
}

func (t txProviderCatalog) HasFallbackSource(id string) bool {
	return t.fallbackSources[id]
}

// TxProviderCatalog 在指定交易 Repo 內建構與交易一致的 ProviderCatalog（含 LLM type 與有效 fallback 來源）。
func (c *ProviderCoordinator) TxProviderCatalog(ctx context.Context, r *store.Repo) (pipeline.ProviderCatalog, error) {
	llmTypes := make(map[string]string)
	for id, b := range llm.Builtin() {
		llmTypes[id] = b.Type
	}
	if c.cfg != nil {
		for id, p := range c.cfg.LLMProviders {
			llmTypes[id] = p.Type
		}
	}
	fallback := map[string]bool{
		supadata.ID:          true,
		groq.ID:              true,
		groq.OpenAIWhisperID: true,
	}
	if c.cfg != nil {
		for id := range c.cfg.ASRProviders {
			fallback[id] = true
		}
	}
	dbps, err := r.ListAPIProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, dbp := range dbps {
		if c.isShadowed(dbp.ID) {
			keepForOpenBatch := false
			if dbp.Kind == providers.KindLLM {
				openBatches, berr := r.OpenBatchesByProvider(ctx, dbp.ID)
				if berr != nil {
					return nil, berr
				}
				keepForOpenBatch = len(openBatches) > 0
			}
			if !keepForOpenBatch {
				continue
			}
		}
		if dbp.Kind == providers.KindLLM {
			llmTypes[dbp.ID] = dbp.Type
		} else if dbp.Kind == providers.KindASR {
			fallback[dbp.ID] = true
		}
	}
	return txProviderCatalog{llmTypes: llmTypes, fallbackSources: fallback}, nil
}

// ---- api.ServiceSettingsStore 實作（Codex #3 & #4：交易內建構快照、開放中 Batch 保護、單調版本、提交後單次發布） ----

func (c *ProviderCoordinator) Get(ctx context.Context) (secrets.ServiceSettings, error) {
	return c.services.Get(ctx)
}

func (c *ProviderCoordinator) Put(ctx context.Context, update secrets.ServiceSettingsUpdate) (secrets.ServiceSettings, error) {
	ops, err := c.services.PreparePut(update)
	if err != nil {
		return secrets.ServiceSettings{}, err
	}
	if len(ops) == 0 {
		return c.services.Get(ctx)
	}
	// 建立 plaintext 對照以精確判斷生效金鑰是否變動（不寫 log、不跨函式保存）。
	plainByID := make(map[string]string, len(ops))
	for id, u := range update.Providers {
		if u.APIKey != nil {
			plainByID[id] = strings.TrimSpace(*u.APIKey)
		}
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var (
		out         secrets.ServiceSettings
		nextSnap    *providerRuntimeSnapshot
		retiredKeys []string
	)
	err = c.store.Tx(ctx, func(tx *store.Repo) error {
		for _, op := range ops {
			envKey := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(op.ID)])
			oldKey, oldHas, err := c.services.ReadProviderKeyIn(ctx, tx, op.ID)
			if err != nil {
				return err
			}
			oldEff := envKey
			if oldEff == "" && oldHas {
				oldEff = strings.TrimSpace(oldKey)
			}
			newEff := envKey
			if newEff == "" && !op.Delete {
				newEff = plainByID[op.ID]
			}
			if oldEff != newEff {
				// 開放中 Batch（submitted/cancelling）保護：禁止在批次完成前換掉或清除生效金鑰。
				openBatches, err := tx.OpenBatchesByProvider(ctx, op.ID)
				if err != nil {
					return err
				}
				if len(openBatches) > 0 {
					usedBy := make([]string, len(openBatches))
					for i, bid := range openBatches {
						usedBy[i] = "batch:" + bid
					}
					return &api.ProviderInUseError{
						Message: "這個 provider 有進行中的批次工作，暫時無法變更連線或金鑰設定。",
						UsedBy:  usedBy,
					}
				}
				// 推進該服務商生效金鑰的單調遞增版本（不依賴毫秒時間戳）。
				rev, err := tx.NextProviderRevisionTx(ctx)
				if err != nil {
					return err
				}
				if err := tx.SetServiceKeyRevisionTx(ctx, op.ID, rev); err != nil {
					return err
				}
			}
		}
		if err := c.services.ApplyPreparedOpsTx(ctx, tx, ops); err != nil {
			return err
		}
		// 於交易內同時產出回應與候選快照，提交後無須再以請求 ctx 讀 DB。
		var err error
		out, err = c.services.SettingsFromRepo(ctx, tx)
		if err != nil {
			return err
		}
		nextSnap, retiredKeys, err = c.buildSnapshotIn(ctx, tx, false, nil, false)
		return err
	})
	if err != nil {
		return secrets.ServiceSettings{}, err
	}
	c.publishSnapshot(nextSnap, retiredKeys, true)
	return out, nil
}

// ---- api.ProviderManager / api.ProviderRegistry 實作 ----

type coordinatorRegistry struct {
	c *ProviderCoordinator
}

func (r coordinatorRegistry) Get(_ context.Context, id, kind string) (api.ProviderInfo, bool) {
	in, ok := r.c.catalog.Get(id, kind)
	if !ok {
		return api.ProviderInfo{}, false
	}
	return apiProviderInfo(in), true
}

func (r coordinatorRegistry) List(context.Context) []api.ProviderInfo {
	list := r.c.catalog.List()
	out := make([]api.ProviderInfo, 0, len(list))
	for _, in := range list {
		out = append(out, apiProviderInfo(in))
	}
	return out
}

func (r coordinatorRegistry) ListAdmin(context.Context) []api.AdminProviderConfig {
	list := r.c.catalog.ListAdmin()
	out := make([]api.AdminProviderConfig, 0, len(list))
	for _, a := range list {
		out = append(out, apiAdminProviderConfig(a))
	}
	return out
}

func (r coordinatorRegistry) Test(ctx context.Context, id, kind string) (api.ProviderTestResult, error) {
	res, err := r.c.catalog.Test(ctx, id, kind)
	if err != nil {
		return api.ProviderTestResult{}, mapCatalogErr(err)
	}
	return api.ProviderTestResult{OK: true, LatencyMS: res.Latency.Milliseconds(), Message: res.Message}, nil
}

func (r coordinatorRegistry) Models(ctx context.Context, id, kind string) (api.ProviderModelsResult, error) {
	res, err := r.c.catalog.Models(ctx, id, kind)
	if err != nil {
		return api.ProviderModelsResult{}, mapCatalogErr(err)
	}
	return api.ProviderModelsResult{
		Provider:     res.Provider,
		ProviderType: res.ProviderType,
		Kind:         res.Kind,
		Models:       toAPIModels(res.Models),
		Cached:       res.Cached,
		Scoped:       res.Scoped,
	}, nil
}

func (r coordinatorRegistry) InvalidateModels() {
	r.c.catalog.InvalidateModels("")
}

func (r coordinatorRegistry) Create(ctx context.Context, req api.ProviderCreateRequest) (api.AdminProviderConfig, error) {
	return r.c.createProvider(ctx, req)
}

func (r coordinatorRegistry) Update(ctx context.Context, id, kind string, req api.ProviderUpdateRequest) (api.AdminProviderConfig, error) {
	return r.c.updateProvider(ctx, id, kind, req)
}

func (r coordinatorRegistry) Delete(ctx context.Context, id, kind, source string) error {
	return r.c.deleteProvider(ctx, id, kind, source)
}

func (r coordinatorRegistry) PutModels(ctx context.Context, id, kind string, req api.ProviderModelsPutRequest) (api.AdminProviderConfig, error) {
	return r.c.putProviderModels(ctx, id, kind, req)
}

func (r coordinatorRegistry) DiscoverModels(ctx context.Context, req api.ProviderDiscoverRequest) (api.ProviderDiscoverResult, error) {
	return r.c.discoverModels(ctx, req)
}

func validKindAndType(kind, typ string) bool {
	switch kind {
	case providers.KindLLM:
		return typ == llm.TypeAnthropic || typ == llm.TypeOpenAI || typ == llm.TypeGemini
	case providers.KindASR:
		return typ == config.ASRTypeOpenAICompatible || typ == config.ASRTypeMistral
	default:
		return false
	}
}

func (c *ProviderCoordinator) createProvider(ctx context.Context, req api.ProviderCreateRequest) (api.AdminProviderConfig, error) {
	if !dbProviderIDPattern.MatchString(req.ID) || reservedProviderIDs[req.ID] {
		return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
	}
	if !validKindAndType(req.Kind, req.Type) {
		return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
	}
	if req.Kind == providers.KindLLM {
		if req.DefaultModel != "" || req.RPM < 0 || req.TPM < 0 {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
		}
	} else {
		if req.RPM != 0 || req.TPM != 0 {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
		}
	}
	if err := providers.ValidateBaseURL(req.BaseURL, c.allowPrivate); err != nil {
		return api.AdminProviderConfig{}, mapURLValidationErr(err)
	}
	if len(req.EnabledModels) > 500 {
		return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
	}

	var sealed secrets.SealedKey
	hasKey := req.APIKey != ""
	if hasKey {
		// 先檢查原始輸入是否含控制字元（含前後換行或 tab），再做空白裁切，與 discover-models 行為一致。
		if hasControlChar(req.APIKey) {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		trimmedKey := strings.TrimSpace(req.APIKey)
		if trimmedKey == "" {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		var err error
		sealed, err = c.services.SealDBProviderKey(req.ID, trimmedKey)
		if errors.Is(err, secrets.ErrInvalidAPIKey) {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		if err != nil {
			return api.AdminProviderConfig{}, err
		}
	}

	storedBaseURL := providers.NormalizeStoredBaseURL(req.Kind, req.Type, req.BaseURL)
	official := providers.IsOfficialDefaultBaseURL(req.Kind, req.Type, storedBaseURL)
	envKey := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(req.ID)])
	if envKey != "" && !official {
		return api.AdminProviderConfig{}, &api.ProviderConflictError{
			Message: "環境變數已設定此 provider ID 的 API key，無法透過 API 建立自訂連線位址。",
		}
	}

	scopeEntries := toStoreModelEntries(req.EnabledModels)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var (
		nextSnap    *providerRuntimeSnapshot
		retiredKeys []string
	)
	err := c.store.Tx(ctx, func(tx *store.Repo) error {
		if c.isShadowed(req.ID) {
			return &api.ProviderConflictError{Message: "provider ID 已被使用或與既有環境變數名稱衝突。"}
		}
		existing, err := tx.ListAPIProviders(ctx)
		if err != nil {
			return err
		}
		envName := config.ASRProviderKeyEnvVar(req.ID)
		for _, ep := range existing {
			if ep.ID == req.ID || config.ASRProviderKeyEnvVar(ep.ID) == envName {
				return &api.ProviderConflictError{Message: "provider ID 已被使用或與既有環境變數名稱衝突。"}
			}
		}

		rev, err := tx.NextProviderRevisionTx(ctx)
		if err != nil {
			return err
		}
		if err := tx.InsertAPIProvider(ctx, store.APIProvider{
			ID:           req.ID,
			Kind:         req.Kind,
			Type:         req.Type,
			BaseURL:      storedBaseURL,
			RPM:          req.RPM,
			TPM:          req.TPM,
			DefaultModel: req.DefaultModel,
			Version:      rev,
		}); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return &api.ProviderConflictError{Message: "provider ID 已被使用或與既有環境變數名稱衝突。"}
			}
			return err
		}
		if hasKey {
			if err := c.services.PutDBProviderKeyTx(ctx, tx, req.ID, sealed); err != nil {
				return err
			}
		} else {
			// 主動清除任何 Down／重升殘留的舊密文，絕不靜默繼承。
			if err := c.services.DeleteDBProviderKeyTx(ctx, tx, req.ID); err != nil {
				return err
			}
		}
		// 新建 database provider 一律寫入帶新單調 version 的 scope 列（未限制存 NULL），永不為 0。
		if err := tx.UpsertProviderModelScope(ctx, providers.DefinedInDatabase, req.Kind, req.ID, scopeEntries, rev); err != nil {
			return err
		}

		var berr error
		nextSnap, retiredKeys, berr = c.buildSnapshotIn(ctx, tx, false, map[string]bool{req.ID: true}, false)
		return berr
	})
	if err != nil {
		return api.AdminProviderConfig{}, err
	}
	c.publishSnapshot(nextSnap, retiredKeys, false, providers.CatalogKey{Kind: req.Kind, ID: req.ID})
	admin, _ := c.catalog.GetAdmin(req.ID, req.Kind)
	return apiAdminProviderConfig(admin), nil
}

func (c *ProviderCoordinator) updateProvider(ctx context.Context, id, kind string, req api.ProviderUpdateRequest) (api.AdminProviderConfig, error) {
	var sealed secrets.SealedKey
	if req.APIKey != nil && *req.APIKey != "" {
		if hasControlChar(*req.APIKey) {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		trimmedKey := strings.TrimSpace(*req.APIKey)
		if trimmedKey == "" {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		var err error
		sealed, err = c.services.SealDBProviderKey(id, trimmedKey)
		if errors.Is(err, secrets.ErrInvalidAPIKey) {
			return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
		}
		if err != nil {
			return api.AdminProviderConfig{}, err
		}
	}
	if req.BaseURL != nil {
		if err := providers.ValidateBaseURL(*req.BaseURL, c.allowPrivate); err != nil {
			return api.AdminProviderConfig{}, mapURLValidationErr(err)
		}
	}
	if req.HasEnabledModels && len(req.EnabledModels) > 500 {
		return api.AdminProviderConfig{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var (
		nextSnap    *providerRuntimeSnapshot
		retiredKeys []string
		targetKind  string
	)
	err := c.store.Tx(ctx, func(tx *store.Repo) error {
		cur, err := tx.GetAPIProvider(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return api.ErrProviderNotFound
		}
		if err != nil {
			return err
		}
		if kind != "" && kind != cur.Kind {
			return api.ErrProviderNotFound
		}
		if c.isShadowed(id) {
			return &api.ProviderForbiddenError{Message: "內建或設定檔定義的 provider 無法修改設定；若要調整啟用模型，請使用模型設定。"}
		}
		targetKind = cur.Kind
		if req.HasKind && req.Kind != cur.Kind {
			return &api.ProviderInvalidError{Message: "provider 的種類建立後無法變更。"}
		}
		// 雙版本樂觀鎖檢查
		if req.ExpectedVersion != nil && *req.ExpectedVersion != cur.Version {
			return &api.ProviderConflictError{Message: "此設定已在其他地方被修改，請重新載入後再試。"}
		}
		var curScopeVer int64
		if sc, err := tx.GetProviderModelScope(ctx, providers.DefinedInDatabase, cur.Kind, id); err == nil {
			curScopeVer = sc.Version
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if req.HasEnabledModels && req.ExpectedScopeVersion != nil && *req.ExpectedScopeVersion != curScopeVer {
			return &api.ProviderConflictError{Message: "此設定已在其他地方被修改，請重新載入後再試。"}
		}

		next := cur
		if req.Type != nil {
			next.Type = *req.Type
		}
		if !validKindAndType(cur.Kind, next.Type) {
			return &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
		}
		if req.BaseURL != nil {
			next.BaseURL = providers.NormalizeStoredBaseURL(cur.Kind, next.Type, *req.BaseURL)
		} else if next.Type != cur.Type {
			next.BaseURL = providers.NormalizeStoredBaseURL(cur.Kind, next.Type, cur.BaseURL)
		}
		if req.RPM != nil {
			next.RPM = *req.RPM
		}
		if req.TPM != nil {
			next.TPM = *req.TPM
		}
		if req.DefaultModel != nil {
			next.DefaultModel = *req.DefaultModel
		}
		if cur.Kind == providers.KindLLM {
			if next.DefaultModel != "" || next.RPM < 0 || next.TPM < 0 {
				return &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
			}
		} else {
			if next.RPM != 0 || next.TPM != 0 {
				return &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
			}
		}

		curEffURL := providers.EffectiveBaseURL(cur.Kind, cur.Type, cur.BaseURL)
		nextEffURL := providers.EffectiveBaseURL(cur.Kind, next.Type, next.BaseURL)
		targetChanged := next.Type != cur.Type || nextEffURL != curEffURL
		keyMutated := req.APIKey != nil

		// 開放中 Batch 保護（submitted / cancelling）
		if cur.Kind == providers.KindLLM && (targetChanged || keyMutated) {
			openBatches, err := tx.OpenBatchesByProvider(ctx, id)
			if err != nil {
				return err
			}
			if len(openBatches) > 0 {
				usedBy := make([]string, len(openBatches))
				for i, bid := range openBatches {
					usedBy[i] = "batch:" + bid
				}
				return &api.ProviderInUseError{
					Message: "這個 provider 有進行中的批次工作，暫時無法變更連線或金鑰設定。",
					UsedBy:  usedBy,
				}
			}
		}

		// 防金鑰外洩代理：同時檢查目前狀態與候選狀態的 usesEnvKey
		if targetChanged {
			envKey := strings.TrimSpace(c.envVars[config.ASRProviderKeyEnvVar(id)])
			curUsesEnv := envKey != "" && providers.IsOfficialDefaultBaseURL(cur.Kind, cur.Type, cur.BaseURL)
			nextUsesEnv := envKey != "" && providers.IsOfficialDefaultBaseURL(cur.Kind, next.Type, next.BaseURL)
			if curUsesEnv || nextUsesEnv {
				return &api.ProviderConflictError{
					Message: "此 provider 正由環境變數提供 API key，無法透過 API 變更協定類型或連線位址。",
				}
			}
			_, hasDBKey, err := c.services.ReadDBProviderKeyIn(ctx, tx, id)
			if err != nil {
				return err
			}
			if hasDBKey && req.APIKey == nil {
				return &errclass.Error{
					Class:   errclass.ClassNeedsAction,
					Source:  id,
					Message: "變更連線位址或協定類型時，請同時重新輸入 API key 或明確清除既有金鑰。",
					Actions: []string{providers.ActionSetAPIKey},
				}
			}
		}

		// 變更 LLM 協定類型時，交易內執行完整雙向 GEM-R1 合成驗證（帶入舊類型避免無關 Profile 笛卡兒積誤殺）
		if cur.Kind == providers.KindLLM && next.Type != cur.Type && c.pipeline != nil {
			if err := c.pipeline.ValidateLLMTypeChangeIn(ctx, tx, id, cur.Type, next.Type); err != nil {
				return err
			}
		}

		configChanged := targetChanged || keyMutated || next.RPM != cur.RPM || next.TPM != cur.TPM || next.DefaultModel != cur.DefaultModel
		var changedLLM map[string]bool
		if configChanged {
			rev, err := tx.NextProviderRevisionTx(ctx)
			if err != nil {
				return err
			}
			next.Version = rev
			if err := tx.UpdateAPIProvider(ctx, next); err != nil {
				return err
			}
			if req.APIKey != nil {
				if *req.APIKey == "" {
					if err := c.services.DeleteDBProviderKeyTx(ctx, tx, id); err != nil {
						return err
					}
				} else {
					if err := c.services.PutDBProviderKeyTx(ctx, tx, id, sealed); err != nil {
						return err
					}
				}
			}
			if cur.Kind == providers.KindLLM {
				changedLLM = map[string]bool{id: true}
			}
		}
		if req.HasEnabledModels {
			scopeRev, err := tx.NextProviderRevisionTx(ctx)
			if err != nil {
				return err
			}
			if err := tx.UpsertProviderModelScope(ctx, providers.DefinedInDatabase, cur.Kind, id, toStoreModelEntries(req.EnabledModels), scopeRev); err != nil {
				return err
			}
		}

		var berr error
		nextSnap, retiredKeys, berr = c.buildSnapshotIn(ctx, tx, false, changedLLM, false)
		return berr
	})
	if err != nil {
		return api.AdminProviderConfig{}, err
	}
	c.publishSnapshot(nextSnap, retiredKeys, false, providers.CatalogKey{Kind: targetKind, ID: id})
	admin, _ := c.catalog.GetAdmin(id, targetKind)
	return apiAdminProviderConfig(admin), nil
}

func (c *ProviderCoordinator) deleteProvider(ctx context.Context, id, kind, source string) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var (
		nextSnap    *providerRuntimeSnapshot
		retiredKeys []string
		targetKind  string
	)
	err := c.store.Tx(ctx, func(tx *store.Repo) error {
		if source == providers.DefinedInDatabase {
			dbp, err := tx.GetAPIProvider(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return api.ErrProviderNotFound
			}
			if err != nil {
				return err
			}
			if kind != "" && kind != dbp.Kind {
				return api.ErrProviderNotFound
			}
			targetKind = dbp.Kind
			// 即使被設定檔遮蔽，若該 DB LLM provider 尚有開放中 Batch 亦禁止清理，確保 PollBatch 維持原端點與金鑰。
			if dbp.Kind == providers.KindLLM {
				openBatches, err := tx.OpenBatchesByProvider(ctx, id)
				if err != nil {
					return err
				}
				if len(openBatches) > 0 {
					used := make([]string, len(openBatches))
					for i, bid := range openBatches {
						used[i] = "batch:" + bid
					}
					return &api.ProviderInUseError{
						Message: "這個 provider 正被其他設定或進行中的工作使用，無法刪除。",
						UsedBy:  used,
					}
				}
			}
			// 若未被設定檔遮蔽，執行完整引用檢查；已被遮蔽且無開放中批次之舊 DB 紀錄允許獨立清理。
			if !c.isShadowed(id) && c.pipeline != nil {
				users, err := c.pipeline.ProviderUsersIn(ctx, tx, dbp.Kind, id)
				if err != nil {
					return err
				}
				if len(users) > 0 {
					return &api.ProviderInUseError{
						Message: "這個 provider 正被其他設定或進行中的工作使用，無法刪除。",
						UsedBy:  users,
					}
				}
			}
		} else {
			info, ok := c.catalog.Get(id, kind)
			if !ok {
				return api.ErrProviderNotFound
			}
			switch info.DefinedIn {
			case providers.DefinedInConfigFile:
				return api.ErrProviderConfigFileOnly
			case providers.DefinedInBuiltin:
				return &api.ProviderForbiddenError{Message: "內建 provider 無法刪除。"}
			}
			dbp, err := tx.GetAPIProvider(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return api.ErrProviderNotFound
			}
			if err != nil {
				return err
			}
			targetKind = dbp.Kind
			if c.pipeline != nil {
				users, err := c.pipeline.ProviderUsersIn(ctx, tx, dbp.Kind, id)
				if err != nil {
					return err
				}
				if len(users) > 0 {
					return &api.ProviderInUseError{
						Message: "這個 provider 正被其他設定或進行中的工作使用，無法刪除。",
						UsedBy:  users,
					}
				}
			}
		}

		if _, err := tx.DeleteAPIProvider(ctx, id); err != nil {
			return err
		}
		if _, err := tx.DeleteProviderModelScope(ctx, providers.DefinedInDatabase, targetKind, id); err != nil {
			return err
		}
		if err := c.services.DeleteDBProviderKeyTx(ctx, tx, id); err != nil {
			return err
		}
		var berr error
		nextSnap, retiredKeys, berr = c.buildSnapshotIn(ctx, tx, false, nil, false)
		return berr
	})
	if err != nil {
		return err
	}
	c.publishSnapshot(nextSnap, retiredKeys, false, providers.CatalogKey{Kind: targetKind, ID: id})
	return nil
}

func (c *ProviderCoordinator) putProviderModels(ctx context.Context, id, kind string, req api.ProviderModelsPutRequest) (api.AdminProviderConfig, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var (
		nextSnap   *providerRuntimeSnapshot
		targetKind string
	)
	err := c.store.Tx(ctx, func(tx *store.Repo) error {
		info, ok := c.catalog.Get(id, kind)
		if !ok {
			return api.ErrProviderNotFound
		}
		if info.Type == config.ASRTypeCommand {
			return api.ErrProviderConfigFileOnly
		}
		if info.Kind == providers.KindTranscript {
			return &api.ProviderInvalidError{Message: "這個 provider 不支援模型清單設定。"}
		}
		targetKind = info.Kind
		var curVer int64
		if sc, err := tx.GetProviderModelScope(ctx, info.DefinedIn, info.Kind, info.ID); err == nil {
			curVer = sc.Version
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if req.ExpectedScopeVersion != nil && *req.ExpectedScopeVersion != curVer {
			return &api.ProviderConflictError{Message: "此設定已在其他地方被修改，請重新載入後再試。"}
		}
		rev, err := tx.NextProviderRevisionTx(ctx)
		if err != nil {
			return err
		}
		if err := tx.UpsertProviderModelScope(ctx, info.DefinedIn, info.Kind, info.ID, toStoreModelEntries(req.EnabledModels), rev); err != nil {
			return err
		}
		// 純 scope 更新不傳 changedLLMConfig，保持原 configRev 與 limitKey，絕不重置任何限流桶。
		var berr error
		nextSnap, _, berr = c.buildSnapshotIn(ctx, tx, false, nil, false)
		return berr
	})
	if err != nil {
		return api.AdminProviderConfig{}, err
	}
	c.publishSnapshot(nextSnap, nil, false, providers.CatalogKey{Kind: targetKind, ID: id})
	admin, _ := c.catalog.GetAdmin(id, targetKind)
	return apiAdminProviderConfig(admin), nil
}

func (c *ProviderCoordinator) discoverModels(ctx context.Context, req api.ProviderDiscoverRequest) (api.ProviderDiscoverResult, error) {
	if req.ProviderID == "" {
		if !validKindAndType(req.Kind, req.Type) {
			return api.ProviderDiscoverResult{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
		}
	} else {
		if req.Kind != "" && req.Kind != providers.KindLLM && req.Kind != providers.KindASR && req.Kind != providers.KindTranscript {
			return api.ProviderDiscoverResult{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
		}
		if req.Kind == providers.KindTranscript {
			return api.ProviderDiscoverResult{}, &api.ProviderInvalidError{Message: "這個 provider 不支援模型清單設定。"}
		}
		if req.Type != "" && req.Kind != "" && !validKindAndType(req.Kind, req.Type) {
			// 允許內建 groq 使用 type == "groq"
			if !(req.Kind == providers.KindASR && req.Type == providers.IDGroq) {
				return api.ProviderDiscoverResult{}, &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
			}
		}
	}
	if req.APIKey != "" && hasControlChar(req.APIKey) {
		return api.ProviderDiscoverResult{}, &api.ProviderInvalidError{Message: secrets.ErrInvalidAPIKey.Error()}
	}

	res, err := c.catalog.DiscoverModels(ctx, providers.DiscoverRequest{
		ProviderID: req.ProviderID,
		Kind:       req.Kind,
		Type:       req.Type,
		BaseURL:    req.BaseURL,
		APIKey:     req.APIKey,
	})
	if err != nil {
		return api.ProviderDiscoverResult{}, mapCatalogErr(err)
	}
	return api.ProviderDiscoverResult{
		Provider:     res.Provider,
		ProviderType: res.ProviderType,
		Kind:         res.Kind,
		Models:       toAPIModels(res.Models),
		LatencyMS:    res.Latency.Milliseconds(),
	}, nil
}

// ---- 輔助型別轉換 ----

func hasControlChar(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func toStoreModelEntries(in []api.ProviderModel) []store.ProviderModelEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]store.ProviderModelEntry, len(in))
	for i, m := range in {
		out[i] = store.ProviderModelEntry{ID: m.ID, DisplayName: m.DisplayName}
	}
	return out
}

func toAPIModels(in []providers.ModelInfo) []api.ProviderModel {
	out := make([]api.ProviderModel, len(in))
	for i, m := range in {
		out[i] = api.ProviderModel{
			ID:          m.ID,
			DisplayName: m.DisplayName,
			Deprecated:  m.Deprecated,
		}
	}
	return out
}

func mapURLValidationErr(err error) error {
	if errors.Is(err, providers.ErrHTTPRequiresPrivate) {
		return &api.ProviderInvalidError{Message: providers.ErrHTTPRequiresPrivate.Error()}
	}
	return &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
}

func mapCatalogErr(err error) error {
	switch {
	case errors.Is(err, providers.ErrNotFound):
		return api.ErrProviderNotFound
	case errors.Is(err, providers.ErrNotTestable):
		return api.ErrProviderNotTestable
	case errors.Is(err, providers.ErrConfigFileOnly):
		return api.ErrProviderConfigFileOnly
	case errors.Is(err, providers.ErrModelsUnsupported):
		return &api.ProviderInvalidError{Message: providers.ErrModelsUnsupported.Error()}
	case errors.Is(err, providers.ErrHTTPRequiresPrivate):
		return &api.ProviderInvalidError{Message: providers.ErrHTTPRequiresPrivate.Error()}
	case errors.Is(err, providers.ErrInvalidBaseURL):
		return &api.ProviderInvalidError{Message: "請求包含不支援的欄位或格式不正確。"}
	case errors.Is(err, providers.ErrInvalidAPIKey):
		return &api.ProviderInvalidError{Message: providers.ErrInvalidAPIKey.Error()}
	default:
		return err
	}
}

func apiProviderInfo(in providers.Info) api.ProviderInfo {
	deps := make([]api.ProviderDeprecation, 0, len(in.Deprecations))
	for _, d := range in.Deprecations {
		deps = append(deps, api.ProviderDeprecation{Model: d.Model, After: d.After, Replacement: d.Replacement, Message: d.Message})
	}
	return api.ProviderInfo{
		ID:               in.ID,
		Type:             in.Type,
		Kind:             in.Kind,
		Editable:         in.Editable,
		DefinedIn:        in.DefinedIn,
		Testable:         in.Testable,
		UntestableReason: in.UntestableReason,
		Deprecations:     deps,
		EnabledModels:    toAPIModels(in.EnabledModels),
		ModelScoping:     in.ModelScoping,
	}
}

func apiAdminProviderConfig(a providers.AdminInfo) api.AdminProviderConfig {
	return api.AdminProviderConfig{
		ProviderInfo: apiProviderInfo(a.Info),
		BaseURL:      a.BaseURL,
		RPM:          a.RPM,
		TPM:          a.TPM,
		DefaultModel: a.DefaultModel,
		HasAPIKey:    a.HasAPIKey,
		APIKeyLast4:  a.APIKeyLast4,
		HasEnvKey:    a.HasEnvKey,
		Version:      a.Version,
		ScopeVersion: a.ScopeVersion,
	}
}

// serviceSettingsStore 回傳 Services API 的儲存實作；已啟動協調器時走原子交易＋快照發布路徑。
func (s *Server) serviceSettingsStore() api.ServiceSettingsStore {
	if s.providerCoord != nil {
		return s.providerCoord
	}
	return s.services
}

// providerRegistry 回傳 provider 目錄與管理介面。
func (s *Server) providerRegistry(_ Env) api.ProviderRegistry {
	if s.providerCoord != nil {
		return coordinatorRegistry{s.providerCoord}
	}
	c := s.providerCatalog
	if c == nil {
		c = &providers.Catalog{ASR: s.cfg.ASRProviders}
	}
	return catalogRegistry{c}
}

// catalogRegistry 供測試尚未啟動協調器時降級唯讀使用。
type catalogRegistry struct{ c *providers.Catalog }

func (r catalogRegistry) Get(_ context.Context, id, kind string) (api.ProviderInfo, bool) {
	in, ok := r.c.Get(id, kind)
	if !ok {
		return api.ProviderInfo{}, false
	}
	return apiProviderInfo(in), true
}

func (r catalogRegistry) List(context.Context) []api.ProviderInfo {
	list := r.c.List()
	out := make([]api.ProviderInfo, 0, len(list))
	for _, in := range list {
		out = append(out, apiProviderInfo(in))
	}
	return out
}

func (r catalogRegistry) Test(ctx context.Context, id, kind string) (api.ProviderTestResult, error) {
	res, err := r.c.Test(ctx, id, kind)
	if err != nil {
		return api.ProviderTestResult{}, mapCatalogErr(err)
	}
	return api.ProviderTestResult{OK: true, LatencyMS: res.Latency.Milliseconds(), Message: res.Message}, nil
}

func (r catalogRegistry) Models(ctx context.Context, id, kind string) (api.ProviderModelsResult, error) {
	res, err := r.c.Models(ctx, id, kind)
	if err != nil {
		return api.ProviderModelsResult{}, mapCatalogErr(err)
	}
	return api.ProviderModelsResult{
		Provider:     res.Provider,
		ProviderType: res.ProviderType,
		Kind:         res.Kind,
		Models:       toAPIModels(res.Models),
		Cached:       res.Cached,
		Scoped:       res.Scoped,
	}, nil
}

// newProviderCatalog 保留給不透過 ProviderCoordinator 的單元測試（如 sources_test.go）使用。
func newProviderCatalog(cfg *config.Config, deps pipeline.Deps) *providers.Catalog {
	c := &providers.Catalog{ASR: cfg.ASRProviders, HTTP: deps.HTTP, LLMConfigured: map[string]bool{}}
	if deps.LLM != nil {
		c.LLM = deps.LLM
	}
	for id := range cfg.LLMProviders {
		c.LLMConfigured[id] = true
	}
	if g, ok := deps.Groq.(*groq.Client); ok && g != nil {
		c.Groq = g
	}
	if w, ok := deps.Whisper1.(*groq.Client); ok && w != nil {
		c.Whisper1 = w
	}
	if sd, ok := deps.Supadata.(*supadata.Client); ok && sd != nil {
		c.Supadata = sd
	}
	if len(deps.Mistral) > 0 {
		c.Mistral = make(map[string]providers.Pinger, len(deps.Mistral))
		for id, mc := range deps.Mistral {
			if p, ok := mc.(providers.Pinger); ok && p != nil {
				c.Mistral[id] = p
			}
		}
	}
	if len(deps.OpenAICompat) > 0 {
		c.OpenAICompatible = make(map[string]providers.Pinger, len(deps.OpenAICompat))
		for id, gc := range deps.OpenAICompat {
			if p, ok := gc.(providers.Pinger); ok && p != nil {
				c.OpenAICompatible[id] = p
			}
		}
	}
	return c
}

// 編譯期確認協調器與介面相符。
var (
	_ api.ProviderManager      = coordinatorRegistry{}
	_ api.ServiceSettingsStore = (*ProviderCoordinator)(nil)
	_ pipeline.ProviderCatalog = txProviderCatalog{}
	_ pipeline.ProviderTypes   = txProviderCatalog{}
	_ pipeline.SourceCatalog   = txProviderCatalog{}
)
