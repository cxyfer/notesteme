package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/auth"
	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/secrets"
	"github.com/cxyfer/notesteme/internal/store"
)

type stubManageProviders struct {
	fakeProviders
}

func (s stubManageProviders) ListAdmin(context.Context) []AdminProviderConfig {
	out := make([]AdminProviderConfig, 0, len(s.fakeProviders))
	for _, info := range s.fakeProviders.List(context.Background()) {
		out = append(out, AdminProviderConfig{ProviderInfo: info})
	}
	return out
}

func (s stubManageProviders) Create(_ context.Context, req ProviderCreateRequest) (AdminProviderConfig, error) {
	return AdminProviderConfig{
		ProviderInfo: ProviderInfo{
			ID: req.ID, Kind: req.Kind, Type: req.Type, DefinedIn: "database", Editable: true, Testable: true,
			Deprecations: []ProviderDeprecation{}, EnabledModels: []ProviderModel{},
		},
		Version:      1,
		ScopeVersion: 1,
	}, nil
}

func (s stubManageProviders) Update(_ context.Context, id, kind string, _ ProviderUpdateRequest) (AdminProviderConfig, error) {
	if info, ok := s.fakeProviders[id]; ok && info.Type == "command" {
		return AdminProviderConfig{}, ErrProviderConfigFileOnly
	}
	return AdminProviderConfig{
		ProviderInfo: ProviderInfo{
			ID: id, Kind: kind, Type: "openai", DefinedIn: "database", Editable: true, Testable: true,
			Deprecations: []ProviderDeprecation{}, EnabledModels: []ProviderModel{},
		},
		Version:      2,
		ScopeVersion: 2,
	}, nil
}

func (s stubManageProviders) Delete(_ context.Context, id, _, _ string) error {
	if info, ok := s.fakeProviders[id]; ok && info.Type == "command" {
		return ErrProviderConfigFileOnly
	}
	return nil
}

func (s stubManageProviders) PutModels(_ context.Context, id, kind string, _ ProviderModelsPutRequest) (AdminProviderConfig, error) {
	if info, ok := s.fakeProviders[id]; ok && info.Type == "command" {
		return AdminProviderConfig{}, ErrProviderConfigFileOnly
	}
	return AdminProviderConfig{
		ProviderInfo: ProviderInfo{
			ID: id, Kind: kind, Type: "openai", DefinedIn: "builtin", Editable: false, Testable: true,
			Deprecations: []ProviderDeprecation{}, EnabledModels: []ProviderModel{},
		},
		ScopeVersion: 1,
	}, nil
}

func (s stubManageProviders) DiscoverModels(context.Context, ProviderDiscoverRequest) (ProviderDiscoverResult, error) {
	return ProviderDiscoverResult{Kind: "llm", Models: []ProviderModel{}, LatencyMS: 5}, nil
}

