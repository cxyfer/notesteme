package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/netguard"
)

func TestValidateBaseURLStrict(t *testing.T) {
	allow, _ := netguard.ParseAllowlist([]string{"127.0.0.1/32", "192.168.1.0/24"})
	cases := []struct {
		name   string
		raw    string
		wantOK bool
	}{
		{"empty allowed", "", true},
		{"https ok", "https://api.example.com/v1", true},
		{"private http allowlisted", "http://127.0.0.1:8080/v1", true},
		{"public ip http rejected", "http://93.184.216.34/v1", false},
		{"unallowlisted private http rejected", "http://10.0.0.5:8080/v1", false},
		{"userinfo rejected", "https://user:pass@api.example.com/v1", false},
		{"query rejected", "https://api.example.com/v1?x=1", false},
		{"empty query ForceQuery rejected", "https://api.example.com/v1?", false},
		{"fragment rejected", "https://api.example.com/v1#frag", false},
		{"bare hash rejected", "https://api.example.com/v1#", false},
		{"control char rejected", "https://api.example.com/v1\n", false},
		{"whitespace rejected", "https://api.example.com/v 1", false},
		{"port 0 rejected", "https://api.example.com:0/v1", false},
		{"port too large rejected", "https://api.example.com:70000/v1", false},
		{"too long rejected", "https://api.example.com/" + strings.Repeat("a", 500), false},
	}
	for _, tc := range cases {
		err := ValidateBaseURL(tc.raw, allow)
		if tc.wantOK && err != nil {
			t.Errorf("%s: 預期合法，得到 %v", tc.name, err)
		}
		if !tc.wantOK && err == nil {
			t.Errorf("%s: 預期拒絕，卻通過", tc.name)
		}
	}
	// 空 allow_private 時，所有 http://（含主機名稱）一律拒絕
	if err := ValidateBaseURL("http://api.example.com/v1", netguard.Allowlist{}); !errors.Is(err, ErrHTTPRequiresPrivate) {
		t.Errorf("空 allow_private 應拒絕 http://api.example.com/v1，得到 %v", err)
	}
}

func makeSnapshot(entries ...CatalogEntry) *CatalogSnapshot {
	byKey := make(map[CatalogKey]CatalogEntry, len(entries))
	for _, e := range entries {
		byKey[CatalogKey{Kind: e.Admin.Kind, ID: e.Admin.ID}] = e
	}
	return &CatalogSnapshot{Rev: 1, Entries: entries, ByKey: byKey}
}

// 驗證 scoped provider 的 GET /models 零上游呼叫，直接回傳資料庫白名單。
func TestModelsScopedSkipsUpstream(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	snap := makeSnapshot(CatalogEntry{
		Admin: AdminInfo{
			Info: Info{
				ID:            "openrouter",
				Type:          "openai",
				Kind:          KindLLM,
				DefinedIn:     DefinedInDatabase,
				Editable:      true,
				Testable:      true,
				ModelScoping:  true,
				EnabledModels: []ModelInfo{{ID: "deepseek-chat", DisplayName: "DeepSeek Chat"}},
			},
			BaseURL: srv.URL,
		},
		EffectiveBaseURL: srv.URL,
		ResolvedKey:      "sk-secret-12345678",
	})
	allowLocal, _ := netguard.ParseAllowlist([]string{"127.0.0.1/32"})
	c := &Catalog{
		HTTP:         srv.Client(),
		AllowPrivate: allowLocal,
		Snapshot:     func() *CatalogSnapshot { return snap },
	}

	res, err := c.Models(context.Background(), "openrouter", KindLLM)
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("scoped provider 不應呼叫上游，實際呼叫 %d 次", hits.Load())
	}
	if !res.Scoped || res.Cached || len(res.Models) != 1 || res.Models[0].ID != "deepseek-chat" {
		t.Fatalf("Models result = %+v", res)
	}
}

