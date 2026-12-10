package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cxyfer/notesteme/internal/store/sqlcdb"
)

const (
	// SettingProvidersRevision 是單調遞增的 provider／scope／service key 版本計數器鍵名。
	SettingProvidersRevision = "providers.revision"
	// settingServiceRevPrefix 記錄內建／設定檔服務商生效金鑰的單調版本（providers.service_rev.<id>）。
	settingServiceRevPrefix = "providers.service_rev."
)

// ProviderModelEntry 是 provider_model_scopes.enabled_models_json 中的單筆模型設定。
type ProviderModelEntry struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
}

// APIProvider 是 api_providers 表的一列（DB 管理的 API provider）。
type APIProvider struct {
	ID           string
	Kind         string
	Type         string
	BaseURL      string
	RPM          int
	TPM          int
	DefaultModel string
	Version      int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ProviderModelScope 是 provider_model_scopes 表的一列（按 source、kind、provider_id 隔離）。
// EnabledModels 為空切片時表示未限制（資料庫存 NULL）。
type ProviderModelScope struct {
	Source        string
	Kind          string
	ProviderID    string
	EnabledModels []ProviderModelEntry
	Version       int64
	UpdatedAt     time.Time
}

// NormalizeModelScopeEntries 清理控制字元與空白並保留輸入順序去重；
// 若後續重複項帶非空 display_name 而首次項為空，則補齊首次項。
func NormalizeModelScopeEntries(in []ProviderModelEntry) []ProviderModelEntry {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]int, len(in))
	out := make([]ProviderModelEntry, 0, len(in))
	for _, m := range in {
		id := cleanModelText(m.ID)
		if id == "" {
			continue
		}
		name := cleanModelText(m.DisplayName)
		if idx, ok := seen[id]; ok {
			if out[idx].DisplayName == "" && name != "" {
				out[idx].DisplayName = name
			}
			continue
		}
		seen[id] = len(out)
		out = append(out, ProviderModelEntry{ID: id, DisplayName: name})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanModelText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

// NextProviderRevisionTx 在交易內將 settings['providers.revision'] 單調遞增 1 並回傳新版本（>= 1）。
func (r *Repo) NextProviderRevisionTx(ctx context.Context) (int64, error) {
	raw, ok, err := r.Setting(ctx, SettingProvidersRevision)
	if err != nil {
		return 0, err
	}
	var cur int64
	if ok && raw != "" {
		cur, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("解析 %s 失敗：%w", SettingProvidersRevision, err)
		}
	}
	next := cur + 1
	if err := r.SetSetting(ctx, SettingProvidersRevision, strconv.FormatInt(next, 10)); err != nil {
		return 0, err
	}
	return next, nil
}

// ServiceKeyRevision 回傳內建／設定檔服務商生效金鑰的單調版本（未曾透過 Services API 異動時為 0）。
func (r *Repo) ServiceKeyRevision(ctx context.Context, id string) (int64, error) {
	raw, ok, err := r.Setting(ctx, settingServiceRevPrefix+id)
	if err != nil {
		return 0, err
	}
	if !ok || raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("解析服務金鑰版本 %s 失敗：%w", id, err)
	}
	return v, nil
}

// SetServiceKeyRevisionTx 在交易內寫入內建／設定檔服務商生效金鑰的單調版本。
func (r *Repo) SetServiceKeyRevisionTx(ctx context.Context, id string, rev int64) error {
	return r.SetSetting(ctx, settingServiceRevPrefix+id, strconv.FormatInt(rev, 10))
}

func apiProviderFromRow(row sqlcdb.ApiProvider) APIProvider {
	return APIProvider{
		ID:           row.ID,
		Kind:         row.Kind,
		Type:         row.Type,
		BaseURL:      row.BaseUrl,
		RPM:          int(row.Rpm),
		TPM:          int(row.Tpm),
		DefaultModel: row.DefaultModel,
		Version:      row.Version,
		CreatedAt:    fromMs(row.CreatedAt),
		UpdatedAt:    fromMs(row.UpdatedAt),
	}
}

