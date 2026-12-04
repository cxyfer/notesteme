package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/cxyfer/notesteme/internal/auth"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/validate"
)

// CodeConfigFileOnly 表示這個項目只能在設定檔中定義（SEC-R3）。
const CodeConfigFileOnly = "config_file_only"

// ProviderTypeCommand 是會在主機上執行命令的 provider 類型（SEC-R3、ADR-0013）。
const ProviderTypeCommand = "command"

// Provider 的定義來源。
const (
	ProviderDefinedInConfigFile = "config_file"
	ProviderDefinedInBuiltin    = "builtin"
	ProviderDefinedInDatabase   = "database"
)

const (
	// maxProviderBodyBytes 為 256 KiB；Huma MaxBodyBytes 設為 +1，確保恰好 256 KiB 通過、超過回 413。
	maxProviderBodyBytes = 256 << 10
	// providerBodyReadTimeout 防止慢速 body 拖垮讀取階段（408）。
	providerBodyReadTimeout = 5 * time.Second
	// maxEnabledModels 是單一 provider 最多可設定的啟用模型數。
	maxEnabledModels = 500
)

// ProviderInfo 是 GET /api/providers 與 GET /api/providers/{id} 的唯讀項目（read scope）。
// 絕不包含 base_url、has_api_key、api_key_last4、has_env_key、rpm、tpm、version 或 scope_version。
type ProviderInfo struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Kind 是 llm、asr（語音轉錄）或 transcript（字幕服務）。
	Kind string `json:"kind" enum:"llm,asr,transcript"`
	// Editable 僅於 defined_in == "database" 時為 true；builtin 與 config_file 維持 false（SEC-R3、SEC-R11）。
	Editable  bool   `json:"editable"`
	DefinedIn string `json:"defined_in" enum:"builtin,config_file,database"`
	// Testable 為 false 時不提供測試連線，原因在 untestable_reason（SEC-R11）。
	Testable         bool   `json:"testable"`
	UntestableReason string `json:"untestable_reason,omitempty"`
	// Deprecations 是模型的停用公告；沒有時是空陣列（SEC-R11）。
	Deprecations []ProviderDeprecation `json:"deprecations"`
	// EnabledModels 空陣列代表未限制（unrestricted），永遠序列化為 [] 而非 null。
	EnabledModels []ProviderModel `json:"enabled_models"`
	ModelScoping  bool            `json:"model_scoping"`
}

// AdminProviderConfig 是管理端明細（admin scope：GET /api/settings/providers、POST/PATCH /api/providers、PUT /models）。
type AdminProviderConfig struct {
	ProviderInfo
	BaseURL      string `json:"base_url,omitempty"`
	RPM          int    `json:"rpm,omitempty"`
	TPM          int    `json:"tpm,omitempty"`
	DefaultModel string `json:"default_model,omitempty"`
	HasAPIKey    bool   `json:"has_api_key,omitempty"`
	// APIKeyLast4 僅對 defined_in == "database" 且金鑰長度 > 8 runes 時回傳末 4 碼。
	APIKeyLast4 string `json:"api_key_last4,omitempty"`
	// HasEnvKey 僅對 defined_in == "database" 且生效目標為官方預設網址時回報環境變數金鑰是否生效。
	HasEnvKey bool `json:"has_env_key,omitempty"`
	// Version 為 api_providers.version（單調遞增，供 PATCH 樂觀鎖比對）。
	Version int64 `json:"version,omitempty"`
	// ScopeVersion 為 provider_model_scopes.version（builtin/config_file 未設前為 0；database 建立即 >= 1 永不歸 0）。
	ScopeVersion int64 `json:"scope_version"`
}

// ProviderDeprecation 是一個模型的停用公告。
type ProviderDeprecation struct {
	Model       string `json:"model"`
	After       string `json:"after" doc:"停止服務的日期（YYYY-MM-DD）"`
	Replacement string `json:"replacement,omitempty"`
	Message     string `json:"message,omitempty"`
}

// ProviderTestResult 是 POST /api/providers/{id}/test 成功的回應。
type ProviderTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

// ProviderModel 是可用模型或啟用模型清單中的單筆模型。
type ProviderModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

// ProviderModelsResult 是 GET /api/providers/{id}/models 的回應。
type ProviderModelsResult struct {
	Provider     string          `json:"provider"`
	ProviderType string          `json:"provider_type,omitempty"`
	Kind         string          `json:"kind" enum:"llm,asr,transcript"`
	Models       []ProviderModel `json:"models"`
	Cached       bool            `json:"cached"`
	Scoped       bool            `json:"scoped"`
}

// ProviderDiscoverResult 是 POST /api/providers/discover-models 的回應。
type ProviderDiscoverResult struct {
	Provider     string          `json:"provider,omitempty"`
	ProviderType string          `json:"provider_type,omitempty"`
	Kind         string          `json:"kind" enum:"llm,asr"`
	Models       []ProviderModel `json:"models"`
	LatencyMS    int64           `json:"latency_ms"`
}