// Codex #2：在實際註冊的 Huma 路由上同時驗證：
// 1) PATCH /api/providers/p1?kind=bad + {"type":"command"} 優先回 403 config_file_only（不被 Huma 提前 422 攔截）
// 2) PUT /api/providers/cmd1/models?kind=bad + {} 優先回 403 config_file_only
// 3) OpenAPI 規格仍保有 query kind enum 與具名 RequestBody schema
func TestCodex2OpenAPIQueryEnumDoesNotPreempt403(t *testing.T) {
	reg := stubManageProviders{fakeProviders: fakeProviders{
		"p1":   {ID: "p1", Kind: "llm", Type: "openai", DefinedIn: "database", Editable: true, Testable: true},
		"cmd1": {ID: "cmd1", Kind: "asr", Type: "command", DefinedIn: "config_file", Editable: false, Testable: true},
	}}
	s, mod := newProviderServer(t, reg)

	// 1) PATCH /api/providers/p1?kind=bad + {"type":"command"} → 403 config_file_only
	rec := s.do(http.MethodPatch, "/api/providers/p1?kind=bad", `{"type":"command"}`, mod)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PATCH kind=bad + type=command: status=%d body=%s，預期 403", rec.Code, rec.Body.String())
	}
	if e := decodeError(t, rec.Body.Bytes()); e.Code != CodeConfigFileOnly {
		t.Fatalf("PATCH code=%q，預期 %q", e.Code, CodeConfigFileOnly)
	}

	// 2) PUT /api/providers/cmd1/models?kind=bad + {} → 403 config_file_only
	rec = s.do(http.MethodPut, "/api/providers/cmd1/models?kind=bad", `{}`, mod)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT cmd1/models kind=bad: status=%d body=%s，預期 403", rec.Code, rec.Body.String())
	}
	if e := decodeError(t, rec.Body.Bytes()); e.Code != CodeConfigFileOnly {
		t.Fatalf("PUT models code=%q，預期 %q", e.Code, CodeConfigFileOnly)
	}

	// 3) 確認 OpenAPI JSON 仍包含 query kind enum（文件端複製 schema 生效）
	specBytes, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(specBytes, &doc); err != nil {
		t.Fatal(err)
	}
	paths := doc["paths"].(map[string]any)
	checkQueryEnum := func(path, method string) {
		t.Helper()
		op := paths[path].(map[string]any)[method].(map[string]any)
		params := op["parameters"].([]any)
		for _, p := range params {
			pm := p.(map[string]any)
			if pm["in"] == "query" && pm["name"] == "kind" {
				sch := pm["schema"].(map[string]any)
				if _, ok := sch["enum"]; !ok {
					t.Errorf("OpenAPI %s %s query kind 缺少 enum", method, path)
				}
				return
			}
		}
		t.Errorf("OpenAPI %s %s 缺少 query kind 參數", method, path)
	}
	checkQueryEnum("/api/providers/{id}", "patch")
	checkQueryEnum("/api/providers/{id}/models", "put")
	checkQueryEnum("/api/providers/{id}", "delete")
}

