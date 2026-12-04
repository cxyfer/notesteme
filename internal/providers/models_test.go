package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
)

func TestModelsLLMProviders(t *testing.T) {
	type seen struct{ method, path, query, xkey, auth, goog, version string }
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{
			r.Method, r.URL.Path, r.URL.RawQuery,
			r.Header.Get("x-api-key"), r.Header.Get("Authorization"), r.Header.Get("x-goog-api-key"), r.Header.Get("anthropic-version"),
		})
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("x-api-key") != "" {
				_, _ = w.Write([]byte(`{"data":[
					{"id":"claude-sonnet-4-20250514\n","display_name":"Claude\tSonnet 4\u0000"},
					{"id":"claude-3-5-haiku","display_name":"Claude 3.5 Haiku"},
					{"id":"claude-3-5-haiku","display_name":""},
					{"id":"   ","display_name":"Empty ID"}
				]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[
				{"id":"gpt-4.1-mini"},
				{"id":"gpt-4.1"},
				{"id":"gpt-4.1"},
				{"id":"text-embedding-3-large"},
				{"id":"dall-e-3"},
				{"id":"tts-1"},
				{"id":"whisper-1"},
				{"id":"omni-moderation-latest"},
				{"id":"babbage-002"},
				{"id":"davinci-002"},
				{"id":"gpt-image-1"},
				{"id":"sora-2"},
				{"id":"gpt-4o-transcribe"},
				{"id":"gpt-4o-mini-tts"},
				{"id":"gpt-4o-realtime-preview"},
				{"id":"gpt-3.5-turbo"},
				{"id":"gpt-4-turbo"},
				{"id":"gpt-4-0613"},
				{"id":"gpt-4-1106-preview"},
				{"id":"gpt-4"},
				{"id":"chatgpt-4o-latest"},
				{"id":"gpt-4o-audio-preview"},
				{"id":"gpt-4o-search-preview"},
				{"id":"custom-llama-3"}
			]}`))
		case "/v1beta/models":
			_, _ = w.Write([]byte(`{"models":[
				{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash","supportedGenerationMethods":["generateContent","countTokens"]},
				{"name":"models/gemini-embedding-001","displayName":"Gemini Embedding","supportedGenerationMethods":["embedContent"]},
				{"name":"models/gemini-2.5-flash-preview-tts","displayName":"Gemini TTS","supportedGenerationMethods":["generateContent"]},
				{"name":"models/gemini-2.5-flash-image","displayName":"Gemini Image","supportedGenerationMethods":["generateContent"]},
				{"name":"models/imagen-3.0-generate-002","displayName":"Imagen 3","supportedGenerationMethods":["generateContent"]},
				{"name":"models/veo-2.0-generate-001","displayName":"Veo 2","supportedGenerationMethods":["generateContent"]},
				{"name":"models/aqa","displayName":"AQA","supportedGenerationMethods":["generateContent"]},
				{"name":"models/gemma-3-27b-it","displayName":"Gemma 3","supportedGenerationMethods":["generateContent"]},
				{"name":"models/gemini-2.0-flash\r\n","displayName":"Gemini 2.0\u0007"}
			]}`))
		}
	}))
	defer srv.Close()

	keys := map[string]string{
		llm.KeyEnvVar("anthropic"): testKey,
		llm.KeyEnvVar("openai"):    testKey,
		llm.KeyEnvVar("gemini"):    testKey,
		llm.KeyEnvVar("local"):     testKey,
	}
	c := &Catalog{
		LLM:  newLLM(srv.URL, keys),
		HTTP: srv.Client(),
		Deprecations: map[string][]Deprecation{
			"anthropic": {{Model: "claude-3-5-haiku", After: "2026-12-31"}},
		},
	}

	anth, err := c.Models(context.Background(), "anthropic", KindLLM)
	if err != nil {
		t.Fatalf("anthropic: %v", err)
	}
	if anth.Provider != "anthropic" || anth.Kind != KindLLM || anth.Cached {
		t.Fatalf("anthropic meta = %+v", anth)
	}
	if len(anth.Models) != 2 ||
		anth.Models[0] != (ModelInfo{ID: "claude-3-5-haiku", DisplayName: "Claude 3.5 Haiku", Deprecated: true}) ||
		anth.Models[1] != (ModelInfo{ID: "claude-sonnet-4-20250514", DisplayName: "ClaudeSonnet 4"}) {
		t.Fatalf("anthropic models = %+v", anth.Models)
	}

	oai, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil {
		t.Fatalf("openai: %v", err)
	}
	if len(oai.Models) != 3 || oai.Models[0].ID != "custom-llama-3" || oai.Models[1].ID != "gpt-4.1" || oai.Models[2].ID != "gpt-4.1-mini" {
		t.Fatalf("openai models = %+v", oai.Models)
	}

	gem, err := c.Models(context.Background(), "gemini", KindLLM)
	if err != nil {
		t.Fatalf("gemini: %v", err)
	}
	if len(gem.Models) != 2 ||
		gem.Models[0] != (ModelInfo{ID: "gemini-2.0-flash", DisplayName: "Gemini 2.0"}) ||
		gem.Models[1] != (ModelInfo{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"}) {
		t.Fatalf("gemini models = %+v", gem.Models)
	}

	want := []seen{
		{"GET", "/v1/models", "limit=100", testKey, "", "", llm.AnthropicVersion},
		{"GET", "/v1/models", "", "", "Bearer " + testKey, "", ""},
		{"GET", "/v1beta/models", "pageSize=100", "", "", testKey, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("requests = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestModelsASRAndNonRemoteProviders(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/openai/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"whisper-large-v3-turbo"},{"id":"llama-3.3-70b-versatile"}]}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"whisper-1"},{"id":"gpt-4o-transcribe"},{"id":"gpt-4.1"}]}`))
		case "/compat/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"faster-whisper-large"},{"id":"custom-asr-v1"}]}`))
		case "/mistral/v1/models":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"voxtral-mini-transcribe-3","capabilities":{"audio_transcription":true}},
				{"id":"mistral-small-latest","capabilities":{"completion_chat":true}},
				{"id":"voxtral-legacy-fallback"}
			]}`))
		}
	}))
	defer srv.Close()

	c := &Catalog{
		HTTP: srv.Client(),
		ASR: map[string]config.ASRProvider{
			"whisperx": {ID: "whisperx", Type: config.ASRTypeCommand, Command: []string{"whisperx"}},
			"speaches": {ID: "speaches", Type: config.ASRTypeOpenAICompatible, BaseURL: srv.URL + "/compat"},
			"voxtral":  {ID: "voxtral", Type: config.ASRTypeMistral, BaseURL: srv.URL + "/mistral/v1"},
		},
		Groq:     &groq.Client{BaseURL: srv.URL + "/openai/v1", APIKey: testKey},
		Whisper1: &groq.Client{ID: groq.OpenAIWhisperID, Name: groq.OpenAIDisplayName, BaseURL: srv.URL + "/v1", APIKey: testKey},
		Mistral:  map[string]Pinger{"voxtral": &mistral.Client{ID: "voxtral", BaseURL: srv.URL + "/mistral/v1", APIKey: testKey}},
		OpenAICompatible: map[string]Pinger{
			"speaches": &groq.Client{ID: "speaches", Name: "ASR provider speaches", BaseURL: srv.URL + "/compat", APIKey: testKey},
		},
		Supadata: &supadata.Client{BaseURL: srv.URL, APIKey: testKey},
	}

	for _, tc := range []struct {
		id, kind string
		wantIDs  []string
	}{
		{"groq", KindASR, []string{"whisper-large-v3-turbo"}},
		{"whisper-1", KindASR, []string{"whisper-1"}},
		{"speaches", KindASR, []string{"custom-asr-v1", "faster-whisper-large"}},
		{"voxtral", KindASR, []string{"voxtral-legacy-fallback", "voxtral-mini-transcribe-3"}},
	} {
		res, err := c.Models(context.Background(), tc.id, tc.kind)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		var gotIDs []string
		for _, m := range res.Models {
			gotIDs = append(gotIDs, m.ID)
		}
		if strings.Join(gotIDs, ",") != strings.Join(tc.wantIDs, ",") || res.Cached {
			t.Errorf("%s: got %+v, want %v", tc.id, res, tc.wantIDs)
		}
	}

	// command 與 supadata 不送遠端請求，回傳空陣列。
	beforeCalls := len(paths)
	for _, tc := range []struct{ id, kind string }{
		{"whisperx", KindASR},
		{"supadata", KindTranscript},
	} {
		res, err := c.Models(context.Background(), tc.id, tc.kind)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if res.Provider != tc.id || res.Kind != tc.kind || res.Models == nil || len(res.Models) != 0 || res.Cached {
			t.Errorf("%s: got %+v", tc.id, res)
		}
	}
	if len(paths) != beforeCalls {
		t.Errorf("command/supadata 不該發出 HTTP 請求，收到 %v", paths[beforeCalls:])
	}
}

func TestModelsCacheTTLAndKeyInvalidation(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"model-%d"}]}`, calls)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	storedKey := "sk-key-1"
	reg := llm.NewRegistry(map[string]llm.ProviderConfig{
		"openai": {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/v1"},
	}, nil)
	reg.StoredKey = func(_ context.Context, _ string) (string, bool, error) {
		if storedKey == "" {
			return "", false, nil
		}
		return storedKey, true, nil
	}

	c := &Catalog{
		LLM:  reg,
		HTTP: srv.Client(),
		Now:  func() time.Time { return now },
	}

	// 第一次請求：miss，回傳 cached=false。
	res1, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res1.Cached || res1.Models[0].ID != "model-1" || calls != 1 {
		t.Fatalf("first: %+v err=%v calls=%d", res1, err, calls)
	}
	// 修改回傳 slice 不影響快取內容。
	res1.Models[0].ID = "mutated"

	// 4 分 59 秒後：hit，回傳 cached=true。
	now = now.Add(4*time.Minute + 59*time.Second)
	res2, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || !res2.Cached || res2.Models[0].ID != "model-1" || calls != 1 {
		t.Fatalf("cached: %+v err=%v calls=%d", res2, err, calls)
	}

	// 滿 5 分鐘：過期，重新抓。
	now = now.Add(1 * time.Second)
	res3, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res3.Cached || res3.Models[0].ID != "model-2" || calls != 2 {
		t.Fatalf("expired: %+v err=%v calls=%d", res3, err, calls)
	}

	// 更換 API key：立即失效（即使還在 5 分鐘內）。
	storedKey = "sk-key-2"
	res4, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res4.Cached || res4.Models[0].ID != "model-3" || calls != 3 {
		t.Fatalf("key rotated: %+v err=%v calls=%d", res4, err, calls)
	}

	// 清除 API key：立即回傳 needs_action 並清掉舊快取；即使 5 分鐘內重新存回相同金鑰也會重新驗證。
	storedKey = ""
	_, err = c.Models(context.Background(), "openai", KindLLM)
	needsAction(t, err)
	if calls != 3 {
		t.Errorf("缺 key 時不該發出請求，calls = %d", calls)
	}
	storedKey = "sk-key-2"
	res5, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res5.Cached || res5.Models[0].ID != "model-4" || calls != 4 {
		t.Fatalf("re-saved same key after clear: %+v err=%v calls=%d", res5, err, calls)
	}
}

