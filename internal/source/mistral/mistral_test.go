package mistral

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

const testKey = "mistral_test_SECRET_key_123"

const okBody = `{
  "language": "en",
  "text": "Hello world. Bye.",
  "segments": [
    {"type": "transcription_segment", "start": 0.0, "end": 3.2, "text": " Hello world.", "score": 0.98},
    {"type": "transcription_segment", "start": 3.2, "end": 5.0, "text": "   "},
    {"type": "transcription_segment", "start": 5.0, "end": 12.4, "text": " Bye."}
  ],
  "usage": {"prompt_audio_seconds": 12.5}
}`

func audioFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "audio.ogg")
	if err := os.WriteFile(p, []byte("FAKE-OPUS-BYTES"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newClient(srv *httptest.Server) *Client {
	return &Client{ID: "voxtral", HTTP: srv.Client(), BaseURL: srv.URL, APIKey: testKey}
}

func respond(code int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
}

func classOf(t *testing.T, err error) errclass.Class {
	t.Helper()
	c, ok := errclass.ClassOf(err)
	if !ok {
		t.Fatalf("err = %#v，不是 *errclass.Error", err)
	}
	return c
}

func TestTranscribeSuccessAndMultipartFields(t *testing.T) {
	var gotAuth, gotPath, gotMethod string
	var fields map[string][]string
	var fileName, fileBody string
	var partOrder []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotMethod = r.Header.Get("Authorization"), r.URL.Path, r.Method
		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("不是 multipart：%v", err)
			return
		}
		fields = map[string][]string{}
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			partOrder = append(partOrder, p.FormName())
			b, _ := io.ReadAll(p)
			if p.FormName() == "file" {
				fileName, fileBody = p.FileName(), string(b)
			} else {
				fields[p.FormName()] = append(fields[p.FormName()], string(b))
			}
		}
		_, _ = io.WriteString(w, okBody)
	}))
	defer srv.Close()

	c := newClient(srv)
	res, err := c.Transcribe(context.Background(), audioFile(t), "en", WithContextBias([]string{"KRaft", "Notesteme"}))
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/audio/transcriptions" {
		t.Errorf("請求 = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if !slices.Equal(fields["model"], []string{DefaultModel}) ||
		!slices.Equal(fields["timestamp_granularities"], []string{"segment"}) ||
		!slices.Equal(fields["language"], []string{"en"}) ||
		!slices.Equal(fields["context_bias"], []string{"KRaft", "Notesteme"}) {
		t.Errorf("fields = %v", fields)
	}
	if _, ok := fields["return_language"]; ok {
		t.Errorf("指定 language 時不應送 return_language：%v", fields)
	}
	if c.TimingGranularity() != DefaultTiming {
		t.Errorf("TimingGranularity = %q，預期 %q", c.TimingGranularity(), DefaultTiming)
	}
	if len(partOrder) == 0 || partOrder[len(partOrder)-1] != "file" {
		t.Errorf("file 應該放在最後：%v", partOrder)
	}
	if fileName != "audio.ogg" || fileBody != "FAKE-OPUS-BYTES" {
		t.Errorf("file = %q %q", fileName, fileBody)
	}

	if res.Lang != "en" || res.DurationS != 12.5 {
		t.Errorf("res = %+v", res)
	}
	want := []subtitle.Cue{
		{Index: 1, StartMS: 0, EndMS: 3200, Text: "Hello world.", Timing: subtitle.TimingSource},
		{Index: 2, StartMS: 5000, EndMS: 12400, Text: "Bye.", Timing: subtitle.TimingSource},
	}
	if !reflect.DeepEqual(res.Cues, want) {
		t.Errorf("cues = %+v，預期 %+v", res.Cues, want)
	}
}

func TestTranscribeUnhintedRequestsReturnLanguage(t *testing.T) {
	var fields map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("不是 multipart：%v", err)
			return
		}
		fields = map[string][]string{}
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			if p.FormName() != "file" {
				fields[p.FormName()] = append(fields[p.FormName()], string(b))
			}
		}
		_, _ = io.WriteString(w, okBody)
	}))
	defer srv.Close()

	res, err := newClient(srv).Transcribe(context.Background(), audioFile(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, hasLang := fields["language"]; hasLang {
		t.Errorf("未指定語言提示時不應送 language：%v", fields)
	}
	if !slices.Equal(fields["return_language"], []string{"true"}) {
		t.Errorf("未指定語言提示時應送 return_language=true：%v", fields)
	}
	if res.Lang != "en" {
		t.Errorf("res.Lang = %q，預期 en", res.Lang)
	}
}

func TestTranscribeHandlesNullLanguageAndDurationFallback(t *testing.T) {
	srv := respond(200, `{"language": null, "segments": [{"start": 0, "end": 4.5, "text": "hi"}]}`)
	defer srv.Close()

	res, err := newClient(srv).Transcribe(context.Background(), audioFile(t), "en")
	if err != nil {
		t.Fatal(err)
	}
	if res.Lang != "" || res.DurationS != 4.5 {
		t.Errorf("res = %+v", res)
	}
}

func TestTranscribeNoKeyAndKeyFunc(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = io.WriteString(w, okBody)
	}))
	defer srv.Close()

	c := &Client{ID: "voxtral", HTTP: srv.Client(), BaseURL: srv.URL}
	_, err := c.Transcribe(context.Background(), audioFile(t), "")
	if !errors.Is(err, errclass.ErrNotConfigured) || !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
	if classOf(t, err) != errclass.ClassNeedsAction || called {
		t.Fatalf("沒有 key 時不應送出請求，class=%v called=%v", classOf(t, err), called)
	}

	c.KeyFunc = func(context.Context) (string, error) { return "  " + testKey + "\n", nil }
	ok, err := c.Configured(context.Background())
	if err != nil || !ok {
		t.Fatalf("Configured = %v, %v", ok, err)
	}
	if _, err := c.Transcribe(context.Background(), audioFile(t), ""); err != nil {
		t.Fatalf("KeyFunc 應該生效：%v", err)
	}

	c.KeyFunc = func(context.Context) (string, error) { return "", errors.New("db err") }
	if _, err := c.Transcribe(context.Background(), audioFile(t), ""); classOf(t, err) != errclass.ClassRetryable {
		t.Errorf("讀取 key 失敗應為 retryable，got %v", err)
	}
}