// ProviderCreateBody 是 POST /api/providers 的 OpenAPI 請求體定義（執行期經 RawBody 嚴格解碼，永不回顯 api_key）。
type ProviderCreateBody struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind" enum:"llm,asr"`
	Type          string          `json:"type"`
	BaseURL       string          `json:"base_url,omitempty"`
	APIKey        string          `json:"api_key,omitempty"`
	RPM           int             `json:"rpm,omitempty"`
	TPM           int             `json:"tpm,omitempty"`
	DefaultModel  string          `json:"default_model,omitempty"`
	EnabledModels []ProviderModel `json:"enabled_models,omitempty"`
}

// ProviderUpdateBody 是 PATCH /api/providers/{id} 的 OpenAPI 請求體定義。
type ProviderUpdateBody struct {
	Type                 *string          `json:"type,omitempty"`
	BaseURL              *string          `json:"base_url,omitempty"`
	APIKey               *string          `json:"api_key,omitempty"`
	RPM                  *int             `json:"rpm,omitempty"`
	TPM                  *int             `json:"tpm,omitempty"`
	DefaultModel         *string          `json:"default_model,omitempty"`
	EnabledModels        *[]ProviderModel `json:"enabled_models,omitempty"`
	ExpectedVersion      *int64           `json:"expected_version,omitempty"`
	ExpectedScopeVersion *int64           `json:"expected_scope_version,omitempty"`
}

// ProviderModelsPutBody 是 PUT /api/providers/{id}/models 的 OpenAPI 請求體定義。
type ProviderModelsPutBody struct {
	EnabledModels        []ProviderModel `json:"enabled_models"`
	ExpectedScopeVersion *int64          `json:"expected_scope_version,omitempty"`
}

// ProviderDiscoverBody 是 POST /api/providers/discover-models 的 OpenAPI 請求體定義。
type ProviderDiscoverBody struct {
	ProviderID string  `json:"provider_id,omitempty"`
	Kind       string  `json:"kind,omitempty" enum:"llm,asr"`
	Type       string  `json:"type,omitempty"`
	BaseURL    *string `json:"base_url,omitempty"`
	APIKey     string  `json:"api_key,omitempty"`
}

// ProviderCreateRequest 是解析後的建立請求。
type ProviderCreateRequest struct {
	ID               string
	Kind             string
	Type             string
	BaseURL          string
	APIKey           string
	RPM              int
	TPM              int
	DefaultModel     string
	HasEnabledModels bool
	EnabledModels    []ProviderModel
}

// ProviderUpdateRequest 是解析後的更新請求（保留三態：省略／非空／空字串）。
type ProviderUpdateRequest struct {
	HasKind              bool
	Kind                 string
	Type                 *string
	BaseURL              *string
	HasAPIKey            bool
	APIKey               *string // HasAPIKey && APIKey != nil 時替換或清除；省略或 null 皆保留
	RPM                  *int
	TPM                  *int
	DefaultModel         *string
	HasEnabledModels     bool
	EnabledModels        []ProviderModel
	ExpectedVersion      *int64
	ExpectedScopeVersion *int64
}

// ProviderModelsPutRequest 是解析後的模型範圍更新請求。
type ProviderModelsPutRequest struct {
	EnabledModels        []ProviderModel
	ExpectedScopeVersion *int64
}

// ProviderDiscoverRequest 是解析後的管理用探索請求。
type ProviderDiscoverRequest struct {
	ProviderID string
	Kind       string
	Type       string
	BaseURL    *string
	APIKey     string
}

// ProviderRegistry 是 provider 目錄（SEC-R3、SEC-R11）。
type ProviderRegistry interface {
	Get(ctx context.Context, id, kind string) (info ProviderInfo, ok bool)
	List(ctx context.Context) []ProviderInfo
	Test(ctx context.Context, id, kind string) (ProviderTestResult, error)
	Models(ctx context.Context, id, kind string) (ProviderModelsResult, error)
}

// ProviderManager 是支援管理明細、DB provider CRUD、模型範圍與即時探索的擴充介面。
type ProviderManager interface {
	ProviderRegistry
	ListAdmin(ctx context.Context) []AdminProviderConfig
	Create(ctx context.Context, req ProviderCreateRequest) (AdminProviderConfig, error)
	Update(ctx context.Context, id, kind string, req ProviderUpdateRequest) (AdminProviderConfig, error)
	Delete(ctx context.Context, id, kind, source string) error
	PutModels(ctx context.Context, id, kind string, req ProviderModelsPutRequest) (AdminProviderConfig, error)
	DiscoverModels(ctx context.Context, req ProviderDiscoverRequest) (ProviderDiscoverResult, error)
}

var (
	// ErrProviderNotFound 表示目錄中沒有這個 provider。
	ErrProviderNotFound = errors.New("找不到指定的 provider。")
	// ErrProviderNotTestable 表示這個 provider 不提供測試連線。
	ErrProviderNotTestable = errors.New("這個 provider 不提供測試連線。")
	// ErrProviderConfigFileOnly 表示目標為 command 或設定檔定義（SEC-R3）。
	ErrProviderConfigFileOnly = errors.New("這個項目只能在設定檔中定義。")
)