// 驗證受控解碼、middleware 順序（humaRequireScope 優先於 humaRequireProviders）、256 KiB 上限、
// 重複鍵／大寫欄名／未知欄位與零明文 api_key 回顯（含 slog buffer）。
func TestProviderControlledDecoderSecurityAndMiddlewareOrder(t *testing.T) {
	const secretKey = "sk-NEVER-LEAK-THIS-PLAINTEXT-99999"

	var logBuf bytes.Buffer
	clk := clock.NewFake(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := auth.New(auth.Config{Store: st, Clock: clk, Params: auth.TestParams})
	if err := svc.EnsurePassword(context.Background(), "pw"); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// 1) Providers == nil 時，缺少 admin scope 的 token 仍必先回 403 required_scope（非 501）
	hNil := New(Deps{Store: st, Auth: svc, Clock: clk, Log: logger, Providers: nil})
	readTokRes, err := svc.CreateToken(context.Background(), "reader", []string{auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	readTok := readTokRes.Token
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/providers", `{"id":"p1","kind":"llm","type":"openai"}`},
		{http.MethodPatch, "/api/providers/p1", `{"base_url":"https://a.example.com/v1"}`},
		{http.MethodDelete, "/api/providers/p1", ``},
		{http.MethodPut, "/api/providers/p1/models", `{"enabled_models":[]}`},
		{http.MethodPost, "/api/providers/discover-models", `{"kind":"llm","type":"openai"}`},
		{http.MethodGet, "/api/settings/providers", ``},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+readTok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		hNil.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s（Providers=nil, read token）status=%d body=%s，預期 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if e := decodeError(t, rec.Body.Bytes()); e.RequiredScope != auth.ScopeAdmin {
			t.Errorf("%s %s required_scope=%q，預期 admin", tc.method, tc.path, e.RequiredScope)
		}
	}

	// 2) 掛上 stubManageProviders 測 256 KiB 邊界、重複鍵、大寫欄名、未知欄位與零明文 key 洩漏
	reg := stubManageProviders{fakeProviders: fakeProviders{
		"p1": {ID: "p1", Kind: "llm", Type: "openai", DefinedIn: "database", Editable: true, Testable: true, Deprecations: []ProviderDeprecation{}, EnabledModels: []ProviderModel{}},
	}}
	h := New(Deps{Store: st, Auth: svc, Clock: clk, Log: logger, Providers: reg})
	adminTokRes, err := svc.CreateToken(context.Background(), "admin", []string{auth.ScopeAdmin, auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	adminTok := adminTokRes.Token
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), secretKey) {
			t.Errorf("%s %s 回應 body 洩漏明文 api_key！body=%s", method, path, rec.Body.String())
		}
		return rec
	}

	// 恰好 256 KiB（262144 bytes）通過大小檢查（不回 413）
	prefix := `{"id":"p1","kind":"llm","type":"openai","api_key":"` + secretKey + `","base_url":"`
	suffix := `"}`
	exactPad := strings.Repeat("a", (256<<10)-len(prefix)-len(suffix))
	if rec := call(http.MethodPost, "/api/providers", prefix+exactPad+suffix); rec.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("恰好 256 KiB 不應回 413，得到 %d %s", rec.Code, rec.Body.String())
	}
	// 256 KiB + 1 byte 回 413
	overPad := exactPad + "a"
	if rec := call(http.MethodPost, "/api/providers", prefix+overPad+suffix); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("256 KiB + 1 應回 413，得到 %d %s", rec.Code, rec.Body.String())
	}

	// 重複鍵、大寫欄名、未知欄位回 422；非法 JSON 語法回 400；皆不得回顯 secretKey
	badBodies := []struct {
		name, body string
		wantStatus int
	}{
		{"duplicate key", `{"id":"p1","id":"p2","kind":"llm","type":"openai","api_key":"` + secretKey + `"}`, http.StatusUnprocessableEntity},
		{"uppercase field", `{"id":"p1","kind":"llm","Type":"openai","api_key":"` + secretKey + `"}`, http.StatusUnprocessableEntity},
		{"unknown field", `{"id":"p1","kind":"llm","type":"openai","extra":1,"api_key":"` + secretKey + `"}`, http.StatusUnprocessableEntity},
		{"malformed json", `{"id":"p1","api_key":"` + secretKey, http.StatusBadRequest},
	}
	for _, tc := range badBodies {
		rec := call(http.MethodPost, "/api/providers", tc.body)
		if rec.Code != tc.wantStatus {
			t.Errorf("%s: status=%d body=%s，預期 %d", tc.name, rec.Code, rec.Body.String(), tc.wantStatus)
		}
	}
	if strings.Contains(logBuf.String(), secretKey) {
		t.Fatalf("slog buffer 洩漏明文 api_key！log=%s", logBuf.String())
	}

	// 3) Read DTO 禁欄位斷言：GET /api/providers 與 GET /api/providers/p1 絕不含 admin 專屬欄位
	forbiddenKeys := []string{"base_url", "rpm", "tpm", "default_model", "has_api_key", "api_key_last4", "has_env_key", "version", "scope_version", "api_key"}
	for _, path := range []string{"/api/providers", "/api/providers/p1"} {
		rec := call(http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		for _, k := range forbiddenKeys {
			if strings.Contains(raw, `"`+k+`"`) {
				t.Errorf("read 端點 %s 不可包含 admin 欄位 %q：%s", path, k, raw)
			}
		}
	}
}

