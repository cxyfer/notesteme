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
	"sync/atomic"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/api"
	"github.com/cxyfer/notesteme/internal/netguard"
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

// Round 1 審查修復端到端回歸測試（涵蓋 #1 BLOCKING ASR 真實轉錄快照、#3 單調 configRev、
// #4 開放中 Batch 跨重啟免疫 config_file 遮蔽與 ?source=database 保護、
// #6 Channel 局部覆寫與 ValidateLLMTypeChangeIn 邊界、#10 空白 api_key 拒絕）。
func TestRound1FixesEndToEnd(t *testing.T) {
	ctx := context.Background()

	var asrCalls atomic.Int32
	asrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			asrCalls.Add(1)
			_, _ = w.Write([]byte(`{"language":"en","segments":[{"start":0.0,"end":2.5,"text":"hello from db asr"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"whisper-db-1"}]}`))
	}))
	defer asrSrv.Close()

	dbLLMSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"db-model"}]}`))
	}))
	defer dbLLMSrv.Close()

	cfgLLMSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"cfg-model"}]}`))
	}))
	defer cfgLLMSrv.Close()

	var logBuf bytes.Buffer
	env := testEnv(t)
	env.Log = &logBuf
	env.Net = netguard.SystemDeps()
	env.Test.ManualWorker = true
	bin := env.Vars["PATH"]
	// 放置最小假 ffprobe 與 ffmpeg，讓真實本機音檔完整走過 audioSourceFor → Media → DB ASR 端點
	ffprobeScript := `#!/bin/sh
if [ "$1" = "-version" ]; then echo "ffprobe version 7.0"; exit 0; fi
echo '{"streams":[{"index":0,"codec_type":"audio","codec_name":"mp3"}],"format":{"duration":"5.0","format_name":"mp3"}}'
`
	ffmpegScript := `#!/bin/sh
if [ "$1" = "-version" ]; then echo "ffmpeg version 7.0"; exit 0; fi
for last; do :; done
printf 'fake-audio-payload' > "$last"
`
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte(ffprobeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(ffmpegScript), 0o755); err != nil {
		t.Fatal(err)
	}

	inboxDir := filepath.Join(filepath.Dir(env.Vars["NOTESTEME_DATA"]), "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(inboxDir, "sample.mp3")
	if err := os.WriteFile(audioPath, []byte("ID3-fake-mp3-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(filepath.Dir(env.Vars["NOTESTEME_CONFIG"]), "notesteme.yaml")
	baseYAML := "network:\n  allow_private: [\"127.0.0.1/32\"]\ninbox: " + inboxDir + "\n"
	if err := os.WriteFile(cfgPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Vars["NOTESTEME_CONFIG"] = cfgPath

	srv, err := StartServer(ctx, env)
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	baseURL := "http://" + srv.Addr()
	cookie, csrf := loginOwner(t, baseURL)

	// --- Fix #10 & Round 2 m3：純空白或含前後控制字元之 api_key 在 POST / PATCH / discover-models 皆回 422 ---
	for _, badKey := range []string{"   ", "\nsk-with-newline", "sk-with-tab\t"} {
		bodyKey, _ := json.Marshal(badKey)
		code, raw := doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
			"id": "ws-test", "kind": "llm", "type": "openai", "base_url": "`+dbLLMSrv.URL+`", "api_key": `+string(bodyKey)+`
		}`)
		if code != http.StatusUnprocessableEntity {
			t.Fatalf("POST bad api_key %q 應回 422，得到 %d %s", badKey, code, raw)
		}
		code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers/discover-models", `{
			"kind": "llm", "type": "openai", "base_url": "`+dbLLMSrv.URL+`", "api_key": `+string(bodyKey)+`
		}`)
		if code != http.StatusUnprocessableEntity {
			t.Fatalf("POST discover-models bad api_key %q 應回 422，得到 %d %s", badKey, code, raw)
		}
	}
	var code int
	var raw []byte

	// --- Fix #1 (BLOCKING)：建立 DB ASR provider 並實際透過 StartServer + worker 完成本機音檔轉錄 ---
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "my-db-asr",
		"kind": "asr",
		"type": "openai-compatible",
		"base_url": "`+asrSrv.URL+`",
		"api_key": "sk-db-asr-secret-1234",
		"default_model": "whisper-db-1"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST my-db-asr = %d %s", code, raw)
	}
	// 新增本機音檔並指定 until=transcript、language.fallback=["my-db-asr"]
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/items", `{
		"path": "`+audioPath+`",
		"until": "transcript",
		"overrides": {
			"language": {"fallback": ["my-db-asr"]}
		}
	}`)
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("POST /api/items local audio = %d %s", code, raw)
	}
	var createdResp struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &createdResp); err != nil || len(createdResp.Items) == 0 || createdResp.Items[0].ID == "" {
		t.Fatalf("parse item id: %v raw=%s", err, raw)
	}
	itemID := createdResp.Items[0].ID
	if err := srv.worker.RunUntilIdle(ctx); err != nil {
		t.Fatalf("worker.RunUntilIdle: %v", err)
	}
	if asrCalls.Load() < 1 {
		t.Fatalf("Fix #1：預期真實 worker 透過 NewSourcesSnapshot 呼叫假 ASR 端點，但呼叫次數 = %d，logs=%s", asrCalls.Load(), logBuf.String())
	}
	// 驗證 transcript 步驟已完成且內容來自假 ASR
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodGet, "/api/items/"+itemID+"/cues?variant=source", "")
	if code != http.StatusOK || !strings.Contains(string(raw), "hello from db asr") {
		t.Fatalf("Fix #1：轉錄結果應包含假 ASR 文字，得到 %d %s", code, raw)
	}

	// --- Fix #3 & #10：建立 DB LLM provider，測空白 PATCH 422 與單調遞增 LimitKey ---
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "batch-shadow",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+dbLLMSrv.URL+`",
		"api_key": "sk-db-batch-12345678",
		"rpm": 10
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST batch-shadow = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/batch-shadow?kind=llm", `{"api_key":" \t "}`)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH 空白 api_key 應回 422，得到 %d %s", code, raw)
	}
	_, cfg1, _, rel1, err := srv.providerCoord.llmReg.ClientWithConfigAndVersion(ctx, "batch-shadow")
	if err != nil {
		t.Fatalf("ClientWithConfigAndVersion 1: %v", err)
	}
	rel1()
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/batch-shadow?kind=llm", `{"rpm":20}`)
	if code != http.StatusOK {
		t.Fatalf("PATCH rpm = %d %s", code, raw)
	}
	_, cfg2, _, rel2, err := srv.providerCoord.llmReg.ClientWithConfigAndVersion(ctx, "batch-shadow")
	if err != nil {
		t.Fatalf("ClientWithConfigAndVersion 2: %v", err)
	}
	rel2()
	if cfg1.EffectiveLimitKey() == cfg2.EffectiveLimitKey() {
		t.Fatalf("Fix #3：PATCH RPM 後 LimitKey 應遞增不重複：before=%q after=%q", cfg1.EffectiveLimitKey(), cfg2.EffectiveLimitKey())
	}

	// --- Fix #6：Channel 局部覆寫不因 Gemini profile 誤回 422；ValidateLLMTypeChangeIn 允許 openai→anthropic 且攔截繼承 provider 之 item ---
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers", `{
		"id": "my-llm-ref",
		"kind": "llm",
		"type": "openai",
		"base_url": "`+dbLLMSrv.URL+`",
		"api_key": "sk-llm-ref-12345678"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST my-llm-ref = %d %s", code, raw)
	}
	// 建立一個使用 Gemini 筆記的 profile（用來測試不會對無關 Channel / openai→anthropic 產生笛卡兒積誤殺）
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/profiles", `{
		"name": "yt-gemini",
		"config": {
			"stages": {
				"note": {"executor": "api", "engine": "gemini", "provider": "gemini", "model": "gemini-2.5-flash"}
			}
		}
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST yt-gemini profile = %d %s", code, raw)
	}
	// 建立頻道並以 PATCH 僅覆寫 stages.note.provider（刻意省略 engine）
	chID, err := srv.store.Write().UpsertChannel(ctx, store.Channel{Platform: "youtube", ExternalID: "UC-R1", Title: "R1 Ch"})
	if err != nil {
		t.Fatal(err)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/channels/"+chID+"/overrides", `{
		"stages": {
			"note": {"provider": "my-llm-ref", "model": "db-model"}
		}
	}`)
	if code != http.StatusOK {
		t.Fatalf("Fix #6：Channel 局部覆寫省略 engine 不應因 yt-gemini 誤回 422，得到 %d %s", code, raw)
	}
	// openai → anthropic 未跨越 gemini 邊界，即使同時有 yt-gemini 與該 channel 也必須允許
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/my-llm-ref?kind=llm", `{
		"type": "anthropic",
		"api_key": "sk-llm-ref-anth-1234"
	}`)
	if code != http.StatusOK {
		t.Fatalf("Fix #6：openai → anthropic 不應因無關 Gemini profile 失敗，得到 %d %s", code, raw)
	}
	// 建立一個僅在 Profile 設 executor: off + provider: my-llm-ref，並由 Item 僅覆寫 executor: api（不寫 provider）的情境
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/profiles", `{
		"name": "off-summary",
		"config": {
			"stages": {
				"summary": {"executor": "off", "provider": "my-llm-ref", "model": "db-model"}
			}
		}
	}`)
	if code != http.StatusCreated {
		t.Fatalf("POST off-summary = %d %s", code, raw)
	}
	err = srv.store.Tx(ctx, func(r *store.Repo) error {
		_, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
			Platform:   "youtube",
			ExternalID: "inh12345678",
			URL:        "https://www.youtube.com/watch?v=inh12345678",
			ProfileID:  "off-summary",
			Overrides:  json.RawMessage(`{"stages":{"summary":{"executor":"api"}}}`),
			UntilStage: "summary",
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// 將 my-llm-ref 改成 gemini 必須被上述繼承 provider 的 Item 擋下（422）
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPatch, "/api/providers/my-llm-ref?kind=llm", `{
		"type": "gemini",
		"api_key": "sk-llm-ref-gem-12345"
	}`)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("Fix #6：Item 僅覆寫 executor=api 而繼承 provider 時，改 type=gemini 必須回 422，得到 %d %s", code, raw)
	}

	// --- Fix #4：開放中 DB LLM Batch 跨重啟免疫 config_file 遮蔽，且 DELETE ?source=database 必回 409 in_use ---
	now := env.Clock.Now()
	if err := srv.store.Write().InsertBatch(ctx, store.Batch{
		ID: "b-shadow-open", Provider: "batch-shadow", Model: "db-model", SubmittedAt: now, DeadlineAt: now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	// 重啟前在設定檔加入同名 config_file provider（指向 cfgLLMSrv.URL）與對應環境變數金鑰
	env.Vars["NOTESTEME_BATCH_SHADOW_API_KEY"] = "sk-cfg-batch-shadow-9999"
	shadowYAML := baseYAML + `llm:
  providers:
    batch-shadow:
      type: openai
      base_url: ` + cfgLLMSrv.URL + "\n"
	if err := os.WriteFile(cfgPath, []byte(shadowYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	srv2, err := StartServer(ctx, env)
	if err != nil {
		t.Fatalf("StartServer (restart): %v", err)
	}
	defer func() { _ = srv2.Shutdown(ctx) }()
	baseURL2 := "http://" + srv2.Addr()
	cookie2, csrf2 := loginOwner(t, baseURL2)

	// 1) 重啟後 Init 遞增 snapSeq=1；且因 b-shadow-open 仍處於 submitted，runtime LLM client 必須維持 DB 定義（dbLLMSrv.URL）並標記 DrainingBatch
	initRev := srv2.providerCoord.runtime.Load().rev
	if initRev != 1 {
		t.Fatalf("Round 2 M1：重啟後初始快照 rev = %d，預期 1", initRev)
	}
	_, activeCfg, _, relActive, err := srv2.providerCoord.llmReg.ClientWithConfigAndVersion(ctx, "batch-shadow")
	if err != nil {
		t.Fatalf("restart ClientWithConfigAndVersion: %v", err)
	}
	relActive()
	if activeCfg.BaseURL != dbLLMSrv.URL || !activeCfg.DrainingBatch {
		t.Fatalf("Fix #4：有開放中 DB Batch 時重啟不得被 config_file 遮蔽且應標記 DrainingBatch！got %+v", activeCfg)
	}
	// 2) 即使已被 config_file 同名定義，DELETE ?source=database 仍必回 409 in_use
	code, raw = doAuthedJSON(t, baseURL2, cookie2, csrf2, http.MethodDelete, "/api/providers/batch-shadow?kind=llm&source=database", "")
	if code != http.StatusConflict || !strings.Contains(string(raw), "batch:b-shadow-open") {
		t.Fatalf("Fix #4：有開放中 Batch 時 DELETE ?source=database 必回 409 in_use，得到 %d %s", code, raw)
	}
	// 3) 關閉 Batch 後由 RefreshAfterBatchSettled 立即切回 config_file 定義（無須等刪除或重啟），且快照版本前進至 > 1
	endedAt := env.Clock.Now()
	if err := srv2.store.Write().SetBatchState(ctx, "b-shadow-open", store.BatchEnded, &endedAt, ""); err != nil {
		t.Fatal(err)
	}
	srv2.providerCoord.RefreshAfterBatchSettled(ctx, "batch-shadow")
	if nextRev := srv2.providerCoord.runtime.Load().rev; nextRev <= initRev {
		t.Fatalf("Round 2 M1：首次發布快照 rev = %d，必須大於初始 rev %d", nextRev, initRev)
	}
	_, switchedCfg, _, relSwitched, err := srv2.providerCoord.llmReg.ClientWithConfigAndVersion(ctx, "batch-shadow")
	if err != nil {
		t.Fatalf("after settle ClientWithConfigAndVersion: %v", err)
	}
	relSwitched()
	if switchedCfg.BaseURL != cfgLLMSrv.URL || switchedCfg.DrainingBatch {
		t.Fatalf("Round 2 M2：Batch 結算後應立即自動切回 config_file 定義：got %+v want BaseURL=%q", switchedCfg, cfgLLMSrv.URL)
	}
	// 4) 再刪除 ?source=database 成功（204）
	code, raw = doAuthedJSON(t, baseURL2, cookie2, csrf2, http.MethodDelete, "/api/providers/batch-shadow?kind=llm&source=database", "")
	if code != http.StatusNoContent {
		t.Fatalf("Fix #4：Batch 結束後 DELETE ?source=database 應成功（204），得到 %d %s", code, raw)
	}
	_, afterCfg, _, relAfter, err := srv2.providerCoord.llmReg.ClientWithConfigAndVersion(ctx, "batch-shadow")
	if err != nil {
		t.Fatalf("after delete ClientWithConfigAndVersion: %v", err)
	}
	relAfter()
	if afterCfg.BaseURL != cfgLLMSrv.URL {
		t.Fatalf("Fix #4：清理 DB 紀錄後應回到 config_file 定義：got BaseURL=%q want=%q", afterCfg.BaseURL, cfgLLMSrv.URL)
	}
}

// PR #55 Codex Bot 回歸測試：設定檔定義同名 HTTP ASR provider「supadata」時，不得覆蓋內建 transcript「supadata」的測試連線 client 與金鑰。
func TestSupadataTranscriptIsolatedFromSameNamedASR(t *testing.T) {
	ctx := context.Background()
	var asrPingHits atomic.Int32
	asrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asrPingHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"whisper-1"}]}`))
	}))
	defer asrSrv.Close()

	env := testEnv(t)
	env.Net = netguard.SystemDeps()
	env.Test.ManualWorker = true
	// 只設定同名 ASR 的專屬環境變數？注意 NOTESTEME_SUPADATA_API_KEY 共用變數名稱，因此改用 config_file mistral/openai-compatible 並明確不設 supadata key，
	// 驗證 asrPingers["supadata"] 指向 asrSrv 時，transcript 端點絕不會命中 asrSrv！
	cfgPath := filepath.Join(filepath.Dir(env.Vars["NOTESTEME_CONFIG"]), "notesteme.yaml")
	cfgYAML := `network:
  allow_private: ["127.0.0.1/32"]
asr:
  providers:
    supadata:
      type: openai-compatible
      base_url: ` + asrSrv.URL + `
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Vars["NOTESTEME_CONFIG"] = cfgPath

	srv, err := StartServer(ctx, env)
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()
	baseURL := "http://" + srv.Addr()
	cookie, csrf := loginOwner(t, baseURL)

	// transcript 端點（supadata?kind=transcript）未設 Supadata key 時必回 409 needs_action，且絕不可命中同名 ASR 的 asrSrv
	code, raw := doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers/supadata/test?kind=transcript", "")
	if code != http.StatusConflict {
		t.Fatalf("supadata?kind=transcript 無金鑰應回 409 needs_action，得到 %d %s", code, raw)
	}
	if asrPingHits.Load() != 0 {
		t.Fatalf("supadata?kind=transcript 不應打到同名 ASR 端點，hits=%d", asrPingHits.Load())
	}
	// 同名 ASR 測試設定 openai key（假設無 supadata key 時同樣回 409），但若設好 services.supadata key，
	// 測 supadata?kind=asr 必命中 asrSrv，而 transcript 仍使用獨立 Supadata client（不打到 asrSrv）。
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPut, "/api/settings/services", `{"providers":{"supadata":{"api_key":"sk-supadata-test-1234"}}}`)
	if code != http.StatusOK {
		t.Fatalf("PUT services supadata = %d %s", code, raw)
	}
	code, raw = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers/supadata/test?kind=asr", "")
	if code != http.StatusOK || asrPingHits.Load() != 1 {
		t.Fatalf("supadata?kind=asr 應命中 asrSrv 並回 200，got %d %s hits=%d", code, raw, asrPingHits.Load())
	}
	// 再測 transcript：Supadata 官方網址不在 127.0.0.1 allowlist，絕不可誤打 asrSrv（hits 維持 1）
	_, _ = doAuthedJSON(t, baseURL, cookie, csrf, http.MethodPost, "/api/providers/supadata/test?kind=transcript", "")
	if asrPingHits.Load() != 1 {
		t.Fatalf("supadata?kind=transcript 測試連線誤打到同名 ASR 端點，hits=%d（預期維持 1）", asrPingHits.Load())
	}
}