func TestTranscribeMalformedKey(t *testing.T) {
	srv := respond(200, okBody)
	defer srv.Close()
	c := &Client{ID: "voxtral", HTTP: srv.Client(), BaseURL: srv.URL, APIKey: "bad\nkey"}
	_, err := c.Transcribe(context.Background(), audioFile(t), "")
	if classOf(t, err) != errclass.ClassNeedsAction || !errors.Is(err, ErrKeyMalformed) {
		t.Fatalf("err = %#v", err)
	}
}

func TestTranscribeHTTPStatusClassification(t *testing.T) {
	cases := []struct {
		code int
		want errclass.Class
	}{
		{http.StatusUnauthorized, errclass.ClassNeedsAction},
		{http.StatusForbidden, errclass.ClassNeedsAction},
		{http.StatusTooManyRequests, errclass.ClassRetryable},
		{http.StatusInternalServerError, errclass.ClassRetryable},
		{http.StatusServiceUnavailable, errclass.ClassRetryable},
		{http.StatusRequestEntityTooLarge, errclass.ClassPermanent},
		{http.StatusBadRequest, errclass.ClassPermanent},
		{http.StatusFound, errclass.ClassPermanent},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.code == http.StatusFound {
				w.Header().Set("Location", "https://evil.example.com")
			}
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, `{"detail":"error"}`)
		}))
		_, err := newClient(srv).Transcribe(context.Background(), audioFile(t), "")
		srv.Close()
		if got := classOf(t, err); got != tc.want {
			t.Errorf("HTTP %d：class = %s，預期 %s（err=%v）", tc.code, got, tc.want, err)
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("HTTP %d：錯誤訊息不應含 API key", tc.code)
		}
	}
}

func TestTranscribeEmptySegmentsAndResponseTooLarge(t *testing.T) {
	srv := respond(200, `{"language":"en","segments":[],"usage":{"prompt_audio_seconds":3}}`)
	_, err := newClient(srv).Transcribe(context.Background(), audioFile(t), "")
	srv.Close()
	if !errors.Is(err, errclass.ErrNoResult) {
		t.Errorf("空 segments 應回 ErrNoResult，got %v", err)
	}

	srv = respond(200, strings.Repeat("a", int(netguard.LimitFeed)+16))
	_, err = newClient(srv).Transcribe(context.Background(), audioFile(t), "")
	srv.Close()
	if classOf(t, err) != errclass.ClassPermanent {
		t.Errorf("超過 LimitFeed 應為 permanent，got %v", err)
	}
}

func TestTranscribeBilling(t *testing.T) {
	type meterLog struct {
		before  int
		expectS float64
		bills   []Billing
	}
	run := func(srv *httptest.Server, block error) (meterLog, error) {
		var m meterLog
		_, err := newClient(srv).Transcribe(context.Background(), audioFile(t), "en",
			WithExpectedDuration(30),
			WithMeter(Meter{
				Before: func(_ context.Context, s float64) error { m.before++; m.expectS = s; return block },
				After:  func(_ context.Context, b Billing) { m.bills = append(m.bills, b) },
			}),
		)
		return m, err
	}

	srv := respond(200, okBody)
	m, err := run(srv, nil)
	srv.Close()
	if err != nil || m.before != 1 || m.expectS != 30 || len(m.bills) != 1 || m.bills[0] != (Billing{Outcome: OutcomeOK, DurationS: 12.5}) {
		t.Errorf("200 計費 = %+v, err=%v", m, err)
	}

	srv = respond(503, `{}`)
	m, _ = run(srv, nil)
	srv.Close()
	if len(m.bills) != 1 || m.bills[0] != (Billing{Outcome: OutcomeHTTPError}) {
		t.Errorf("503 計費 = %+v", m.bills)
	}

	hits := 0
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	blocked := errors.New("over budget")
	m, err = run(srv, blocked)
	srv.Close()
	if !errors.Is(err, blocked) || hits != 0 || len(m.bills) != 0 {
		t.Errorf("被 meter 擋下不應送出請求：hits=%d err=%v bills=%+v", hits, err, m.bills)
	}
}

func TestContextBiasTermsAndPingRequest(t *testing.T) {
	got := ContextBiasTerms([]string{"  KRaft ", "", "Notesteme"})
	if !slices.Equal(got, []string{"KRaft", "Notesteme"}) {
		t.Errorf("ContextBiasTerms = %v", got)
	}
	if len(ContextBiasTerms([]string{strings.Repeat("a", MaxContextBiasRunes+1)})) != 0 {
		t.Error("超過字元上限的詞應丟棄")
	}

	c := &Client{ID: "voxtral"}
	if _, err := c.PingRequest(context.Background()); !errors.Is(err, ErrNoKey) || classOf(t, err) != errclass.ClassNeedsAction {
		t.Errorf("沒有 key 的 PingRequest = %v", err)
	}
	c.APIKey = testKey
	req, err := c.PingRequest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != http.MethodGet || req.URL.String() != DefaultBaseURL+"/models" || req.Header.Get("Authorization") != "Bearer "+testKey {
		t.Errorf("PingRequest = %s %s %v", req.Method, req.URL, req.Header)
	}
}
