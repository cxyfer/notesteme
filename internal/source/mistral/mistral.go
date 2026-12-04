// Package mistral 是 Mistral Voxtral 的語音轉錄（ASR）來源（ADR-0006）：
// 把已前處理的音檔送到 Mistral 的 POST /v1/audio/transcriptions，取得 segment 級的字幕。
//
// 連線一律由呼叫端提供的 http.Client 發出（netguard 的 Transport，GRD-R1）；
// API key 只放在 Authorization 標頭，不寫進網址、錯誤訊息或 log（NFR-SEC-3）。
package mistral

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

const (
	// DefaultID 是未指定 provider ID 時使用的預設來源 ID。
	DefaultID = "mistral"
	// DefaultBaseURL 是 Mistral API 的預設位址。
	DefaultBaseURL = "https://api.mistral.ai/v1"
	// DefaultModel 是預設的 Voxtral 轉錄模型。
	DefaultModel = "voxtral-mini-transcribe-3"
	// DefaultTiming 是預設的時間粒度（ADR-0003、ADR-0006：Voxtral 只支援 segment 級）。
	DefaultTiming = "segment"
)

// key 被拒或格式錯誤時給使用者看的訊息與修正動作（SRC-R10）。
const (
	MsgKeyRejected = "Mistral 拒絕了 API key。請確認 API key 正確、帳號仍有額度。"
	ActionSetKey   = "設定 API key"
	// MsgKeyMalformed 是 API key 含控制字元（例如貼上時多了換行）時的訊息。
	MsgKeyMalformed = "API key 格式不正確。請重新設定 Mistral 的 API key。"
)

const (
	// MaxFileBytes 是 Mistral /v1/audio/transcriptions 單一音檔的大小上限（500 MB）。
	MaxFileBytes int64 = 500 * 1000 * 1000
	// MaxDurationS 是 Mistral /v1/audio/transcriptions 單一音檔的長度上限（60 分鐘）。
	MaxDurationS float64 = 3600
)

// msgFileTooLarge 是音檔超過 MaxFileBytes 時給使用者看的訊息。
const msgFileTooLarge = "音檔超過語音轉錄服務的大小上限（500 MB）。"

// requestTimeout 是整個請求（含上傳音檔）的逾時；回應大小上限用 netguard.LimitFeed（GRD-R5）。
const requestTimeout = 10 * time.Minute

// maxErrorBody 是非 200 回應最多讀取（並丟棄）的 body 大小。
const maxErrorBody = 4 << 10

// ErrNoTranscript 表示 Mistral 回傳的 segments 為空（例如靜音或沒有語音）；呼叫端改用下一個來源。
var ErrNoTranscript = fmt.Errorf("mistral：沒有轉錄結果：%w", errclass.ErrNoResult)

// 401、403 都是 needs_action；ErrNoKey 與 ErrKeyRejected 讓呼叫端分辨「沒設定」與「被拒絕」。
var (
	// ErrNoKey 表示沒有設定 API key（SRC-R10）；不會發出請求。
	ErrNoKey = fmt.Errorf("沒有設定 API key：%w", errclass.ErrNotConfigured)
	// ErrKeyMalformed 表示 API key 含控制字元，不可能放進標頭；不會發出請求。
	ErrKeyMalformed = errors.New("API key 格式不正確")
	// ErrKeyRejected 表示 API key 無效或沒有權限（401、403）。
	ErrKeyRejected = errors.New("API key 無效或沒有權限")
)

// Client 是 Mistral Voxtral 的 HTTP client。
type Client struct {
	// ID 是設定檔 asr.providers.<id> 的名稱；為空時使用 DefaultID。
	ID string
	// HTTP 是對外 HTTP 的 client（netguard 的 Transport）。
	HTTP *http.Client
	// BaseURL 為空時使用 DefaultBaseURL。
	BaseURL string
	// Model 為空時使用 DefaultModel。
	Model string
	// APIKey 是環境變數提供的 API key（SEC-R1 優先）。
	APIKey string
	// KeyFunc 在 APIKey 為空時動態取得 API key（例如由資料庫解密讀取）。
	KeyFunc func(ctx context.Context) (string, error)

	// timeout 非 0 時取代 requestTimeout（讓測試不必真的等數分鐘）。
	timeout time.Duration
}

// SourceID 回傳這個 client 對應的來源 ID。
func (c *Client) SourceID() string {
	if c.ID != "" {
		return c.ID
	}
	return DefaultID
}

// MaxFileBytes 回傳單一音檔的大小上限，超過時呼叫端要先切塊。
func (c *Client) MaxFileBytes() int64 { return MaxFileBytes }