// 驗證兩階段憑證回顯掃描（GET /models 與 POST /discover-models）：
// 1) 上游在金鑰中插控制字元（經 normalizeModels 去除後重組）必於階段二攔截
// 2) 分頁游標 nextCursor 夾帶金鑰必於階段一攔截
// 3) 短金鑰（< 8）採用全等／獨立 token 邊界，不誤殺正常短模型 o1
func TestCredentialEchoTwoStageDetection(t *testing.T) {
	longKey := "sk-super-secret-token-98765"
	splitKey := "sk-super-\x00secret-\x1ftoken-98765" // 含控制字元，normalizeModels 會剝除重組為 longKey
	shortKey := "s1"

	var mode atomic.Value
	mode.Store("split")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load().(string) {
		case "split":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "gpt-4.1", "display_name": "ok"}, {"id": splitKey}},
			})
		case "cursor":
			// Anthropic 分頁格式：last_id 夾帶明文金鑰
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":     []map[string]any{{"id": "claude-sonnet-4"}},
				"has_more": true,
				"last_id":  "cursor_" + longKey,
			})
		case "short_normal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "o1"}, {"id": "gpt-4.1"}},
			})
		case "short_echo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "model-" + shortKey + "-leak"}},
			})
		}
	}))
	defer srv.Close()

	snap := makeSnapshot(
		CatalogEntry{
			Admin:            AdminInfo{Info: Info{ID: "p-openai", Type: "openai", Kind: KindLLM, DefinedIn: DefinedInDatabase, Editable: true, Testable: true}},
			EffectiveBaseURL: srv.URL,
			ResolvedKey:      longKey,
		},
		CatalogEntry{
			Admin:            AdminInfo{Info: Info{ID: "p-anth", Type: "anthropic", Kind: KindLLM, DefinedIn: DefinedInDatabase, Editable: true, Testable: true}},
			EffectiveBaseURL: srv.URL,
			ResolvedKey:      longKey,
		},
		CatalogEntry{
			Admin:            AdminInfo{Info: Info{ID: "p-short", Type: "openai", Kind: KindLLM, DefinedIn: DefinedInDatabase, Editable: true, Testable: true}},
			EffectiveBaseURL: srv.URL,
			ResolvedKey:      shortKey,
		},
	)
	allowLocal, _ := netguard.ParseAllowlist([]string{"127.0.0.1/32"})
	c := &Catalog{
		HTTP:         srv.Client(),
		AllowPrivate: allowLocal,
		Snapshot:     func() *CatalogSnapshot { return snap },
	}

	srvURL := srv.URL
	assertEchoBlocked := func(label string, err error, secret string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: 預期攔截憑證回顯，卻成功", label)
		}
		var ce *errclass.Error
		if !errors.As(err, &ce) || ce.Class != errclass.ClassRetryable {
			t.Fatalf("%s: 預期 ClassRetryable（502 upstream_failed），得到 %T: %v", label, err, err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(ce.Message, secret) {
			t.Fatalf("%s: 錯誤訊息不可含明文金鑰：%q", label, err.Error())
		}
	}

	// 1) 階段二攔截（GET /models 與 POST /discover-models）
	mode.Store("split")
	_, err := c.Models(context.Background(), "p-openai", KindLLM)
	assertEchoBlocked("GET /models split-key", err, longKey)
	_, err = c.DiscoverModels(context.Background(), DiscoverRequest{Kind: KindLLM, Type: "openai", BaseURL: &srvURL, APIKey: longKey})
	assertEchoBlocked("POST /discover-models split-key", err, longKey)

	// 2) 階段一攔截分頁游標回顯
	mode.Store("cursor")
	_, err = c.Models(context.Background(), "p-anth", KindLLM)
	assertEchoBlocked("GET /models cursor echo", err, longKey)
	_, err = c.DiscoverModels(context.Background(), DiscoverRequest{Kind: KindLLM, Type: "anthropic", BaseURL: &srvURL, APIKey: longKey})
	assertEchoBlocked("POST /discover-models cursor echo", err, longKey)

	// 3) 短金鑰不誤殺正常短模型 o1，但會攔截獨立 token 邊界回顯
	mode.Store("short_normal")
	res, err := c.Models(context.Background(), "p-short", KindLLM)
	if err != nil || len(res.Models) != 2 {
		t.Fatalf("短金鑰不應誤殺 o1：res=%+v err=%v", res, err)
	}
	mode.Store("short_echo")
	_, err = c.DiscoverModels(context.Background(), DiscoverRequest{Kind: KindLLM, Type: "openai", BaseURL: &srvURL, APIKey: shortKey})
	assertEchoBlocked("POST /discover-models short token echo", err, shortKey)
}

