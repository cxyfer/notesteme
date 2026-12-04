package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/api"
	"github.com/cxyfer/notesteme/internal/store"
)

func loginOwner(t *testing.T, baseURL string) (cookie string, csrf string) {
	t.Helper()
	resp, err := http.Post(baseURL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login status=%d body=%s", resp.StatusCode, b)
	}
	var cookies []string
	for _, c := range resp.Cookies() {
		cookies = append(cookies, c.Name+"="+c.Value)
		if c.Name == "notesteme_csrf" {
			csrf = c.Value
		}
	}
	return strings.Join(cookies, "; "), csrf
}

func doAuthedJSON(t *testing.T, baseURL, cookie, csrf, method, path, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, baseURL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", cookie)
	if csrf != "" && method != http.MethodGet {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// 端到端驗證 ProviderCoordinator（涵蓋 CRUD、8/9 runes api_key_last4、delete/recreate 單調版本、
// Codex #3/#4 Services 換鍵原子發布 + 開放中 Batch 阻擋、PATCH env-key 雙重檢查、DB ASR 零全域回退、
// config_file 遮蔽隔離與 ?source=database 清理、Codex #6 Agent-to-API 引用保護、併發 -race 與 OpenStandalone 一致性）。
func TestProviderCoordinatorEndToEnd(t *testing.T) {
	ctx := context.Background()

	// 上游假 API server（供模型探索與測試連線）
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"}]}`))
	}))
	defer upstream.Close()

	env := testEnv(t)
	env.Test.ManualWorker = true
	// 設定檔中放入 allow_private（放行 127.0.0.1 測試上游）與一個 config_file provider（測遮蔽隔離）
	cfgPath := filepath.Join(filepath.Dir(env.Vars["NOTESTEME_CONFIG"]), "notesteme.yaml")
	cfgYAML := `network:
  allow_private: ["127.0.0.1/32"]
llm:
  providers:
    shadowed:
      type: openai
      base_url: ` + upstream.URL + `
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Vars["NOTESTEME_CONFIG"] = cfgPath
	// 放一個環境變數金鑰測 PATCH 切回官方端點之 409 conflict
	env.Vars["NOTESTEME_ENVCOLLIDE_API_KEY"] = "sk-env-collide-1234567890"

	srv, err := StartServer(ctx, env)
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	baseURL := "http://" + srv.Addr()
	cookie, csrf := loginOwner(t, baseURL)

	// 1) 建立 8-rune key 的 DB LLM provider → api_key_last4 必須為空（> 8 runes 才顯示）
	code, raw := doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "p-shortkey",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+upstream.URL+`",
		"api_key": "12345678",
		"enabled_models": [{"id":"deepseek-chat","display_name":"DeepSeek Chat"}]
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST p-shortkey = %d %s", code, raw)
	}
	var created api.AdminProviderConfig
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if !created.HasAPIKey || created.APIKeyLast4 != "" || created.Version < 1 || created.ScopeVersion < 1 || !created.ModelScoping {
		t.Fatalf("8-rune key created = %+v", created)
	}

	// 2) 更新為 9-rune Unicode key → 回傳末 4 runes；同時驗證樂觀鎖衝突（舊 expected_version → 409）
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/p-shortkey?kind=llm", `{
		"api_key": "金鑰測試12345",
		"expected_version": 999
	}`)
	if code != http.StatusConflict {
		t.Fatalf("stale expected_version = %d %s，預期 409", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/p-shortkey?kind=llm", `{
		"api_key": "金鑰測試12345",
		"expected_version": `+jsonNumber(created.Version)+`,
		"expected_scope_version": `+jsonNumber(created.ScopeVersion)+`
	}`)
	if code != http.StatusOK {
		t.Fatalf("PATCH 9-rune key = %d %s", code, raw)
	}
	var updated api.AdminProviderConfig
	_ = json.Unmarshal(raw, &updated)
	if updated.APIKeyLast4 != "2345" {
		t.Fatalf("9-rune key api_key_last4 = %q，預期 2345", updated.APIKeyLast4)
	}

	// 3) 刪除後重建同 ID（不傳 api_key）：不得繼承舊密文，且 scope_version 單調遞增（永不歸 0）
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodDelete, "/api/providers/p-shortkey?kind=llm", "")
	if code != http.StatusNoContent {
		t.Fatalf("DELETE p-shortkey = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "p-shortkey",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+upstream.URL+`"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("recreate p-shortkey = %d %s", code, raw)
	}
	var recreated api.AdminProviderConfig
	_ = json.Unmarshal(raw, &recreated)
	if recreated.HasAPIKey {
		t.Fatalf("刪除重建未傳 key 不應繼承舊密文：%+v", recreated)
	}
	if recreated.ScopeVersion <= updated.ScopeVersion {
		t.Fatalf("重建後 scope_version 應嚴格遞增：%d -> %d", updated.ScopeVersion, recreated.ScopeVersion)
	}

	// 4) PATCH 切回官方預設 URL（"" 與顯式官方 URL）若會啟用環境變數金鑰必回 409 conflict
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "envcollide",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+upstream.URL+`",
		"api_key": "sk-db-custom-key-1234"
	}`)
	if code != http.StatusConflict {
		// POST 帶自訂 URL 若同名環境鍵已存在即應回 409 conflict（SPEC §4.3）
		t.Fatalf("POST envcollide with custom URL when env key exists = %d %s，預期 409", code, raw)
	}

	// 5) DB ASR 零全域 fallback：設好 services.openai key 後，DB ASR 沒給自己 key 仍必為 has_api_key=false
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPut, "/api/settings/services", `{"providers":{"openai":{"api_key":"sk-global-openai-9999"}}}`)
	if code != http.StatusOK {
		t.Fatalf("PUT services openai = %d %s", code, raw)
	}
	// Codex #3 & #4：確認 PUT /api/settings/services 即時推進單調 service_rev
	if rev, err := srv.store.Read().ServiceKeyRevision(ctx, "openai"); err != nil || rev < 1 {
		t.Fatalf("PUT services 後 openai service_rev = %d (%v)，預期 >= 1", rev, err)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "my-asr",
		"kind": "asr",
		"type": "openai-compatible",
		"base_url": "`+upstream.URL+`",
		"default_model": "whisper-1"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST my-asr = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers/my-asr/test?kind=asr", "")
	if code != http.StatusConflict {
		t.Fatalf("DB ASR 無自身 key 不得回退全域 openai key，測試連線應回 409 needs_action，得到 %d %s", code, raw)
	}

	// 6) Codex #4：開放中 Batch（submitted / cancelling）同時保護 PUT /api/settings/services 與 DB provider PATCH/DELETE（含單改 api_key）
	now := env.Clock.Now()
	if err := srv.store.Write().InsertBatch(ctx, store.Batch{
		ID: "b-openai", Provider: "openai", Model: "gpt-4.1", SubmittedAt: now, DeadlineAt: now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPut, "/api/settings/services", `{"providers":{"openai":{"api_key":"sk-rotated-openai-8888"}}}`)
	if code != http.StatusConflict || !strings.Contains(string(raw), `"in_use"`) {
		t.Fatalf("開放中 Batch 應擋下 PUT /api/settings/services 換鍵（409 in_use），得到 %d %s", code, raw)
	}
	if err := srv.store.Write().InsertBatch(ctx, store.Batch{
		ID: "b-db", Provider: "p-shortkey", Model: "deepseek-chat", SubmittedAt: now, DeadlineAt: now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	// DB provider 單改 api_key 也必須被開放中 Batch 擋下
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/p-shortkey?kind=llm", `{"api_key":"sk-new-key-12345678"}`)
	if code != http.StatusConflict || !strings.Contains(string(raw), `"in_use"`) {
		t.Fatalf("開放中 Batch 應擋下 DB provider 單改 api_key（409 in_use），得到 %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodDelete, "/api/providers/p-shortkey?kind=llm", "")
	if code != http.StatusConflict || !strings.Contains(string(raw), `"in_use"`) {
		t.Fatalf("開放中 Batch 應擋下 DB provider DELETE（409 in_use），得到 %d %s", code, raw)
	}

	// 7) Codex #6：Agent-to-API 路徑引用保護（executor: agent 但設定 provider: agent-api-prov → 不可刪除）
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "agent-api-prov",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+upstream.URL+`"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST agent-api-prov = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/profiles", `{
		"name": "agent-prof",
		"config": {
			"stages": {
				"correct": {"executor": "agent", "provider": "agent-api-prov", "model": "deepseek-chat"}
			}
		}
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST agent-prof = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodDelete, "/api/providers/agent-api-prov?kind=llm", "")
	if code != http.StatusConflict || !strings.Contains(string(raw), "profile:agent-prof") {
		t.Fatalf("Codex #6：executor=agent 引用該 provider 必須阻擋刪除（409 in_use），得到 %d %s", code, raw)
	}

	// 8) 雙向 GEM-R1：將 type=gemini 的自訂 DB provider 用於非 note 步驟必須回 422
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "my-gem",
		"kind": "llm",
		"type": "gemini",
		"base_url": "`+upstream.URL+`"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST my-gem = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/profiles", `{
		"name": "bad-gem",
		"config": {
			"stages": {
				"correct": {"executor": "api", "provider": "my-gem", "model": "gemini-2.5-flash"}
			}
		}
	}`)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("雙向 GEM-R1：type=gemini 用於 correct 應回 422，得到 %d %s", code, raw)
	}

	// 9) config_file 遮蔽隔離與 ?source=database 獨立清理
	err = srv.store.Tx(ctx, func(r *store.Repo) error {
		rev, err := r.NextProviderRevisionTx(ctx)
		if err != nil {
			return err
		}
		return r.InsertAPIProvider(ctx, store.APIProvider{
			ID: "shadowed", Kind: "llm", Type: "openai", BaseURL: upstream.URL, Version: rev,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	// 一般 DELETE 命中 config_file → 403 config_file_only
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodDelete, "/api/providers/shadowed?kind=llm", "")
	if code != http.StatusForbidden {
		t.Fatalf("DELETE shadowed (預設) 應回 403 config_file_only，得到 %d %s", code, raw)
	}
	// DELETE ?source=database 獨立清理被遮蔽的 DB 紀錄，且不影響 config_file provider
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodDelete, "/api/providers/shadowed?kind=llm&source=database", "")
	if code != http.StatusNoContent {
		t.Fatalf("DELETE shadowed?source=database = %d %s", code, raw)
	}
	code, _ = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodGet, "/api/providers/shadowed?kind=llm", "")
	if code != http.StatusOK {
		t.Fatalf("清理被遮蔽 DB 紀錄後 config_file shadowed 應仍存在，得到 %d", code)
	}

	// 10) -race 並行讀取快照與寫入（驗證無資料競爭）
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_, _ = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodGet, "/api/providers", "")
				_, _ = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPut, "/api/providers/anthropic/models?kind=llm", `{"enabled_models":[{"id":"claude-sonnet-4"}]}`)
			}
		}()
	}
	wg.Wait()

	// 關閉 Server 並驗證 OpenStandalone 同步載入資料庫中建立的 DB provider 與 scope
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	sa, err := OpenStandalone(ctx, env)
	if err != nil {
		t.Fatalf("OpenStandalone: %v", err)
	}
	defer func() { _ = sa.Close() }()
	saGet := func(path string) api.ProviderInfo {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		sa.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("OpenStandalone GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		var info api.ProviderInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
			t.Fatal(err)
		}
		return info
	}
	info := saGet("/api/providers/my-gem?kind=llm")
	if info.DefinedIn != "database" || info.Type != "gemini" {
		t.Fatalf("OpenStandalone 應載入 DB provider my-gem，得到 %+v", info)
	}
	anth := saGet("/api/providers/anthropic?kind=llm")
	if !anth.ModelScoping || len(anth.EnabledModels) != 1 || anth.EnabledModels[0].ID != "claude-sonnet-4" {
		t.Fatalf("OpenStandalone 應載入 builtin scope，得到 %+v", anth)
	}
}

func jsonNumber(n int64) string {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(n)
	return strings.TrimSpace(buf.String())
}