// MaxDurationS 回傳單一音檔的長度上限（秒），超過時呼叫端要先切塊。
func (c *Client) MaxDurationS() float64 { return MaxDurationS }

// TimingGranularity 回傳這個 client 宣告的時間粒度（Voxtral 只支援 segment 級）。
func (c *Client) TimingGranularity() string {
	return DefaultTiming
}

func (c *Client) requestTimeout() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return requestTimeout
}

func (c *Client) resolveKey(ctx context.Context) (string, error) {
	if k := strings.TrimSpace(c.APIKey); k != "" {
		return k, nil
	}
	if c.KeyFunc == nil {
		return "", nil
	}
	k, err := c.KeyFunc(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(k), nil
}

// Configured 回報有沒有 API key；沒有時 Transcribe 不會發出請求。
func (c *Client) Configured(ctx context.Context) (bool, error) {
	key, err := c.resolveKey(ctx)
	if err != nil {
		return false, err
	}
	return key != "", nil
}

// Endpoint 回傳實際使用的 base_url 與 model（空值已換成預設值）；兩者影響結果，屬於快取鍵的 params。
func (c *Client) Endpoint() (baseURL, model string) {
	baseURL, model = strings.TrimSpace(c.BaseURL), strings.TrimSpace(c.Model)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if model == "" {
		model = DefaultModel
	}
	return baseURL, model
}

// Result 是轉錄結果。
type Result struct {
	// Lang 是 BCP-47 語言代碼；API 回報 null 或不認得時為空。
	Lang string
	// Cues 的時間為 segment 級，Timing 為 subtitle.TimingSource。
	Cues []subtitle.Cue
	// DurationS 是 Mistral usage.prompt_audio_seconds 回報的音檔長度（秒）；沒有回報時取最後一個 cue 的結束時間。
	DurationS float64
}

// transcriptionResponse 是 Mistral POST /v1/audio/transcriptions 的 JSON 回應。
type transcriptionResponse struct {
	Language *string `json:"language"`
	Duration float64 `json:"duration"`
	Segments []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
	} `json:"segments"`
	Usage struct {
		PromptAudioSeconds float64 `json:"prompt_audio_seconds"`
	} `json:"usage"`
}