// ProviderForbiddenError 表示不允許修改或刪除內建／設定檔 provider（403 forbidden）。
type ProviderForbiddenError struct{ Message string }

func (e *ProviderForbiddenError) Error() string { return e.Message }

// ProviderConflictError 表示 ID／環境鍵衝突、樂觀鎖不符或環境鍵目標保護（409 conflict）。
type ProviderConflictError struct{ Message string }

func (e *ProviderConflictError) Error() string { return e.Message }

// ProviderInUseError 表示 provider 正被設定或開放中 Batch 使用（409 in_use）。
type ProviderInUseError struct {
	Message string
	UsedBy  []string
}

func (e *ProviderInUseError) Error() string { return e.Message }

// ProviderInvalidError 表示輸入欄位或合成設定不合法（422 invalid_input）。
type ProviderInvalidError struct {
	Message string
	Fields  []validate.FieldError
}

func (e *ProviderInvalidError) Error() string { return e.Message }

// ---- Huma Input / Output 型別 ----

type providerGetInput struct {
	ID   string `path:"id" doc:"provider 的 id"`
	Kind string `query:"kind" enum:"llm,asr,transcript" doc:"同一個 id 有多種 provider 時指定種類；省略時依 asr、llm、transcript 的順序"`
}

// 4 支寫入／探測端點皆使用 RawBody + SkipValidateBody: true，避免 Huma 前置驗證回顯 api_key，
// 且 query 參數不掛 enum tag，防止 Huma 在進 handler 前回 422 搶先於 SEC-R3 403 config_file_only。
type providerCreateInput struct {
	RawBody []byte
}

type providerUpdateInput struct {
	ID      string `path:"id" doc:"provider 的 id"`
	Kind    string `query:"kind" doc:"provider 種類（llm 或 asr）"`
	RawBody []byte
}

type providerDeleteInput struct {
	ID     string `path:"id" doc:"provider 的 id"`
	Kind   string `query:"kind" doc:"provider 種類（llm 或 asr）"`
	Source string `query:"source" doc:"指定 database 時可直接清理被設定檔遮蔽的舊 DB provider"`
}

type providerModelsPutInput struct {
	ID      string `path:"id" doc:"provider 的 id"`
	Kind    string `query:"kind" doc:"provider 種類（llm、asr 或 transcript）"`
	RawBody []byte
}

type providerDiscoverInput struct {
	RawBody []byte
}

type providerOutput struct{ Body ProviderInfo }

type providerListOutput struct {
	Body struct {
		Providers []ProviderInfo `json:"providers"`
	}
}

type adminProviderOutput struct{ Body AdminProviderConfig }

type adminProviderListOutput struct {
	Body struct {
		Providers []AdminProviderConfig `json:"providers"`
	}
}

type providerTestOutput struct{ Body ProviderTestResult }

type providerModelsOutput struct{ Body ProviderModelsResult }

type providerDiscoverOutput struct{ Body ProviderDiscoverResult }

