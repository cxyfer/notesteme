package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"

	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/validate"
)

// SourceCatalog 是 ProviderCatalog 可以額外實作的介面：驗證 language.fallback 的來源是否有效
// （保留內建 supadata、groq、whisper-1，加上設定檔與 DB 管理的 ASR provider）。
type SourceCatalog interface {
	HasFallbackSource(id string) bool
}

// llmConfigStages 是設定中支援 provider／model 的所有步驟。
var llmConfigStages = []string{
	StageSummary,
	StageSegment,
	StageCorrect,
	StageTranslate,
	StageProofread,
	StageChapters,
	StageFrames,
	StageNote,
}

const (
	msgGeminiOnlyNote   = "type 為 gemini 的 provider 只能用於 stages.note（engine: gemini）。"
	msgUnknownFallback  = "找不到這個字幕或語音轉錄來源。"
	msgLLMTypeConflict  = "變更 provider 的協定類型會與現有設定或執行中任務不相容。"
	maxProviderUserList = 20
)

func noteEngineIsGemini(eff Effective) bool {
	extras, err := stageExtras(eff, StageNote)
	return err == nil && extras["engine"] == NoteEngineGemini
}

// txValidateDeps 在寫入交易內取得與該交易一致的 ValidateDeps（優先使用 TxProviders 讀取交易內 api_providers）。
func (p *Pipeline) txValidateDeps(ctx context.Context, r *store.Repo) (ValidateDeps, error) {
	deps := p.validateDeps()
	if p.txProviders != nil && r != nil {
		cat, err := p.txProviders(ctx, r)
		if err != nil {
			return ValidateDeps{}, err
		}
		deps.Providers = cat
	}
	return deps, nil
}

// ValidateComposedEffective 驗證合成後的完整生效設定：
//   - 所有生效 executor == "api"（或 executor == "agent" 且已填寫 API fallback provider）之 LLM 步驟：
//     確認 provider 存在並執行完整雙向 GEM-R1（note + engine: gemini 必用 gemini；其餘禁用 gemini）；
//   - language.fallback 每個項目皆為有效來源（保留內建 supadata、groq、whisper-1、設定檔 ASR 與 DB ASR）。
func ValidateComposedEffective(eff Effective, deps ValidateDeps) []validate.FieldError {
	if eff == nil || deps.Providers == nil {
		return nil
	}
	var errs []validate.FieldError
	for _, stage := range llmConfigStages {
		errs = append(errs, validateComposedStageProvider(eff, stage, deps.Providers, false)...)
	}
	errs = append(errs, validateFallbackSources(eff, deps)...)
	return errs
}

// validateFallbackSources 僅驗證合成設定中的 language.fallback 來源是否存在。
func validateFallbackSources(eff Effective, deps ValidateDeps) []validate.FieldError {
	if eff == nil || deps.Providers == nil {
		return nil
	}
	sc, ok := deps.Providers.(SourceCatalog)
	if !ok {
		return nil
	}
	lang, err := eff.Language()
	if err != nil {
		return nil
	}
	var errs []validate.FieldError
	for i, src := range lang.Fallback {
		if !sc.HasFallbackSource(src) {
			errs = append(errs, validate.FieldError{
				Path:    "language.fallback." + strconv.Itoa(i),
				Message: msgUnknownFallback,
			})
		}
	}
	return errs
}

// validateComposedStageProvider 驗證單一 LLM 步驟在生效設定中的 provider 存在性與雙向 GEM-R1。
// forceAPI 為 true 時（例如 Agent 切換為 API）不論原 executor 皆強制以 API 規則驗證。
func validateComposedStageProvider(eff Effective, stage string, provs ProviderCatalog, forceAPI bool) []validate.FieldError {
	if provs == nil || !slices.Contains(llmConfigStages, stage) {
		return nil
	}
	cfg, err := eff.Stage(stage)
	if err != nil {
		return nil
	}
	if !forceAPI {
		if cfg.Executor != ExecutorAPI && !(cfg.Executor == ExecutorAgent && cfg.Provider != "") {
			return nil
		}
	}
	if cfg.Provider == "" {
		return nil
	}
	path := "stages." + stage + ".provider"
	if !provs.HasLLMProvider(cfg.Provider) {
		return []validate.FieldError{{
			Path:    path,
			Message: fmt.Sprintf("找不到 LLM provider「%s」。", cfg.Provider),
		}}
	}
	pt, hasTypes := provs.(ProviderTypes)
	if !hasTypes {
		return nil
	}
	typ, found := pt.LLMProviderType(cfg.Provider)
	if !found {
		return nil
	}
	wantGemini := stage == StageNote && noteEngineIsGemini(eff)
	if wantGemini && typ != llm.TypeGemini {
		return []validate.FieldError{{
			Path:    path,
			Message: "engine: gemini 需要 type 為 gemini 的 provider。",
		}}
	}
	if !wantGemini && typ == llm.TypeGemini {
		return []validate.FieldError{{
			Path:    path,
			Message: msgGeminiOnlyNote,
		}}
	}
	return nil
}