func TestModels401EvictsCache(t *testing.T) {
	status := http.StatusOK
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"m-%d"}]}`, calls)
	}))
	defer srv.Close()

	storedKey := "sk-1"
	reg := llm.NewRegistry(map[string]llm.ProviderConfig{
		"openai": {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/v1"},
	}, nil)
	reg.StoredKey = func(context.Context, string) (string, bool, error) { return storedKey, true, nil }
	c := &Catalog{LLM: reg, HTTP: srv.Client()}

	res1, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res1.Cached || calls != 1 {
		t.Fatalf("initial = %+v err=%v calls=%d", res1, err, calls)
	}
	storedKey = "sk-2"
	status = http.StatusUnauthorized
	if _, err := c.Models(context.Background(), "openai", KindLLM); err == nil {
		t.Fatal("expected 401 error")
	}
	storedKey = "sk-1"
	status = http.StatusOK
	res2, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || res2.Cached || calls != 3 {
		t.Fatalf("after 401 eviction = %+v err=%v calls=%d", res2, err, calls)
	}
}

func TestModelsGemini400InvalidKeyAndStaleInflightGen(t *testing.T) {
	inFlightStarted := make(chan struct{})
	releaseInFlight := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(releaseInFlight) }) }
	var failOldWith401 bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1beta/models":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"}]}}`))
		case "/v1/models":
			if r.Header.Get("Authorization") == "Bearer sk-old" {
				close(inFlightStarted)
				<-releaseInFlight
				if failOldWith401 {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"stale-model"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"fresh-model"}]}`))
		}
	}))
	defer srv.Close()
	defer closeRelease()

	storedKey := "sk-old"
	reg := llm.NewRegistry(map[string]llm.ProviderConfig{
		"gemini": {Type: llm.TypeGemini, BaseURL: srv.URL},
		"openai": {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/v1"},
	}, nil)
	reg.Env = map[string]string{llm.KeyEnvVar("gemini"): testKey}
	reg.StoredKey = func(context.Context, string) (string, bool, error) { return storedKey, true, nil }
	c := &Catalog{LLM: reg, HTTP: srv.Client()}

	// Gemini HTTP 400 API_KEY_INVALID 映射為 needs_action（409）。
	_, err := c.Models(context.Background(), "gemini", KindLLM)
	ce := needsAction(t, err)
	if ce.Message != "provider gemini 拒絕了 API key（HTTP 400）。" {
		t.Errorf("gemini 400 message = %q", ce.Message)
	}

	// Test 遇到 401/403 時也會清除快取。
	storedKey = "sk-fresh"
	if res, err := c.Models(context.Background(), "openai", KindLLM); err != nil || res.Cached {
		t.Fatalf("seed cache = %+v err=%v", res, err)
	}
	failOldWith401 = true
	inFlightStarted = make(chan struct{})
	releaseInFlight = make(chan struct{})
	releaseOnce = sync.Once{}
	storedKey = "sk-old"
	closeRelease()
	if _, err := c.Test(context.Background(), "openai", KindLLM); err == nil {
		t.Fatal("expected Test 401")
	}
	storedKey = "sk-fresh"
	if res, err := c.Models(context.Background(), "openai", KindLLM); err != nil || res.Cached {
		t.Fatalf("expected cache evicted by Test 401, got %+v err=%v", res, err)
	}

	// 慢速舊金鑰請求在 InvalidateModels 之後才完成（無論 200 或 401）時，不可寫入或刪掉新金鑰快取。
	inFlightStarted = make(chan struct{})
	releaseInFlight = make(chan struct{})
	releaseOnce = sync.Once{}
	storedKey = "sk-old"
	doneOld := make(chan error, 1)
	go func() {
		_, err := c.Models(context.Background(), "openai", KindLLM)
		doneOld <- err
	}()
	<-inFlightStarted
	storedKey = "sk-new"
	c.InvalidateModels("")
	fresh, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || fresh.Cached || fresh.Models[0].ID != "fresh-model" {
		t.Fatalf("fresh = %+v err=%v", fresh, err)
	}
	closeRelease()
	if err := <-doneOld; err == nil {
		t.Fatalf("expected 401 from stale request")
	}
	cachedFresh, err := c.Models(context.Background(), "openai", KindLLM)
	if err != nil || !cachedFresh.Cached || cachedFresh.Models[0].ID != "fresh-model" {
		t.Fatalf("stale request disturbed cache: %+v err=%v", cachedFresh, err)
	}
}

func TestModelsPerProviderGenIsolation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4"}]}`))
	}))
	defer srv.Close()
	defer closeRelease()

	reg := llm.NewRegistry(map[string]llm.ProviderConfig{
		"anthropic": {Type: llm.TypeAnthropic, BaseURL: srv.URL},
		"openai":    {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/v1"},
	}, nil)
	reg.Env = map[string]string{llm.KeyEnvVar("anthropic"): testKey}
	c := &Catalog{LLM: reg, HTTP: srv.Client()}

	doneAnth := make(chan error, 1)
	go func() {
		_, err := c.Models(context.Background(), "anthropic", KindLLM)
		doneAnth <- err
	}()
	<-started
	// 同時查詢缺少金鑰的 openai，不可使並行中的 anthropic 失去快取寫入資格。
	_, err := c.Models(context.Background(), "openai", KindLLM)
	needsAction(t, err)
	closeRelease()
	if err := <-doneAnth; err != nil {
		t.Fatalf("anthropic err = %v", err)
	}
	cachedAnth, err := c.Models(context.Background(), "anthropic", KindLLM)
	if err != nil || !cachedAnth.Cached {
		t.Fatalf("expected anthropic cached=true despite concurrent openai 409, got %+v err=%v", cachedAnth, err)
	}
}