// 驗證 DiscoverModels 併發信號量上限（4）保護。
func TestDiscoverModelsConcurrencySemaphore(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer srv.Close()

	srvURL := srv.URL
	allowLocal, _ := netguard.ParseAllowlist([]string{"127.0.0.1/32"})
	c := &Catalog{HTTP: srv.Client(), AllowPrivate: allowLocal}
	// 佔滿 4 個信號量槽位
	done := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			_, err := c.DiscoverModels(context.Background(), DiscoverRequest{
				Kind: KindLLM, Type: "openai", BaseURL: &srvURL, APIKey: "sk-1234567890",
			})
			done <- err
		}()
	}
	for i := 0; i < 4; i++ {
		<-started
	}

	// 第 5 個請求在短逾時下應被信號量擋下
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err := c.DiscoverModels(ctx, DiscoverRequest{
		Kind: KindLLM, Type: "openai", BaseURL: &srvURL, APIKey: "sk-1234567890",
	})
	if err == nil {
		t.Fatal("第 5 個併發探索請求應因信號量額滿逾時失敗")
	}

	close(gate)
	for i := 0; i < 4; i++ {
		if err := <-done; err != nil {
			t.Errorf("前 4 個探索請求應成功：%v", err)
		}
	}
}

// Round 1 Fix #5：併發 Models 與快照切換（同金鑰、不同端點）時，舊端點回應不可寫進新快照的快取。
func TestModelsCacheBoundToSnapshotRev(t *testing.T) {
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	var oldHits, newHits atomic.Int32

	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldHits.Add(1)
		close(oldStarted)
		<-releaseOld
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"old-model-a"}]}`))
	}))
	defer oldSrv.Close()

	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"new-model-b"}]}`))
	}))
	defer newSrv.Close()

	const sameKey = "sk-same-key-across-url-change"
	snap1 := makeSnapshot(CatalogEntry{
		Admin:            AdminInfo{Info: Info{ID: "p1", Type: "openai", Kind: KindLLM, DefinedIn: DefinedInDatabase, Editable: true, Testable: true}},
		EffectiveBaseURL: oldSrv.URL,
		ResolvedKey:      sameKey,
	})
	snap1.Rev = 1
	snap2 := makeSnapshot(CatalogEntry{
		Admin:            AdminInfo{Info: Info{ID: "p1", Type: "openai", Kind: KindLLM, DefinedIn: DefinedInDatabase, Editable: true, Testable: true}},
		EffectiveBaseURL: newSrv.URL,
		ResolvedKey:      sameKey,
	})
	snap2.Rev = 2

	var curSnap atomic.Pointer[CatalogSnapshot]
	curSnap.Store(snap1)
	allowLocal, _ := netguard.ParseAllowlist([]string{"127.0.0.1/32"})
	c := &Catalog{
		HTTP:         oldSrv.Client(),
		AllowPrivate: allowLocal,
		Snapshot:     func() *CatalogSnapshot { return curSnap.Load() },
	}

	oldDone := make(chan error, 1)
	go func() {
		_, err := c.Models(context.Background(), "p1", KindLLM)
		oldDone <- err
	}()
	<-oldStarted

	// 模擬併發 PATCH 發布新快照並呼叫 InvalidateModelsFor
	curSnap.Store(snap2)
	c.InvalidateModelsFor(KindLLM, "p1")

	// 放行舊請求完成，其結果不應污染 snap2 的快取
	close(releaseOld)
	if err := <-oldDone; err != nil {
		t.Fatalf("old Models: %v", err)
	}

	res, err := c.Models(context.Background(), "p1", KindLLM)
	if err != nil {
		t.Fatalf("new Models: %v", err)
	}
	if res.Cached || len(res.Models) != 1 || res.Models[0].ID != "new-model-b" {
		t.Fatalf("新快照應命中新端點且不被舊回應污染：res=%+v oldHits=%d newHits=%d", res, oldHits.Load(), newHits.Load())
	}
}

// Round 1 Fix #7：短金鑰回顯掃描在長重複字串維持線性時間且即時響應 ctx 取消。
func TestCredentialEchoShortKeyLinearAndContextCancel(t *testing.T) {
	// 1) 取消的 context 應立即中斷並回報錯誤
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	models := []ModelInfo{{ID: strings.Repeat("xabx", 1000)}}
	if err := checkCredentialEcho(cancelledCtx, "p-short", "ab", models, ""); err == nil {
		t.Fatal("已取消的 context 應立即中止回顯掃描並回傳錯誤")
	}

	// 2) 大量重複片段上的短金鑰掃描應為 O(n)，遠快於 200ms
	bigModels := make([]ModelInfo, 50)
	chunk := strings.Repeat("xabx", 1000)
	for i := range bigModels {
		bigModels[i] = ModelInfo{ID: chunk, DisplayName: chunk}
	}
	start := time.Now()
	if err := checkCredentialEcho(context.Background(), "p-short", "ab", bigModels, ""); err != nil {
		t.Fatalf("非獨立 token 邊界不應誤報回顯：%v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("短金鑰回顯掃描耗時過久（疑似非線性）：%v", elapsed)
	}
}