func providerScopeFromRow(row sqlcdb.ProviderModelScope) (ProviderModelScope, error) {
	out := ProviderModelScope{
		Source:     row.Source,
		Kind:       row.Kind,
		ProviderID: row.ProviderID,
		Version:    row.Version,
		UpdatedAt:  fromMs(row.UpdatedAt),
	}
	if row.EnabledModelsJson != nil && *row.EnabledModelsJson != "" {
		var models []ProviderModelEntry
		if err := json.Unmarshal([]byte(*row.EnabledModelsJson), &models); err != nil {
			return ProviderModelScope{}, fmt.Errorf("解析 provider_model_scopes(%s/%s/%s) 失敗：%w", row.Source, row.Kind, row.ProviderID, err)
		}
		out.EnabledModels = models
	}
	return out, nil
}

// ListAPIProviders 依 id 排序列出所有 DB 管理的 API provider。
func (r *Repo) ListAPIProviders(ctx context.Context) ([]APIProvider, error) {
	rows, err := r.q.ListAPIProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]APIProvider, 0, len(rows))
	for _, row := range rows {
		out = append(out, apiProviderFromRow(row))
	}
	return out, nil
}

// GetAPIProvider 以 id 讀取單筆 DB 管理的 API provider；不存在時回傳 ErrNotFound。
func (r *Repo) GetAPIProvider(ctx context.Context, id string) (APIProvider, error) {
	row, err := r.q.GetAPIProvider(ctx, id)
	if err != nil {
		return APIProvider{}, notFound(err)
	}
	return apiProviderFromRow(row), nil
}