// validateComposedIn 在交易內驗證完整合成設定的 provider 與 fallback 來源，失敗回傳 *InvalidError。
func (p *Pipeline) validateComposedIn(ctx context.Context, r *store.Repo, eff Effective) error {
	deps, err := p.txValidateDeps(ctx, r)
	if err != nil {
		return err
	}
	if fs := ValidateComposedEffective(eff, deps); len(fs) > 0 {
		return invalidFields(fs)
	}
	return nil
}

// validateStageAPIIn 在 Agent 轉 API 交易內以 txProviderCatalog 驗證切換後步驟的 provider 與雙向 GEM-R1。
func (p *Pipeline) validateStageAPIIn(ctx context.Context, r *store.Repo, eff Effective, stage string) error {
	deps, err := p.txValidateDeps(ctx, r)
	if err != nil {
		return err
	}
	if fs := validateComposedStageProvider(eff, stage, deps.Providers, true); len(fs) > 0 {
		return invalidFields(fs)
	}
	return nil
}

// validateStageRunSnapshotIn 在 RetryTask 交易內驗證將重啟之步驟（及之後重新開啟的 cancelled 步驟）之快照設定。
func (p *Pipeline) validateStageRunSnapshotIn(ctx context.Context, r *store.Repo, run store.StageRun, itemID string) error {
	deps, err := p.txValidateDeps(ctx, r)
	if err != nil {
		return err
	}
	if deps.Providers == nil {
		return nil
	}
	checkStage := func(sr store.StageRun) error {
		raw, err := r.Snapshot(ctx, sr.ConfigSnapshotID)
		if err != nil {
			return err
		}
		eff, err := ParseEffective(raw)
		if err != nil {
			return err
		}
		if sr.Stage == StageTranscript {
			if sc, ok := deps.Providers.(SourceCatalog); ok {
				if lang, err := eff.Language(); err == nil {
					for i, src := range lang.Fallback {
						if !sc.HasFallbackSource(src) {
							return invalidFields([]validate.FieldError{{
								Path:    "language.fallback." + strconv.Itoa(i),
								Message: msgUnknownFallback,
							}})
						}
					}
				}
			}
			return nil
		}
		if fs := validateComposedStageProvider(eff, sr.Stage, deps.Providers, false); len(fs) > 0 {
			return invalidFields(fs)
		}
		return nil
	}
	if err := checkStage(run); err != nil {
		return err
	}
	// 同 RetryTask 的 reopenCancelledAfter：一併驗證之後會被重新開啟的 cancelled 步驟。
	idx := slices.Index(Stages, run.Stage)
	if idx < 0 {
		return nil
	}
	runs, err := r.StageRunsByItem(ctx, itemID)
	if err != nil {
		return err
	}
	latest := latestRuns(runs)
	for _, s := range Stages[idx+1:] {
		if sr, ok := latest[s]; ok && sr.Status == store.StatusSkipped && sr.BlockReason == SkipCancelled {
			if err := checkStage(sr); err != nil {
				return err
			}
		}
	}
	return nil
}

// ProviderUsersIn 在指定交易／Repo 內掃描所有正在引用 (kind, id) 的對象：
//   - 開放中的 Batch（submitted／cancelling，僅 llm）："batch:<id>"
//   - 四層永久設定：Global（"settings"）、Profile（"profile:<name>"）、Channel（"channel:<platform>:<external_id>"）、
//     非軟刪 Item 覆寫（"item:<ref>"）
//   - 活躍／pending（於 until_stage 內）／最新可重試 stage_runs 快照（僅檢查各列對應的 stage，含可轉 API 之 agent 步驟）："item:<ref>"
func (p *Pipeline) ProviderUsersIn(ctx context.Context, r *store.Repo, kind, id string) ([]string, error) {
	return providerUsersIn(ctx, r, kind, id)
}