// Transcribe 轉錄 audioPath 的音檔；langHint 是 ISO-639-1 語言提示，空字串表示讓模型自行偵測。
func (c *Client) Transcribe(ctx context.Context, audioPath, langHint string, opts ...Option) (*Result, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	key, err := c.resolveKey(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.fail(errclass.ClassRetryable, "讀取 API key 失敗", err)
	}
	if key == "" {
		return nil, c.fail(errclass.ClassNeedsAction, "", ErrNoKey)
	}
	if hasControlChar(key) {
		return nil, &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: c.SourceID(), Err: ErrKeyMalformed,
			Message: MsgKeyMalformed, Actions: []string{ActionSetKey},
		}
	}
	if c.HTTP == nil {
		return nil, c.fail(errclass.ClassPermanent, "沒有可用的對外連線", nil)
	}
	f, err := os.Open(audioPath)
	if err != nil {
		return nil, c.fail(errclass.ClassPermanent, "無法讀取音檔", err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > MaxFileBytes {
		return nil, &errclass.Error{
			Class: errclass.ClassPermanent, Source: c.SourceID(), Message: msgFileTooLarge,
			Detail: fmt.Sprintf("音檔 %d bytes，超過上限 %d bytes", fi.Size(), MaxFileBytes),
		}
	}

	base, model := c.Endpoint()

	// 確定會送出請求了：先讓呼叫端預留花費（COST-R5），通過之後才開始上傳；結束時回報計費資訊（COST-R1）。
	if o.meter.Before != nil {
		if err := o.meter.Before(ctx, o.expectS); err != nil {
			return nil, err
		}
	}
	res, bill, err := c.send(ctx, f, audioPath, base, model, key, langHint, o.contextBias)
	if o.meter.After != nil {
		o.meter.After(ctx, bill)
	}
	return res, err
}

func (c *Client) send(ctx context.Context, f *os.File, audioPath, base, model, key, langHint string, contextBias []string) (*Result, Billing, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		pw.CloseWithError(writeForm(mw, f, filepath.Base(audioPath), model, langHint, contextBias))
	}()

	reqCtx, cancel := context.WithTimeout(ctx, c.requestTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimRight(base, "/")+"/audio/transcriptions", pr)
	if err != nil {
		pr.Close()
		return nil, Billing{}, c.fail(errclass.ClassPermanent, "", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	// 標頭帶有 API key，所以不跟隨轉址，3xx 當成 permanent。複製 client，不改動呼叫端提供的那一個。
	hc := *c.HTTP
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	switch tr := hc.Transport.(type) {
	case *http.Transport:
		tr = tr.Clone()
		tr.ResponseHeaderTimeout = c.requestTimeout()
		defer tr.CloseIdleConnections()
		hc.Transport = tr
	case interface {
		WithResponseHeaderTimeout(time.Duration) http.RoundTripper
	}:
		hc.Transport = tr.WithResponseHeaderTimeout(c.requestTimeout())
		defer hc.CloseIdleConnections()
	}

	resp, err := hc.Do(req)
	if err != nil {
		pr.Close()
		if ctx.Err() != nil {
			return nil, Billing{}, ctx.Err()
		}
		return nil, Billing{Outcome: OutcomeNetworkError}, c.fail(errclass.ClassRetryable, "", err)
	}
	defer resp.Body.Close()
	defer pr.Close()

	httpErr := Billing{Outcome: OutcomeHTTPError}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
	}
	switch code := resp.StatusCode; {
	case code == http.StatusUnauthorized, code == http.StatusForbidden:
		return nil, httpErr, &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: c.SourceID(), Detail: fmt.Sprintf("HTTP %d", code), Err: ErrKeyRejected,
			Message: MsgKeyRejected, Actions: []string{ActionSetKey},
		}
	case code == http.StatusTooManyRequests || code >= 500:
		return nil, httpErr, c.fail(errclass.ClassRetryable, fmt.Sprintf("HTTP %d", code), nil)
	case code == http.StatusRequestEntityTooLarge:
		return nil, httpErr, c.fail(errclass.ClassPermanent, "HTTP 413（音檔超過 provider 的單檔上限）", nil)
	case code >= 300 && code < 400:
		return nil, httpErr, c.fail(errclass.ClassPermanent, fmt.Sprintf("HTTP %d（不跟隨轉址）", code), nil)
	case code != http.StatusOK:
		return nil, httpErr, c.fail(errclass.ClassPermanent, fmt.Sprintf("HTTP %d", code), nil)
	}

	body, err := io.ReadAll(netguard.LimitBody(resp, netguard.LimitFeed))
	if err != nil {
		if errors.Is(err, netguard.ErrTooLarge) {
			return nil, httpErr, c.fail(errclass.ClassPermanent, "回應超過大小上限", err)
		}
		if ctx.Err() != nil {
			return nil, Billing{}, ctx.Err()
		}
		return nil, Billing{Outcome: OutcomeNetworkError}, c.fail(errclass.ClassRetryable, "讀取回應失敗", err)
	}

	var out transcriptionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, httpErr, c.fail(errclass.ClassRetryable, "回應不是預期的 JSON", err)
	}

	// 200 回應都計費；用量優先取 usage.prompt_audio_seconds，沒有時相容頂層 duration。
	reportedDur := out.Usage.PromptAudioSeconds
	if reportedDur <= 0 || math.IsNaN(reportedDur) || math.IsInf(reportedDur, 0) {
		reportedDur = out.Duration
	}
	bill := Billing{Outcome: OutcomeOK}
	if reportedDur > 0 && !math.IsNaN(reportedDur) && !math.IsInf(reportedDur, 0) {
		bill.DurationS = reportedDur
	}

	var lang string
	if out.Language != nil {
		lang = groq.BCP47(*out.Language)
	}
	res := &Result{Lang: lang, DurationS: bill.DurationS}
	for _, seg := range out.Segments {
		text := strings.TrimSpace(seg.Text)
		if text == "" {
			continue
		}
		start, end := ms(seg.Start), ms(seg.End)
		end = max(end, start)
		res.Cues = append(res.Cues, subtitle.Cue{
			Index: len(res.Cues) + 1, StartMS: start, EndMS: end, Text: text, Timing: subtitle.TimingSource,
		})
	}
	if len(res.Cues) == 0 {
		return nil, bill, c.noTranscriptErr()
	}
	if last := float64(res.Cues[len(res.Cues)-1].EndMS) / 1000; res.DurationS < last {
		res.DurationS = last
	}
	return res, bill, nil
}