// InsertAPIProvider 新增一筆 DB 管理的 API provider。
func (r *Repo) InsertAPIProvider(ctx context.Context, p APIProvider) error {
	now := r.nowMs()
	err := r.q.InsertAPIProvider(ctx, sqlcdb.InsertAPIProviderParams{
		ID:           p.ID,
		Kind:         p.Kind,
		Type:         p.Type,
		BaseUrl:      p.BaseURL,
		Rpm:          int64(p.RPM),
		Tpm:          int64(p.TPM),
		DefaultModel: p.DefaultModel,
		Version:      p.Version,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if isUniqueConstraint(err) {
		return ErrConflict
	}
	return err
}

// UpdateAPIProvider 更新既有 DB 管理的 API provider；不存在時回傳 ErrNotFound。
func (r *Repo) UpdateAPIProvider(ctx context.Context, p APIProvider) error {
	n, err := r.q.UpdateAPIProvider(ctx, sqlcdb.UpdateAPIProviderParams{
		Type:         p.Type,
		BaseUrl:      p.BaseURL,
		Rpm:          int64(p.RPM),
		Tpm:          int64(p.TPM),
		DefaultModel: p.DefaultModel,
		Version:      p.Version,
		UpdatedAt:    r.nowMs(),
		ID:           p.ID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAPIProvider 刪除 DB 管理的 API provider；回傳是否確實刪除。
func (r *Repo) DeleteAPIProvider(ctx context.Context, id string) (bool, error) {
	n, err := r.q.DeleteAPIProvider(ctx, id)
	return n > 0, err
}

// ListProviderModelScopes 列出所有 source-qualified 模型範圍設定。
func (r *Repo) ListProviderModelScopes(ctx context.Context) ([]ProviderModelScope, error) {
	rows, err := r.q.ListProviderModelScopes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderModelScope, 0, len(rows))
	for _, row := range rows {
		sc, err := providerScopeFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, nil
}

// GetProviderModelScope 讀取指定 (source, kind, provider_id) 的模型範圍；不存在時回傳 ErrNotFound。
func (r *Repo) GetProviderModelScope(ctx context.Context, source, kind, providerID string) (ProviderModelScope, error) {
	row, err := r.q.GetProviderModelScope(ctx, sqlcdb.GetProviderModelScopeParams{
		Source:     source,
		Kind:       kind,
		ProviderID: providerID,
	})
	if err != nil {
		return ProviderModelScope{}, notFound(err)
	}
	return providerScopeFromRow(row)
}

// UpsertProviderModelScope 寫入或更新模型範圍；models 為空時將 enabled_models_json 設為 NULL 並寫入新 version。
func (r *Repo) UpsertProviderModelScope(ctx context.Context, source, kind, providerID string, models []ProviderModelEntry, version int64) error {
	norm := NormalizeModelScopeEntries(models)
	var raw *string
	if len(norm) > 0 {
		b, err := json.Marshal(norm)
		if err != nil {
			return err
		}
		s := string(b)
		raw = &s
	}
	return r.q.UpsertProviderModelScope(ctx, sqlcdb.UpsertProviderModelScopeParams{
		Source:            source,
		Kind:              kind,
		ProviderID:        providerID,
		EnabledModelsJson: raw,
		Version:           version,
		UpdatedAt:         r.nowMs(),
	})
}

// DeleteProviderModelScope 刪除指定 (source, kind, provider_id) 的模型範圍紀錄。
func (r *Repo) DeleteProviderModelScope(ctx context.Context, source, kind, providerID string) (bool, error) {
	n, err := r.q.DeleteProviderModelScope(ctx, sqlcdb.DeleteProviderModelScopeParams{
		Source:     source,
		Kind:       kind,
		ProviderID: providerID,
	})
	return n > 0, err
}

// ActiveStageRunSnapshot 是 ActiveOrRetryableStageRunSnapshots 查詢的單筆結果。
type ActiveStageRunSnapshot struct {
	StageRunID    string
	ItemID        string
	Stage         string
	Status        StageStatus
	UntilStage    string
	Platform      string
	ExternalID    string
	Part          int
	ConfigJSON    string
	HasActiveTask bool
}

// ActiveOrRetryableStageRunSnapshots 列出所有活躍、pending 或最新可重試之非軟刪影音 stage_runs 及其設定快照。
func (r *Repo) ActiveOrRetryableStageRunSnapshots(ctx context.Context) ([]ActiveStageRunSnapshot, error) {
	rows, err := r.q.ActiveOrRetryableStageRunSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ActiveStageRunSnapshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, ActiveStageRunSnapshot{
			StageRunID:    row.StageRunID,
			ItemID:        row.ItemID,
			Stage:         row.Stage,
			Status:        StageStatus(row.Status),
			UntilStage:    row.UntilStage,
			Platform:      row.Platform,
			ExternalID:    row.ExternalID,
			Part:          int(row.Part),
			ConfigJSON:    row.ConfigJson,
			HasActiveTask: row.HasActiveTask != 0,
		})
	}
	return out, nil
}

// OpenBatchesByProvider 回傳指定 provider 目前處於 submitted 或 cancelling 狀態的 batch ID 清單。
func (r *Repo) OpenBatchesByProvider(ctx context.Context, provider string) ([]string, error) {
	return r.q.OpenBatchesByProvider(ctx, provider)
}

// ItemsOverridingProvider 列出 overrides_json 可能引用指定 provider ID 的非軟刪影音。
func (r *Repo) ItemsOverridingProvider(ctx context.Context, id string) ([]Item, error) {
	rows, err := r.q.ItemsOverridingProvider(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(rows))
	for _, row := range rows {
		out = append(out, itemFromRow(row))
	}
	return out, nil
}

// ItemsWithOverrides 列出所有未軟刪且具非空 overrides_json 的影音，供變更 provider type 時完整驗證 D5 繼承合成。
func (r *Repo) ItemsWithOverrides(ctx context.Context) ([]Item, error) {
	rows, err := r.q.ItemsWithOverrides(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(rows))
	for _, row := range rows {
		out = append(out, itemFromRow(row))
	}
	return out, nil
}