func (rt *routes) humaRequireProviders() func(huma.Context, func(huma.Context)) {
	return func(hc huma.Context, next func(huma.Context)) {
		if rt.d.Providers == nil {
			writeHumaError(hc, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。"))
			return
		}
		next(hc)
	}
}

func (rt *routes) registerProviders(api huma.API) {
	reqProv := huma.Middlewares{rt.humaRequireProviders()}

	registerScoped(api, huma.Operation{
		OperationID: "settings-providers-list", Method: http.MethodGet, Path: "/api/settings/providers",
		Summary:     "列出管理端 provider 明細（含端點、限流、金鑰狀態與版本，admin scope）",
		Middlewares: reqProv,
	}, auth.ScopeAdmin, rt.listAdminProviders)

	registerScoped(api, huma.Operation{
		OperationID: "providers-create", Method: http.MethodPost, Path: "/api/providers",
		Summary:          "新增 DB 管理的 API provider；command 類型只能在設定檔中定義，回 403（SEC-R3）",
		DefaultStatus:    http.StatusCreated,
		SkipValidateBody: true,
		MaxBodyBytes:     maxProviderBodyBytes + 1,
		BodyReadTimeout:  providerBodyReadTimeout,
		Middlewares:      reqProv,
	}, auth.ScopeAdmin, rt.createProvider)
	setOpenAPIJSONRequestBody(api, "/api/providers", http.MethodPost, reflect.TypeFor[ProviderCreateBody](), "ProviderCreateBody")

	registerScoped(api, huma.Operation{
		OperationID: "providers-update", Method: http.MethodPatch, Path: "/api/providers/{id}",
		Summary:          "更新 DB 管理的 API provider（樂觀鎖、憑證目標綁定與批次保護）",
		SkipValidateBody: true,
		MaxBodyBytes:     maxProviderBodyBytes + 1,
		BodyReadTimeout:  providerBodyReadTimeout,
		Middlewares:      reqProv,
	}, auth.ScopeAdmin, rt.updateProvider)
	setOpenAPIJSONRequestBody(api, "/api/providers/{id}", http.MethodPatch, reflect.TypeFor[ProviderUpdateBody](), "ProviderUpdateBody")
	setOpenAPIQueryEnum(api, "/api/providers/{id}", http.MethodPatch, "kind", []any{"llm", "asr"})

	registerScoped(api, huma.Operation{
		OperationID: "providers-delete", Method: http.MethodDelete, Path: "/api/providers/{id}",
		Summary:       "刪除 DB 管理的 API provider（含四層設定、開放中 Batch 與活躍／可重試快照引用檢查）",
		DefaultStatus: http.StatusNoContent,
		Middlewares:   reqProv,
	}, auth.ScopeAdmin, rt.deleteProvider)
	setOpenAPIQueryEnum(api, "/api/providers/{id}", http.MethodDelete, "kind", []any{"llm", "asr"})
	setOpenAPIQueryEnum(api, "/api/providers/{id}", http.MethodDelete, "source", []any{"database"})

	registerScoped(api, huma.Operation{
		OperationID: "providers-models-put", Method: http.MethodPut, Path: "/api/providers/{id}/models",
		Summary:          "設定或清空 provider 的啟用模型清單（enabled_models）",
		SkipValidateBody: true,
		MaxBodyBytes:     maxProviderBodyBytes + 1,
		BodyReadTimeout:  providerBodyReadTimeout,
		Middlewares:      reqProv,
	}, auth.ScopeAdmin, rt.putProviderModels)
	setOpenAPIJSONRequestBody(api, "/api/providers/{id}/models", http.MethodPut, reflect.TypeFor[ProviderModelsPutBody](), "ProviderModelsPutBody")
	setOpenAPIQueryEnum(api, "/api/providers/{id}/models", http.MethodPut, "kind", []any{"llm", "asr", "transcript"})

	registerScoped(api, huma.Operation{
		OperationID: "providers-models-discover", Method: http.MethodPost, Path: "/api/providers/discover-models",
		Summary:          "管理用即時上游模型探索（繞過快取、支援未存檔表單、憑證回顯防禦）",
		SkipValidateBody: true,
		MaxBodyBytes:     maxProviderBodyBytes + 1,
		BodyReadTimeout:  providerBodyReadTimeout,
		Middlewares:      reqProv,
	}, auth.ScopeAdmin, rt.discoverProviderModels)
	setOpenAPIJSONRequestBody(api, "/api/providers/discover-models", http.MethodPost, reflect.TypeFor[ProviderDiscoverBody](), "ProviderDiscoverBody")

	registerScoped(api, huma.Operation{
		OperationID: "providers-get", Method: http.MethodGet, Path: "/api/providers/{id}",
		Summary: "讀取 provider 唯讀目錄資訊（不含位址與憑證）",
	}, auth.ScopeRead, rt.getProvider)
	registerScoped(api, huma.Operation{
		OperationID: "providers-list", Method: http.MethodGet, Path: "/api/providers",
		Summary: "列出所有 provider 唯讀目錄資訊（含停用公告與啟用模型範圍，SEC-R11）",
	}, auth.ScopeRead, rt.listProviders)
	registerScoped(api, huma.Operation{
		OperationID: "providers-test", Method: http.MethodPost, Path: "/api/providers/{id}/test",
		Summary: "測試 provider 的連線：送一個帶認證、不產生費用的請求；command 只檢查指令，不執行（SEC-R11）",
	}, auth.ScopeAdmin, rt.testProvider)
	registerScoped(api, huma.Operation{
		OperationID: "providers-models", Method: http.MethodGet, Path: "/api/providers/{id}/models",
		Summary: "取得 provider 生效可用模型清單（有範圍設定時回傳已啟用清單，否則短期快取探索，SEC-R11）",
	}, auth.ScopeRead, rt.listProviderModels)
}

func openAPIOperation(api huma.API, path, method string) *huma.Operation {
	pi := api.OpenAPI().Paths[path]
	if pi == nil {
		return nil
	}
	switch method {
	case http.MethodGet:
		return pi.Get
	case http.MethodPost:
		return pi.Post
	case http.MethodPut:
		return pi.Put
	case http.MethodPatch:
		return pi.Patch
	case http.MethodDelete:
		return pi.Delete
	default:
		return nil
	}
}

// setOpenAPIJSONRequestBody 覆寫 RawBody 路由在 OpenAPI 中的 RequestBody，移除 application/octet-stream
// 並換成具名 JSON Schema，同時維持 Required: false。
func setOpenAPIJSONRequestBody(api huma.API, path, method string, bodyType reflect.Type, hint string) {
	op := openAPIOperation(api, path, method)
	if op == nil {
		return
	}
	schema := api.OpenAPI().Components.Schemas.Schema(bodyType, true, hint)
	op.RequestBody = &huma.RequestBody{
		Required: false,
		Content: map[string]*huma.MediaType{
			"application/json": {Schema: schema},
		},
	}
}

// setOpenAPIQueryEnum 在 OpenAPI 文件端替換成獨立複製的 *huma.Schema 並加上 Enum，
// 絕不就地修改 Huma 執行期驗證共用的 pfi.Schema 指標（避免前置 422 搶先於 403 config_file_only）。
func setOpenAPIQueryEnum(api huma.API, path, method, paramName string, enumVals []any) {
	op := openAPIOperation(api, path, method)
	if op == nil {
		return
	}
	for _, p := range op.Parameters {
		if p.In == "query" && p.Name == paramName && p.Schema != nil {
			cloned := *p.Schema
			cloned.Enum = append([]any(nil), enumVals...)
			p.Schema = &cloned
			return
		}
	}
}

// ---- 嚴格單次 JSON 物件解碼（防回顯與 SEC-R3 優先序） ----

type strictJSONObject struct {
	fields map[string]json.RawMessage
	hasDup bool
}

// decodeStrictJSONObject 執行 Stage 6 解碼：
//   - 空白 → 422 invalid_input；
//   - 損毀 JSON / 尾端雜訊 → 400 invalid_input（固定訊息，無 details）；
//   - 非 JSON 物件 → 422 invalid_input；
//   - 合法物件頂層若出現精確鍵 "type" 且值為字串 "command"（不分大小寫與空白）→ 立即回 403 config_file_only。
func decodeStrictJSONObject(raw []byte) (*strictJSONObject, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求內容不正確。")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		// 確認非物件（例如 [1]）本身是合法 JSON，否則回 400。
		var dummy any
		if err := json.Unmarshal(trimmed, &dummy); err != nil {
			return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
		}
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}

	obj := &strictJSONObject{fields: make(map[string]json.RawMessage)}
	sawCommandType := false
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
		}
		key, ok := kt.(string)
		if !ok {
			return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
		}
		if key == "type" {
			var typ string
			if err := json.Unmarshal(val, &typ); err == nil && strings.EqualFold(strings.TrimSpace(typ), ProviderTypeCommand) {
				sawCommandType = true
			}
		}
		if _, exists := obj.fields[key]; exists {
			obj.hasDup = true
		}
		obj.fields[key] = val
	}
	// 讀取結尾 '}'
	endTok, err := dec.Token()
	if err != nil || endTok != json.Delim('}') {
		return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
	}
	// 禁止結尾多餘 token
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, newError(http.StatusBadRequest, CodeInvalidInput, "請求內容不是有效的 JSON 格式。")
	}

	// SEC-R3：只要頂層任一鍵（含重複鍵中先出現者）為 "type": "command"，立即回 403 config_file_only，
	// 早於未知欄位、重複鍵、query kind 與其他 422 檢查。
	if sawCommandType {
		return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
	}
	return obj, nil
}