func TestModelsPagination(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Path+"?"+r.URL.RawQuery)
		switch r.URL.Path {
		case "/v1/models":
			switch r.URL.Query().Get("after_id") {
			case "":
				_, _ = w.Write([]byte(`{"data":[{"id":"claude-b"}],"has_more":true,"last_id":"cur&1=x"}`))
			case "cur&1=x":
				_, _ = w.Write([]byte(`{"data":[{"id":"claude-a"}],"has_more":false,"last_id":"cur2"}`))
			}
		case "/v1beta/models":
			switch r.URL.Query().Get("pageToken") {
			case "":
				_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"}],"nextPageToken":"tok-2"}`))
			case "tok-2":
				_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash"}],"nextPageToken":"tok-2"}`))
			}
		}
	}))
	defer srv.Close()

	keys := map[string]string{
		llm.KeyEnvVar("anthropic"): testKey,
		llm.KeyEnvVar("gemini"):    testKey,
	}
	c := &Catalog{LLM: newLLM(srv.URL, keys), HTTP: srv.Client()}

	anth, err := c.Models(context.Background(), "anthropic", KindLLM)
	if err != nil || len(anth.Models) != 2 || anth.Models[0].ID != "claude-a" || anth.Models[1].ID != "claude-b" {
		t.Fatalf("anthropic paginated = %+v err=%v", anth, err)
	}
	gem, err := c.Models(context.Background(), "gemini", KindLLM)
	if err != nil || len(gem.Models) != 2 || gem.Models[0].ID != "gemini-2.5-flash" || gem.Models[1].ID != "gemini-2.5-pro" {
		t.Fatalf("gemini paginated = %+v err=%v", gem, err)
	}
	want := []string{
		"/v1/models?limit=100",
		"/v1/models?after_id=cur%261%3Dx&limit=100",
		"/v1beta/models?pageSize=100",
		"/v1beta/models?pageSize=100&pageToken=tok-2",
	}
	if strings.Join(queries, "|") != strings.Join(want, "|") {
		t.Errorf("queries = %v, want %v", queries, want)
	}
}