func providerUsersIn(ctx context.Context, r *store.Repo, kind, id string) ([]string, error) {
	var users []string
	seen := map[string]bool{}
	addUser := func(u string) {
		if !seen[u] {
			seen[u] = true
			users = append(users, u)
		}
	}

	if kind == "llm" {
		batches, err := r.OpenBatchesByProvider(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, bid := range batches {
			addUser("batch:" + bid)
		}
	}

	global, err := globalConfigIn(ctx, r)
	if err != nil {
		return nil, err
	}
	if layerUsesProvider(global, kind, id) {
		addUser("settings")
	}

	configs, err := r.CurrentProfileConfigs(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cfg, err := decodeOverrides(json.RawMessage(configs[name]))
		if err != nil {
			return nil, err
		}
		if layerUsesProvider(cfg, kind, id) {
			addUser("profile:" + name)
		}
	}

	channels, err := r.ChannelsWithOverrides(ctx)
	if err != nil {
		return nil, err
	}
	for _, ch := range channels {
		ov, err := decodeOverrides(ch.Overrides)
		if err != nil {
			return nil, err
		}
		if layerUsesProvider(ov, kind, id) {
			addUser("channel:" + ch.Platform + ":" + ch.ExternalID)
		}
	}

	itemRefs := map[string]bool{}
	var orderedItemRefs []string
	addItemRef := func(ref string) {
		if !itemRefs[ref] {
			itemRefs[ref] = true
			orderedItemRefs = append(orderedItemRefs, ref)
		}
	}

	items, err := r.ItemsOverridingProvider(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		ov, err := decodeOverrides(it.Overrides)
		if err != nil {
			return nil, err
		}
		if layerUsesProvider(ov, kind, id) {
			addItemRef("item:" + source.Ref(it.Platform, it.ExternalID, it.Part))
		}
	}

	snapRows, err := r.ActiveOrRetryableStageRunSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	effCache := make(map[string]Effective)
	for _, row := range snapRows {
		if !stageRunSnapshotRetained(row) {
			continue
		}
		eff, ok := effCache[row.ConfigJSON]
		if !ok {
			eff, err = ParseEffective(row.ConfigJSON)
			if err != nil {
				continue
			}
			effCache[row.ConfigJSON] = eff
		}
		if stageUsesProviderInEffective(eff, row.Stage, kind, id) {
			addItemRef("item:" + source.Ref(row.Platform, row.ExternalID, row.Part))
		}
	}

	for i, ref := range orderedItemRefs {
		if i < maxProviderUserList {
			addUser(ref)
		}
	}
	if len(orderedItemRefs) > maxProviderUserList {
		users = append(users, fmt.Sprintf("…（另有 %d 個影音）", len(orderedItemRefs)-maxProviderUserList))
	}
	return users, nil
}

// stageRunSnapshotRetained 過濾 Ingest 留在 items.until_stage 之後、無活躍 task 且永不會派工的 pending 步驟。
func stageRunSnapshotRetained(row store.ActiveStageRunSnapshot) bool {
	if row.Status == store.StatusPending && !row.HasActiveTask && row.UntilStage != "" {
		si := slices.Index(Stages, row.Stage)
		ui := slices.Index(Stages, row.UntilStage)
		if si >= 0 && ui >= 0 && si > ui {
			return false
		}
	}
	return true
}

func layerUsesProvider(layer map[string]any, kind, id string) bool {
	if len(layer) == 0 {
		return false
	}
	if kind == "asr" {
		lang, _ := layer["language"].(map[string]any)
		fb, _ := lang["fallback"].([]any)
		for _, v := range fb {
			if s, ok := v.(string); ok && s == id {
				return true
			}
		}
		return false
	}
	stages, _ := layer["stages"].(map[string]any)
	for _, s := range llmConfigStages {
		entry, _ := stages[s].(map[string]any)
		if prov, _ := entry["provider"].(string); prov == id {
			return true
		}
	}
	return false
}

// stageUsesProviderInEffective 僅檢查單一步驟 stage 在生效設定 eff 中是否會使用 (kind, id)。
// 對 LLM 步驟同時涵蓋 executor == "api" 與可手動／自動切換轉交 API 的 executor == "agent"（stageHasAPI）。
func stageUsesProviderInEffective(eff Effective, stage, kind, id string) bool {
	if kind == "asr" {
		if stage != StageTranscript {
			return false
		}
		lang, err := eff.Language()
		return err == nil && slices.Contains(lang.Fallback, id)
	}
	if !slices.Contains(llmConfigStages, stage) {
		return false
	}
	cfg, err := eff.Stage(stage)
	if err != nil || cfg.Provider != id {
		return false
	}
	if cfg.Executor == ExecutorAPI {
		return true
	}
	return cfg.Executor == ExecutorAgent && stageHasAPI(eff, stage)
}

// ValidateLLMTypeChangeIn 在 PATCH 變更 LLM provider 的協定類型時，於交易內驗證所有永久設定合成與
// 活躍／可重試快照（含可轉 API 之 agent 步驟）皆滿足雙向 GEM-R1。不相容時回傳 *InvalidError。
// 傳入 oldType 可於未跨越 gemini 邊界時直接放行，並避免 Channel × 無關 Profile 笛卡兒積誤殺。
func (p *Pipeline) ValidateLLMTypeChangeIn(ctx context.Context, r *store.Repo, id, oldType, newType string) error {
	if oldType != "" && (oldType == llm.TypeGemini) == (newType == llm.TypeGemini) {
		return nil
	}
	global, err := globalConfigIn(ctx, r)
	if err != nil {
		return err
	}
	checkEff := func(eff Effective, onlyStage, typ string) error {
		stages := llmConfigStages
		if onlyStage != "" {
			if !slices.Contains(llmConfigStages, onlyStage) {
				return nil
			}
			stages = []string{onlyStage}
		}
		for _, stage := range stages {
			cfg, err := eff.Stage(stage)
			if err != nil || cfg.Provider != id {
				continue
			}
			if cfg.Executor != ExecutorAPI && !(cfg.Executor == ExecutorAgent && stageHasAPI(eff, stage)) {
				continue
			}
			wantGemini := stage == StageNote && noteEngineIsGemini(eff)
			if wantGemini && typ != llm.TypeGemini {
				return invalidFields([]validate.FieldError{{
					Path:    "type",
					Message: "engine: gemini 需要 type 為 gemini 的 provider。",
				}})
			}
			if !wantGemini && typ == llm.TypeGemini {
				return invalidFields([]validate.FieldError{{
					Path:    "type",
					Message: msgGeminiOnlyNote,
				}})
			}
		}
		return nil
	}

	// 1. Global + 內建預設
	if eff, err := BuildEffective(global); err == nil {
		if err := checkEff(eff, "", newType); err != nil {
			return err
		}
	}

	// 2. 所有 Profile + Global
	configs, err := r.CurrentProfileConfigs(ctx)
	if err != nil {
		return err
	}
	profMaps := make(map[string]map[string]any, len(configs))
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cfg, err := decodeOverrides(json.RawMessage(configs[name]))
		if err != nil {
			return err
		}
		profMaps[name] = orEmpty(cfg)
		if eff, err := BuildEffective(global, cfg); err == nil {
			if err := checkEff(eff, "", newType); err != nil {
				return err
			}
		}
	}

	// 3. 所有具覆寫之 Channel + Profile + Global（僅驗證在舊類型下原本合法的組合，避免無關 Profile 笛卡兒積誤殺）
	channels, err := r.ChannelsWithOverrides(ctx)
	if err != nil {
		return err
	}
	chMaps := make(map[string]map[string]any, len(channels))
	for _, ch := range channels {
		ov, err := decodeOverrides(ch.Overrides)
		if err != nil {
			return err
		}
		chMaps[ch.ID] = orEmpty(ov)
		for _, name := range names {
			if eff, err := BuildEffective(global, profMaps[name], ov); err == nil {
				if oldType != "" && checkEff(eff, "", oldType) != nil {
					continue
				}
				if err := checkEff(eff, "", newType); err != nil {
					return err
				}
			}
		}
	}

	// 4. 非軟刪且具覆寫之 Item 合成（包含僅覆寫 executor 或 note.engine 而從上層繼承 provider 的影音）
	defProfName := BuiltinProfileName
	if rawDef, ok, err := r.Setting(ctx, settingDefaultProfile); err == nil && ok && rawDef != "" {
		defProfName = rawDef
	}
	items, err := r.ItemsWithOverrides(ctx)
	if err != nil {
		return err
	}
	for _, it := range items {
		ov, err := decodeOverrides(it.Overrides)
		if err != nil {
			return err
		}
		pName := it.ProfileID
		if pName == "" {
			pName = defProfName
		}
		if eff, err := BuildEffective(global, profMaps[pName], chMaps[it.ChannelID], ov); err == nil {
			if err := checkEff(eff, "", newType); err != nil {
				return err
			}
		}
	}

	// 5. 活躍／pending（until_stage 內）／可重試 stage_runs 快照（僅檢查各列之 stage）
	snapRows, err := r.ActiveOrRetryableStageRunSnapshots(ctx)
	if err != nil {
		return err
	}
	effCache := make(map[string]Effective)
	for _, row := range snapRows {
		if !stageRunSnapshotRetained(row) {
			continue
		}
		eff, ok := effCache[row.ConfigJSON]
		if !ok {
			eff, err = ParseEffective(row.ConfigJSON)
			if err != nil {
				continue
			}
			effCache[row.ConfigJSON] = eff
		}
		if err := checkEff(eff, row.Stage, newType); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveStageProvider 是單一 LLM 步驟依 D5 合成後的生效執行器、provider 與 model。
type EffectiveStageProvider struct {
	Executor string
	Provider string
	Model    string
}

// EffectiveProvidersResult 是 GET /api/items/{id}/effective-providers 的結果。
type EffectiveProvidersResult struct {
	Profile string
	Stages  map[string]EffectiveStageProvider
}

// EffectiveStageProviders 依 D5 合成規則（內建預設 → 最新 Global → 最新 Profile → Channel → Item）
// 即時計算該影音各 LLM 步驟的生效 provider 與 model（不寫入 DB，read scope）。
// 錯誤：
//   - store.ErrNotFound：找不到影音；
//   - *InTrashError：影音在垃圾桶中（API 回 404 in_trash）；
//   - ErrProfileNotFound：指定的 profile 或影音記錄的 profile 不存在（API 回 404 not_found）。
func (p *Pipeline) EffectiveStageProviders(ctx context.Context, itemIDOrRef, profileName string) (EffectiveProvidersResult, error) {
	it, err := p.itemByIDOrRef(ctx, itemIDOrRef)
	if err != nil {
		return EffectiveProvidersResult{}, err
	}
	r := p.st.Read()
	targetProfile := profileName
	if targetProfile == "" {
		targetProfile = it.ProfileID
	}
	if targetProfile == "" {
		targetProfile, err = p.DefaultProfileName(ctx)
		if err != nil {
			return EffectiveProvidersResult{}, err
		}
	}
	// 明確確認指定或記錄的處理方案存在；缺漏時回 ErrProfileNotFound（404 not_found），而非 422。
	if _, err := r.Profile(ctx, targetProfile); err != nil {
		return EffectiveProvidersResult{}, profileLookupErr(err)
	}
	itemOv, err := decodeOverrides(it.Overrides)
	if err != nil {
		return EffectiveProvidersResult{}, err
	}
	layers, err := p.currentLayers(ctx, r, targetProfile, it.ChannelID, itemOv, nil)
	if err != nil {
		return EffectiveProvidersResult{}, err
	}
	eff, err := BuildEffective(layers.Global, layers.Profile.Config, layers.Channel.Overrides, layers.Item, nil)
	if err != nil {
		return EffectiveProvidersResult{}, err
	}
	stages := make(map[string]EffectiveStageProvider, len(llmConfigStages))
	for _, s := range llmConfigStages {
		cfg, err := eff.Stage(s)
		if err != nil {
			continue
		}
		stages[s] = EffectiveStageProvider{
			Executor: cfg.Executor,
			Provider: cfg.Provider,
			Model:    cfg.Model,
		}
	}
	return EffectiveProvidersResult{
		Profile: layers.Profile.Name,
		Stages:  stages,
	}, nil
}
