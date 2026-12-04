package providers

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
)

// MaxBaseURLLen 是 base_url 的最大字元數上限。
const MaxBaseURLLen = 512

var (
	// ErrInvalidBaseURL 表示 base_url 格式不正確（含 query、fragment、userinfo、空白或控制字元等）。
	ErrInvalidBaseURL = errors.New("base_url 格式不正確。")
	// ErrHTTPRequiresPrivate 表示嘗試對非設定檔允許的私有位址使用明文 http://。
	ErrHTTPRequiresPrivate = errors.New("只有設定檔允許的私有位址可以使用 http，其餘請使用 https。")
)

// ValidateBaseURL 嚴格驗證 API provider 的 base_url。
// 空字串代表使用官方預設位址，視為合法。
func ValidateBaseURL(raw string, allowPrivate netguard.Allowlist) error {
	if raw == "" {
		return nil
	}
	if len(raw) > MaxBaseURLLen {
		return ErrInvalidBaseURL
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return ErrInvalidBaseURL
	}
	if strings.Contains(raw, "#") {
		return ErrInvalidBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ErrInvalidBaseURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ErrInvalidBaseURL
	}
	if u.Host == "" || u.Hostname() == "" {
		return ErrInvalidBaseURL
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return ErrInvalidBaseURL
		}
	}
	if u.User != nil {
		return ErrInvalidBaseURL
	}
	if u.RawQuery != "" || u.ForceQuery {
		return ErrInvalidBaseURL
	}
	if u.Fragment != "" {
		return ErrInvalidBaseURL
	}
	if scheme == "http" {
		// 驗證層對明顯公網或未配置 allow_private 的明文 http:// 先行拒絕；
		// 實際撥接時 netguard.NewCredentialClient 仍會對解析出的所有 IP 再做雙重強制檢查。
		if len(allowPrivate.Prefixes) == 0 && len(allowPrivate.Hosts) == 0 {
			return ErrHTTPRequiresPrivate
		}
		host := u.Hostname()
		if ip, err := netip.ParseAddr(host); err == nil {
			if err := netguard.AllowPrivateHTTP(host, ip, allowPrivate); err != nil {
				return ErrHTTPRequiresPrivate
			}
		} else if len(allowPrivate.Prefixes) == 0 && !allowPrivateContainsHost(allowPrivate, host) {
			return ErrHTTPRequiresPrivate
		}
	}
	return nil
}

func allowPrivateContainsHost(allow netguard.Allowlist, host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, ah := range allow.Hosts {
		if strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ah), ".")) == h {
			return true
		}
	}
	return false
}

// OfficialDefaultBaseURL 回傳指定 (kind, type) 的官方預設端點位址；無官方預設時回傳空字串。
func OfficialDefaultBaseURL(kind, typ string) string {
	switch kind {
	case KindLLM:
		switch typ {
		case llm.TypeAnthropic:
			return llm.DefaultAnthropicBaseURL
		case llm.TypeOpenAI:
			return llm.DefaultOpenAIBaseURL
		case llm.TypeGemini:
			return llm.DefaultGeminiBaseURL
		}
	case KindASR:
		switch typ {
		case IDGroq:
			return groq.DefaultBaseURL
		case config.ASRTypeOpenAICompatible:
			return groq.OpenAIDefaultBaseURL
		case config.ASRTypeMistral:
			return mistral.DefaultBaseURL
		}
	}
	return ""
}

// NormalizeURL 將合法的 http/https URL 之 scheme 與 host 轉為小寫，並移除尾端斜線。
func NormalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return strings.TrimRight(u.String(), "/")
}

// EffectiveBaseURL 展開空字串為官方預設位址後正規化（小寫 scheme/host 並去除尾端斜線）。
func EffectiveBaseURL(kind, typ, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = OfficialDefaultBaseURL(kind, typ)
	}
	return NormalizeURL(raw)
}

// IsOfficialDefaultBaseURL 回報 raw（空字串或顯式填入）是否指向該 (kind, type) 的官方預設位址。
func IsOfficialDefaultBaseURL(kind, typ, raw string) bool {
	def := OfficialDefaultBaseURL(kind, typ)
	if def == "" {
		return false
	}
	if strings.TrimSpace(raw) == "" {
		return true
	}
	return EffectiveBaseURL(kind, typ, raw) == EffectiveBaseURL(kind, typ, def)
}

// NormalizeStoredBaseURL 將存入 DB 的 base_url 歸一化：官方預設位址一律存為 ""，其餘存正規化後網址。
func NormalizeStoredBaseURL(kind, typ, raw string) string {
	if strings.TrimSpace(raw) == "" || IsOfficialDefaultBaseURL(kind, typ, raw) {
		return ""
	}
	return NormalizeURL(raw)
}