func (o *strictJSONObject) checkAllowedAndNoDup(allowed map[string]bool) error {
	if o.hasDup {
		return newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}
	for k := range o.fields {
		if !allowed[k] {
			return newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
	}
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeStrictString(raw json.RawMessage) (string, bool) {
	if isJSONNull(raw) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeStrictInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] == '"' {
		return 0, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return 0, false
	}
	n, ok := tok.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE") {
		return 0, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return 0, false
	}
	v, err := strconv.Atoi(string(n))
	if err != nil {
		return 0, false
	}
	return v, true
}

func decodeStrictInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] == '"' {
		return 0, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return 0, false
	}
	n, ok := tok.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE") {
		return 0, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return 0, false
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func decodeStrictModelsArray(raw json.RawMessage) ([]ProviderModel, error) {
	if isJSONNull(raw) {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請提供 enabled_models 陣列。")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請提供 enabled_models 陣列。")
	}
	out := []ProviderModel{}
	for dec.More() {
		var elemRaw json.RawMessage
		if err := dec.Decode(&elemRaw); err != nil {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		elemObj, err := decodeStrictJSONObject(elemRaw)
		if err != nil {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		if err := elemObj.checkAllowedAndNoDup(map[string]bool{"id": true, "display_name": true}); err != nil {
			return nil, err
		}
		idRaw, hasID := elemObj.fields["id"]
		if !hasID {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		id, ok := decodeStrictString(idRaw)
		if !ok || strings.TrimSpace(id) == "" {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		var name string
		if nameRaw, hasName := elemObj.fields["display_name"]; hasName && !isJSONNull(nameRaw) {
			name, ok = decodeStrictString(nameRaw)
			if !ok {
				return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
			}
		}
		out = append(out, ProviderModel{ID: id, DisplayName: name})
		if len(out) > maxEnabledModels {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
	}
	return out, nil
}

// ---- Handlers ----

func (rt *routes) listAdminProviders(ctx context.Context, _ *struct{}) (*adminProviderListOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	out := &adminProviderListOutput{}
	if mgr, ok := rt.d.Providers.(ProviderManager); ok {
		out.Body.Providers = mgr.ListAdmin(ctx)
	} else {
		// 舊版或測試用唯讀 ProviderRegistry：降級轉換為 AdminProviderConfig。
		list := rt.d.Providers.List(ctx)
		out.Body.Providers = make([]AdminProviderConfig, 0, len(list))
		for _, in := range list {
			out.Body.Providers = append(out.Body.Providers, AdminProviderConfig{ProviderInfo: normalizeProviderInfo(in)})
		}
	}
	if out.Body.Providers == nil {
		out.Body.Providers = []AdminProviderConfig{}
	}
	for i := range out.Body.Providers {
		out.Body.Providers[i].ProviderInfo = normalizeProviderInfo(out.Body.Providers[i].ProviderInfo)
	}
	return out, nil
}

func normalizeProviderInfo(in ProviderInfo) ProviderInfo {
	if in.Deprecations == nil {
		in.Deprecations = []ProviderDeprecation{}
	}
	if in.EnabledModels == nil {
		in.EnabledModels = []ProviderModel{}
	}
	return in
}

func (rt *routes) createProvider(ctx context.Context, in *providerCreateInput) (*adminProviderOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	obj, err := decodeStrictJSONObject(in.RawBody)
	if err != nil {
		return nil, err
	}
	rawType, hasType := obj.fields["type"]
	if !hasType {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請指定 provider 的 type。")
	}
	typ, ok := decodeStrictString(rawType)
	if !ok || strings.TrimSpace(typ) == "" {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請指定 provider 的 type。")
	}
	mgr, ok := rt.d.Providers.(ProviderManager)
	if !ok {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	if err := obj.checkAllowedAndNoDup(map[string]bool{
		"id": true, "kind": true, "type": true, "base_url": true, "api_key": true,
		"rpm": true, "tpm": true, "default_model": true, "enabled_models": true,
	}); err != nil {
		return nil, err
	}
	req := ProviderCreateRequest{Type: strings.TrimSpace(typ)}
	if raw, has := obj.fields["id"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.ID = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["kind"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.Kind = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["base_url"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.BaseURL = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["api_key"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.APIKey = v
	}
	if raw, has := obj.fields["rpm"]; has {
		v, ok := decodeStrictInt(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.RPM = v
	}
	if raw, has := obj.fields["tpm"]; has {
		v, ok := decodeStrictInt(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.TPM = v
	}
	if raw, has := obj.fields["default_model"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.DefaultModel = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["enabled_models"]; has {
		models, err := decodeStrictModelsArray(raw)
		if err != nil {
			return nil, err
		}
		req.HasEnabledModels = true
		req.EnabledModels = models
	}

	res, err := mgr.Create(ctx, req)
	if err != nil {
		return nil, rt.mapProviderError(ctx, "新增 provider 失敗", req.ID, "新增 provider 失敗。", err)
	}
	res.ProviderInfo = normalizeProviderInfo(res.ProviderInfo)
	return &adminProviderOutput{Body: res}, nil
}

func (rt *routes) updateProvider(ctx context.Context, in *providerUpdateInput) (*adminProviderOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	obj, err := decodeStrictJSONObject(in.RawBody)
	if err != nil {
		return nil, err
	}
	mgr, ok := rt.d.Providers.(ProviderManager)
	if !ok {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	// Stage 7：若 query kind 非法，先檢查目標本身是否為 command（確保 SEC-R3 403 早於 query kind 422）。
	kind := strings.TrimSpace(in.Kind)
	if kind != "" && kind != "llm" && kind != "asr" {
		if existing, found := rt.d.Providers.Get(ctx, in.ID, ""); found && existing.Type == ProviderTypeCommand {
			return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
		}
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}
	if existing, found := rt.d.Providers.Get(ctx, in.ID, kind); found {
		if existing.Type == ProviderTypeCommand {
			return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
		}
		if existing.DefinedIn != ProviderDefinedInDatabase {
			return nil, newError(http.StatusForbidden, CodeForbidden, "內建或設定檔定義的 provider 無法修改設定；若要調整啟用模型，請使用模型設定。")
		}
	} else {
		return nil, newError(http.StatusNotFound, CodeNotFound, "找不到指定的 provider。")
	}

	// Stage 8：完整欄位與型別驗證
	if err := obj.checkAllowedAndNoDup(map[string]bool{
		"kind": true, "type": true, "base_url": true, "api_key": true,
		"rpm": true, "tpm": true, "default_model": true, "enabled_models": true,
		"expected_version": true, "expected_scope_version": true,
	}); err != nil {
		return nil, err
	}
	req := ProviderUpdateRequest{}
	if raw, has := obj.fields["kind"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.HasKind = true
		req.Kind = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["type"]; has {
		v, ok := decodeStrictString(raw)
		if !ok || strings.TrimSpace(v) == "" {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		v = strings.TrimSpace(v)
		req.Type = &v
	}
	if raw, has := obj.fields["base_url"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		v = strings.TrimSpace(v)
		req.BaseURL = &v
	}
	if raw, has := obj.fields["api_key"]; has {
		req.HasAPIKey = true
		if !isJSONNull(raw) {
			v, ok := decodeStrictString(raw)
			if !ok {
				return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
			}
			req.APIKey = &v
		}
	}
	if raw, has := obj.fields["rpm"]; has {
		v, ok := decodeStrictInt(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.RPM = &v
	}
	if raw, has := obj.fields["tpm"]; has {
		v, ok := decodeStrictInt(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.TPM = &v
	}
	if raw, has := obj.fields["default_model"]; has {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		v = strings.TrimSpace(v)
		req.DefaultModel = &v
	}
	if raw, has := obj.fields["enabled_models"]; has {
		models, err := decodeStrictModelsArray(raw)
		if err != nil {
			return nil, err
		}
		req.HasEnabledModels = true
		req.EnabledModels = models
	}
	if raw, has := obj.fields["expected_version"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictInt64(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.ExpectedVersion = &v
	}
	if raw, has := obj.fields["expected_scope_version"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictInt64(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.ExpectedScopeVersion = &v
	}

	res, err := mgr.Update(ctx, in.ID, kind, req)
	if err != nil {
		return nil, rt.mapProviderError(ctx, "更新 provider 失敗", in.ID, "更新 provider 失敗。", err)
	}
	res.ProviderInfo = normalizeProviderInfo(res.ProviderInfo)
	return &adminProviderOutput{Body: res}, nil
}

func (rt *routes) deleteProvider(ctx context.Context, in *providerDeleteInput) (*emptyOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	mgr, ok := rt.d.Providers.(ProviderManager)
	if !ok {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind != "" && kind != "llm" && kind != "asr" {
		if existing, found := rt.d.Providers.Get(ctx, in.ID, ""); found && existing.Type == ProviderTypeCommand {
			return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
		}
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}
	src := strings.TrimSpace(in.Source)
	if src != "" && src != ProviderDefinedInDatabase {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}
	if err := mgr.Delete(ctx, in.ID, kind, src); err != nil {
		return nil, rt.mapProviderError(ctx, "刪除 provider 失敗", in.ID, "刪除 provider 失敗。", err)
	}
	return &emptyOutput{}, nil
}

func (rt *routes) putProviderModels(ctx context.Context, in *providerModelsPutInput) (*adminProviderOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	obj, err := decodeStrictJSONObject(in.RawBody)
	if err != nil {
		return nil, err
	}
	mgr, ok := rt.d.Providers.(ProviderManager)
	if !ok {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	// Stage 7：對 command 送 {} 或非法 ?kind= 時必須先回 403 config_file_only。
	kind := strings.TrimSpace(in.Kind)
	if kind != "" && kind != "llm" && kind != "asr" && kind != "transcript" {
		if existing, found := rt.d.Providers.Get(ctx, in.ID, ""); found && existing.Type == ProviderTypeCommand {
			return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
		}
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
	}
	existing, found := rt.d.Providers.Get(ctx, in.ID, kind)
	if !found {
		return nil, newError(http.StatusNotFound, CodeNotFound, "找不到指定的 provider。")
	}
	if existing.Type == ProviderTypeCommand {
		return nil, newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
	}
	if existing.Kind == "transcript" {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "這個 provider 不支援模型清單設定。")
	}

	// Stage 8：驗證欄位
	if err := obj.checkAllowedAndNoDup(map[string]bool{
		"enabled_models": true, "expected_scope_version": true,
	}); err != nil {
		return nil, err
	}
	rawModels, hasModels := obj.fields["enabled_models"]
	if !hasModels {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請提供 enabled_models 陣列。")
	}
	models, err := decodeStrictModelsArray(rawModels)
	if err != nil {
		return nil, err
	}
	req := ProviderModelsPutRequest{EnabledModels: models}
	if raw, has := obj.fields["expected_scope_version"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictInt64(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.ExpectedScopeVersion = &v
	}

	res, err := mgr.PutModels(ctx, in.ID, kind, req)
	if err != nil {
		return nil, rt.mapProviderError(ctx, "更新 provider 啟用模型失敗", in.ID, "更新啟用模型失敗。", err)
	}
	res.ProviderInfo = normalizeProviderInfo(res.ProviderInfo)
	return &adminProviderOutput{Body: res}, nil
}

func (rt *routes) discoverProviderModels(ctx context.Context, in *providerDiscoverInput) (*providerDiscoverOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	obj, err := decodeStrictJSONObject(in.RawBody)
	if err != nil {
		return nil, err
	}
	mgr, ok := rt.d.Providers.(ProviderManager)
	if !ok {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	if err := obj.checkAllowedAndNoDup(map[string]bool{
		"provider_id": true, "kind": true, "type": true, "base_url": true, "api_key": true,
	}); err != nil {
		return nil, err
	}
	req := ProviderDiscoverRequest{}
	if raw, has := obj.fields["provider_id"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.ProviderID = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["kind"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.Kind = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["type"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.Type = strings.TrimSpace(v)
	}
	if raw, has := obj.fields["base_url"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		v = strings.TrimSpace(v)
		req.BaseURL = &v
	}
	if raw, has := obj.fields["api_key"]; has && !isJSONNull(raw) {
		v, ok := decodeStrictString(raw)
		if !ok {
			return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請求包含不支援的欄位或格式不正確。")
		}
		req.APIKey = v
	}

	res, err := mgr.DiscoverModels(ctx, req)
	if err != nil {
		logID := req.ProviderID
		if logID == "" {
			logID = req.Type
		}
		return nil, rt.mapProviderError(ctx, "探索 provider 模型清單失敗", logID, "取得模型清單失敗。", err)
	}
	if res.Models == nil {
		res.Models = []ProviderModel{}
	}
	return &providerDiscoverOutput{Body: res}, nil
}

// getProvider 處理 GET /api/providers/{id}：唯讀目錄資訊，找不到回 404。
func (rt *routes) getProvider(ctx context.Context, in *providerGetInput) (*providerOutput, error) {
	if err := requireScope(ctx, auth.ScopeRead); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	info, ok := rt.d.Providers.Get(ctx, in.ID, in.Kind)
	if !ok {
		return nil, newError(http.StatusNotFound, CodeNotFound, "找不到指定的 provider。")
	}
	return &providerOutput{Body: normalizeProviderInfo(info)}, nil
}

// listProviders 處理 GET /api/providers（SEC-R11）。
func (rt *routes) listProviders(ctx context.Context, _ *struct{}) (*providerListOutput, error) {
	if err := requireScope(ctx, auth.ScopeRead); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	out := &providerListOutput{}
	out.Body.Providers = rt.d.Providers.List(ctx)
	if out.Body.Providers == nil {
		out.Body.Providers = []ProviderInfo{}
	}
	for i := range out.Body.Providers {
		out.Body.Providers[i] = normalizeProviderInfo(out.Body.Providers[i])
	}
	return out, nil
}

// testProvider 處理 POST /api/providers/{id}/test（SEC-R11）。
func (rt *routes) testProvider(ctx context.Context, in *providerGetInput) (*providerTestOutput, error) {
	if err := requireScope(ctx, auth.ScopeAdmin); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	res, err := rt.d.Providers.Test(ctx, in.ID, in.Kind)
	if err == nil {
		res.OK = true
		return &providerTestOutput{Body: res}, nil
	}
	return nil, rt.mapProviderError(ctx, "測試 provider 連線失敗", in.ID, "測試連線失敗。", err)
}

// listProviderModels 處理 GET /api/providers/{id}/models（SEC-R11）。
func (rt *routes) listProviderModels(ctx context.Context, in *providerGetInput) (*providerModelsOutput, error) {
	if err := requireScope(ctx, auth.ScopeRead); err != nil {
		return nil, err
	}
	if rt.d.Providers == nil {
		return nil, newError(http.StatusNotImplemented, CodeNotImplemented, "這個功能尚未實作。")
	}
	res, err := rt.d.Providers.Models(ctx, in.ID, in.Kind)
	if err != nil {
		return nil, rt.mapProviderError(ctx, "取得 provider 模型清單失敗", in.ID, "取得模型清單失敗。", err)
	}
	if res.Models == nil {
		res.Models = []ProviderModel{}
	}
	return &providerModelsOutput{Body: res}, nil
}

func (rt *routes) mapProviderError(ctx context.Context, logMsg, id, msg string, err error) error {
	var (
		forb  *ProviderForbiddenError
		conf  *ProviderConflictError
		inUse *ProviderInUseError
		inv   *ProviderInvalidError
		pInv  *pipeline.InvalidError
		ce    *errclass.Error
	)
	switch {
	case errors.Is(err, ErrProviderNotFound):
		return newError(http.StatusNotFound, CodeNotFound, "找不到指定的 provider。")
	case errors.Is(err, ErrProviderNotTestable):
		return newError(http.StatusNotImplemented, CodeNotImplemented, "這個 provider 不提供測試連線。")
	case errors.Is(err, ErrProviderConfigFileOnly):
		return newError(http.StatusForbidden, CodeConfigFileOnly, "這個項目只能在設定檔中定義。")
	case errors.As(err, &forb):
		return newError(http.StatusForbidden, CodeForbidden, forb.Message)
	case errors.As(err, &conf):
		return newError(http.StatusConflict, CodeConflict, conf.Message)
	case errors.As(err, &inUse):
		e := newError(http.StatusConflict, CodeInUse, inUse.Message)
		e.UsedBy = inUse.UsedBy
		return e
	case errors.As(err, &inv):
		if len(inv.Fields) > 0 {
			return fieldsError(http.StatusUnprocessableEntity, CodeInvalidInput, inv.Message, inv.Fields)
		}
		return newError(http.StatusUnprocessableEntity, CodeInvalidInput, inv.Message)
	case errors.As(err, &pInv):
		return fieldsError(http.StatusUnprocessableEntity, CodeInvalidInput, pInv.Msg, pInv.Fields)
	}
	if !errors.As(err, &ce) || ce.Message == "" {
		rt.d.Log.LogAttrs(ctx, slog.LevelWarn, logMsg, slog.String("provider", id))
		return newError(http.StatusBadGateway, CodeUpstream, msg)
	}
	if ce.Class == errclass.ClassNeedsAction {
		e := newError(http.StatusConflict, CodeNeedsAction, ce.Message)
		e.Actions = ce.Actions
		return e
	}
	rt.d.Log.LogAttrs(ctx, slog.LevelWarn, logMsg, slog.String("provider", id), slog.String("class", string(ce.Class)), slog.String("detail", ce.Detail))
	return newError(http.StatusBadGateway, CodeUpstream, ce.Message)
}