// writeForm 寫出 Mistral /audio/transcriptions 的 multipart 欄位；file 放最後。
func writeForm(mw *multipart.Writer, file io.Reader, name, model, langHint string, contextBias []string) error {
	if err := mw.WriteField("model", model); err != nil {
		return err
	}
	// Voxtral 只支援 segment 級時間戳；要求 word 會回 400（plan 第 6.1 節）。
	if err := mw.WriteField("timestamp_granularities", "segment"); err != nil {
		return err
	}
	if langHint != "" {
		if err := mw.WriteField("language", langHint); err != nil {
			return err
		}
	} else {
		// 未指定語言提示時，Mistral 預設回傳 language: null，需帶 return_language=true 才會回報偵測語言。
		if err := mw.WriteField("return_language", "true"); err != nil {
			return err
		}
	}
	for _, term := range contextBias {
		if err := mw.WriteField("context_bias", term); err != nil {
			return err
		}
	}
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, file); err != nil {
		return err
	}
	return mw.Close()
}

func ms(sec float64) int64 {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		return 0
	}
	return int64(math.Round(sec * 1000))
}

func hasControlChar(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func (c *Client) fail(class errclass.Class, detail string, err error) error {
	return &errclass.Error{Class: class, Source: c.SourceID(), Detail: detail, Err: err}
}

func (c *Client) noTranscriptErr() error {
	if c.SourceID() == DefaultID {
		return ErrNoTranscript
	}
	return fmt.Errorf("%s：沒有轉錄結果：%w", c.SourceID(), errclass.ErrNoResult)
}

// Option 是 Transcribe 的選用參數。
type Option func(*options)

type options struct {
	contextBias []string
	meter       Meter
	expectS     float64
}

// 計費的結果（cost_ledger.outcome，COST-R1）。
const (
	OutcomeOK           = groq.OutcomeOK
	OutcomeHTTPError    = groq.OutcomeHTTPError
	OutcomeNetworkError = groq.OutcomeNetworkError
)

// Billing 與 Meter 的定義沿用與 Groq 相同的計費契約。
type Billing = groq.Billing
type Meter = groq.Meter

// WithMeter 為這次轉錄掛上計費掛勾。
func WithMeter(m Meter) Option { return func(o *options) { o.meter = m } }

// WithExpectedDuration 是這次上傳的音訊估算長度（秒），傳給 Meter.Before 預留花費。
func WithExpectedDuration(s float64) Option { return func(o *options) { o.expectS = s } }

// WithContextBias 帶上 Mistral Voxtral 的 context_bias 詞彙提示（COR-R7）。
func WithContextBias(terms []string) Option {
	return func(o *options) { o.contextBias = append([]string(nil), terms...) }
}

// MeterOf 解析 opts 中的計費掛勾與估算長度；供測試替身模擬計費。
func MeterOf(opts ...Option) (Meter, float64) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return o.meter, o.expectS
}

const (
	// MaxContextBiasTerms 與 MaxContextBiasRunes 限制送給 Mistral 的詞彙提示大小，
	// 避免過長的詞彙表擠壓音訊與 prompt 共用的 65,536 token context window。
	MaxContextBiasTerms = 100
	MaxContextBiasRunes = 2000
)

// ContextBiasTerms 整理詞彙表作為 Mistral 的 context_bias 陣列：去空白、跳過空項、保留順序並套用合理上限。
func ContextBiasTerms(terms []string) []string {
	var out []string
	runes := 0
	for _, t := range terms {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		r := utf8.RuneCountInString(t)
		if len(out) >= MaxContextBiasTerms || runes+r > MaxContextBiasRunes {
			break
		}
		out = append(out, t)
		runes += r
	}
	return out
}

// PingRequest 組出測試連線用的請求（SEC-R11）：GET <base>/models，帶認證、不產生費用。
func (c *Client) PingRequest(ctx context.Context) (*http.Request, error) {
	key, err := c.resolveKey(ctx)
	if err != nil {
		return nil, c.fail(errclass.ClassRetryable, "讀取 API key 失敗", err)
	}
	if key == "" {
		return nil, &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: c.SourceID(), Err: ErrNoKey,
			Message: fmt.Sprintf("ASR provider %s 沒有設定 API key。", c.SourceID()), Actions: []string{ActionSetKey},
		}
	}
	if hasControlChar(key) {
		return nil, &errclass.Error{
			Class: errclass.ClassNeedsAction, Source: c.SourceID(), Err: ErrKeyMalformed,
			Message: MsgKeyMalformed, Actions: []string{ActionSetKey},
		}
	}
	base, _ := c.Endpoint()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/models", nil)
	if err != nil {
		return nil, c.fail(errclass.ClassPermanent, "", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// ModelsRequest 組出取得可用模型清單的請求（GET <base>/models），沿用 PingRequest 的認證與錯誤分類。
func (c *Client) ModelsRequest(ctx context.Context) (*http.Request, error) {
	return c.PingRequest(ctx)
}