func TestModelsCap500AndErrors(t *testing.T) {
	// 超過 500 個模型時按字母排序後截斷為 500 個。
	items := make([]map[string]string, 0, 510)
	for i := 509; i >= 0; i-- {
		items = append(items, map[string]string{"id": fmt.Sprintf("m-%03d", i)})
	}
	payload, _ := json.Marshal(map[string]any{"data": items})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cap/models":
			_, _ = w.Write(payload)
		case "/huge/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"` + strings.Repeat("a", maxModelsBody+10) + `"}]}`))
		case "/badjson/models":
			_, _ = w.Write([]byte(`not-json ` + testKey))
		case "/missingarray/models":
			_, _ = w.Write([]byte(`{"object":"list"}`))
		case "/redirect/models":
			w.Header().Set("Location", "http://"+r.Host+"/elsewhere")
			w.WriteHeader(http.StatusFound)
		case "/401/models":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad ` + testKey + `"}`))
		case "/429/models":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/500/models":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	reg := llm.NewRegistry(map[string]llm.ProviderConfig{
		"cap":          {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/cap"},
		"huge":         {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/huge"},
		"badjson":      {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/badjson"},
		"missingarray": {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/missingarray"},
		"redirect":     {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/redirect"},
		"unauth":       {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/401"},
		"rate":         {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/429"},
		"boom":         {Type: llm.TypeOpenAI, BaseURL: srv.URL + "/500"},
	}, nil)
	reg.Env = map[string]string{
		llm.KeyEnvVar("cap"):          testKey,
		llm.KeyEnvVar("huge"):         testKey,
		llm.KeyEnvVar("badjson"):      testKey,
		llm.KeyEnvVar("missingarray"): testKey,
		llm.KeyEnvVar("redirect"):     testKey,
		llm.KeyEnvVar("unauth"):       testKey,
		llm.KeyEnvVar("rate"):         testKey,
		llm.KeyEnvVar("boom"):         testKey,
	}
	c := &Catalog{LLM: reg, HTTP: srv.Client()}

	capped, err := c.Models(context.Background(), "cap", KindLLM)
	if err != nil || len(capped.Models) != maxModels || capped.Models[0].ID != "m-000" || capped.Models[499].ID != "m-499" {
		t.Fatalf("cap = len=%d err=%v", len(capped.Models), err)
	}

	for _, id := range []string{"huge", "badjson", "missingarray", "redirect", "rate", "boom"} {
		_, err := c.Models(context.Background(), id, KindLLM)
		ce := retryable(t, err)
		if strings.Contains(err.Error(), testKey) || strings.Contains(ce.Message, srv.URL) {
			t.Errorf("%s 洩漏敏感資訊：%v", id, err)
		}
	}

	_, err = c.Models(context.Background(), "unauth", KindLLM)
	ce := needsAction(t, err)
	if ce.Message != "provider unauth 拒絕了 API key（HTTP 401）。" {
		t.Errorf("401 message = %q", ce.Message)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("401 洩漏 key：%v", err)
	}

	if _, err := c.Models(context.Background(), "nope", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("nope err = %v", err)
	}

	// netguard 封鎖私有位址。
	cNetguard := &Catalog{LLM: newLLM(srv.URL, map[string]string{llm.KeyEnvVar("local"): testKey}), HTTP: netguard.NewClient(netguard.SystemDeps())}
	_, err = cNetguard.Models(context.Background(), "local", KindLLM)
	if ce := retryable(t, err); !strings.Contains(ce.Message, "對外連線的保護擋下") {
		t.Errorf("netguard message = %q", ce.Message)
	}
}