// Codex #7：GET /api/items/{id}/effective-providers 完整契約（403、404 not_found、404 in_trash、缺少 profile 404、nil pipeline 500、正常 D5 合成與 OpenAPI 具名 DTO）。
func TestCodex7ItemEffectiveProvidersContract(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := auth.New(auth.Config{Store: st, Clock: clk, Params: auth.TestParams})
	if err := svc.EnsurePassword(context.Background(), "pw"); err != nil {
		t.Fatal(err)
	}
	readTokRes, _ := svc.CreateToken(context.Background(), "reader", []string{auth.ScopeRead}, nil)
	ingestTokRes, _ := svc.CreateToken(context.Background(), "ingester", []string{auth.ScopeIngest}, nil)
	readTok, ingestTok := readTokRes.Token, ingestTokRes.Token

	discardLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	// 1) nil pipeline → 500
	hNil := New(Deps{Store: st, Auth: svc, Clock: clk, Log: discardLog, Pipeline: nil})
	req := httptest.NewRequest(http.MethodGet, "/api/items/yt:abc123xxxxx/effective-providers", nil)
	req.Header.Set("Authorization", "Bearer "+readTok)
	rec := httptest.NewRecorder()
	hNil.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("nil pipeline status=%d body=%s，預期 500", rec.Code, rec.Body.String())
	}

	// 2) 真實 pipeline 測試完整錯誤與成功契約
	pipe := pipeline.New(pipeline.Deps{Store: st, Clock: clk})
	h := New(Deps{Store: st, Auth: svc, Clock: clk, Log: discardLog, Pipeline: pipe})

	call := func(tok, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 缺 read scope → 403（優先於 item 存在檢查）
	if w := call(ingestTok, "/api/items/no-such/effective-providers"); w.Code != http.StatusForbidden {
		t.Fatalf("缺 read scope status=%d，預期 403", w.Code)
	}
	// 缺少 item → 404 not_found
	if w := call(readTok, "/api/items/yt:missing1234/effective-providers"); w.Code != http.StatusNotFound || decodeError(t, w.Body.Bytes()).Code != CodeNotFound {
		t.Fatalf("missing item status=%d body=%s，預期 404 not_found", w.Code, w.Body.String())
	}

	// 建立兩部影音（一部正常含 item override，一部軟刪）
	var okItemID, trashItemID string
	err = st.Tx(context.Background(), func(r *store.Repo) error {
		it1, _, err := r.InsertItemIfAbsent(context.Background(), store.NewItem{
			Platform:   "youtube",
			ExternalID: "ok123456789",
			URL:        "https://www.youtube.com/watch?v=ok123456789",
			Overrides:  json.RawMessage(`{"stages":{"correct":{"executor":"api","provider":"openai","model":"gpt-4.1"}}}`),
			UntilStage: "publish",
		})
		if err != nil {
			return err
		}
		okItemID = it1.ID
		it2, _, err := r.InsertItemIfAbsent(context.Background(), store.NewItem{
			Platform:   "youtube",
			ExternalID: "tr123456789",
			URL:        "https://www.youtube.com/watch?v=tr123456789",
			UntilStage: "publish",
		})
		if err != nil {
			return err
		}
		trashItemID = it2.ID
		_, _, err = r.TrashItem(context.Background(), trashItemID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// 軟刪 item → 404 in_trash
	if w := call(readTok, "/api/items/"+trashItemID+"/effective-providers"); w.Code != http.StatusNotFound || decodeError(t, w.Body.Bytes()).Code != CodeInTrash {
		t.Fatalf("trashed item status=%d body=%s，預期 404 in_trash", w.Code, w.Body.String())
	}
	// 指定不存在的 profile → 404 not_found
	if w := call(readTok, "/api/items/"+okItemID+"/effective-providers?profile=no-such"); w.Code != http.StatusNotFound || decodeError(t, w.Body.Bytes()).Code != CodeNotFound {
		t.Fatalf("missing profile status=%d body=%s，預期 404 not_found", w.Code, w.Body.String())
	}
	// 正常回傳 D5 合成結果（含 item override）
	w := call(readTok, "/api/items/"+okItemID+"/effective-providers")
	if w.Code != http.StatusOK {
		t.Fatalf("valid effective-providers status=%d body=%s", w.Code, w.Body.String())
	}
	var out ItemEffectiveProvidersResult
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Profile != "default" || out.Stages["correct"].Provider != "openai" || out.Stages["correct"].Model != "gpt-4.1" {
		t.Fatalf("effective-providers = %+v", out)
	}
}

// Round 1 Fix #9 & #10：
//   - PUT /api/settings/services 遇到壞 JSON（400）或非物件頂層（422）絕不回顯明文金鑰與 details[]；
//   - POST/PATCH /api/providers 拒絕字串型別 rpm/tpm（422），且重複 "type" 鍵無法遮蓋先出現的 "command"（403 config_file_only）。
func TestRound1APIHardeningServicesAndDecoder(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := auth.New(auth.Config{Store: st, Clock: clk, Params: auth.TestParams})
	if err := svc.EnsurePassword(context.Background(), "pw"); err != nil {
		t.Fatal(err)
	}
	adminTokRes, err := svc.CreateToken(context.Background(), "admin", []string{auth.ScopeAdmin, auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	adminTok := adminTokRes.Token
	reg := stubManageProviders{fakeProviders: fakeProviders{
		"p1": {ID: "p1", Kind: "llm", Type: "openai", DefinedIn: "database", Editable: true, Testable: true, Deprecations: []ProviderDeprecation{}, EnabledModels: []ProviderModel{}},
	}}
	kr, err := secrets.Open(context.Background(), st, "test-master-key", secrets.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	pipe := pipeline.New(pipeline.Deps{Store: st, Clock: clk})
	h := New(Deps{
		Store:     st,
		Auth:      svc,
		Clock:     clk,
		Log:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Providers: reg,
		Services:  secrets.NewServices(st, kr),
		Pipeline:  pipe,
	})

	const secret = "sk-NEVER-ECHO-IN-400-OR-422-SECRET"
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("%s %s 回應洩漏明文金鑰！body=%s", method, path, rec.Body.String())
		}
		return rec
	}

	// Fix #9：PUT /api/settings/services 壞 JSON → 400、頂層陣列 → 422，皆不含 secret 與 details[]
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"malformed json", `{"providers":{"openai":{"api_key":"` + secret, http.StatusBadRequest},
		{"trailing garbage", `{"providers":{}} "` + secret + `"`, http.StatusBadRequest},
		{"non-object array", `["` + secret + `"]`, http.StatusUnprocessableEntity},
		{"non-object string", `"` + secret + `"`, http.StatusUnprocessableEntity},
		{"unknown provider key", `{"providers":{"` + secret + `":{"api_key":"x"}}}`, http.StatusUnprocessableEntity},
	} {
		rec := call(http.MethodPut, "/api/settings/services", tc.body)
		if rec.Code != tc.want {
			t.Errorf("PUT /api/settings/services (%s): status=%d body=%s，預期 %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
		if strings.Contains(rec.Body.String(), `"details"`) {
			t.Errorf("PUT /api/settings/services (%s): 不可回傳 Huma details[]：%s", tc.name, rec.Body.String())
		}
	}

	// Round 2 M5：/api/settings/services 超過 256 KiB 回 413，但其他區段（如 language）仍維持 1 MiB 上限
	over256K := `{"providers":{"openai":{"api_key":"` + strings.Repeat("x", 260*1024) + `"}}}`
	if rec := call(http.MethodPut, "/api/settings/services", over256K); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("PUT /api/settings/services > 256 KiB: status=%d，預期 413", rec.Code)
	}
	over256KLang := `{"targets":["zh-Hant"],"padding":"` + strings.Repeat("a", 270*1024) + `"}`
	if rec := call(http.MethodPut, "/api/settings/language", over256KLang); rec.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("PUT /api/settings/language 270 KiB 不應回 413，得到 %d %s", rec.Code, rec.Body.String())
	}

	// Fix #10：字串 rpm/tpm 必須回 422，不可靜默轉型
	for _, body := range []string{
		`{"id":"p2","kind":"llm","type":"openai","rpm":"60"}`,
		`{"id":"p2","kind":"llm","type":"openai","tpm":"1000"}`,
	} {
		rec := call(http.MethodPost, "/api/providers", body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("POST /api/providers (%s): status=%d body=%s，預期 422", body, rec.Code, rec.Body.String())
		}
	}

	// Fix #10：重複 "type" 鍵不可用後鍵遮蔽先出現的 "command"（POST 與 PATCH 皆必須先回 403 config_file_only）
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/providers", `{"id":"x","kind":"llm","type":"command","type":"openai"}`},
		{http.MethodPatch, "/api/providers/p1?kind=llm", `{"type":"command","type":"openai"}`},
		{http.MethodPost, "/api/providers/discover-models", `{"kind":"llm","type":"command","type":"openai"}`},
	} {
		rec := call(tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden || decodeError(t, rec.Body.Bytes()).Code != CodeConfigFileOnly {
			t.Errorf("%s %s 重複 type 含 command: status=%d body=%s，預期 403 config_file_only", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
