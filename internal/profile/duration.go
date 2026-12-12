package profile

import (
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 輸出與字幕來源的純設定常數，與 internal/output、internal/source/supadata 對齊，讓 profile 維持零 IO 依賴。
const (
	outputTargetSidecar = "sidecar"
	outputTargetFolder  = "folder"
	outputTargetVault   = "vault"

	outputPolicySaveAsNew = "save_as_new"
	outputPolicySkip      = "skip"

	supadataModeNative   = "native"
	supadataModeGenerate = "generate"
	supadataModeAuto     = "auto"
)

var (
	outputFormats = []string{"srt", "vtt", "txt", "cues-json", "ass", "bilingual-srt"}
	langPattern   = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
)

func validLang(s string) bool { return langPattern.MatchString(s) }

func validSupadataMode(s string) bool {
	return slices.Contains([]string{supadataModeNative, supadataModeGenerate, supadataModeAuto}, s)
}

var errInvalidDuration = errors.New("無效的期間字串")

// ParseDuration 解析期間字串，支援整數天數前綴（例如 30d、1d12h）與大於 0 的 Go duration（例如 24h、10m）。
// 規則與 auth.ParseTokenDuration 完全一致：拒絕空字串、前後空白、0、負數與 '+' 前綴。
func ParseDuration(s string) (time.Duration, error) {
	if s == "" || strings.TrimSpace(s) != s {
		return 0, errInvalidDuration
	}
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		return 0, errInvalidDuration
	}
	if before, after, hasDay := strings.Cut(s, "d"); hasDay {
		if before == "" || strings.ContainsFunc(before, func(r rune) bool { return r < '0' || r > '9' }) {
			return 0, errInvalidDuration
		}
		days, err := strconv.ParseInt(before, 10, 64)
		if err != nil || days <= 0 || days > int64(math.MaxInt64/(24*time.Hour)) {
			return 0, errInvalidDuration
		}
		total := time.Duration(days) * 24 * time.Hour
		if after != "" {
			if strings.Contains(after, "d") || strings.HasPrefix(after, "+") || strings.HasPrefix(after, "-") {
				return 0, errInvalidDuration
			}
			sub, err := time.ParseDuration(after)
			if err != nil || sub < 0 || total > math.MaxInt64-sub {
				return 0, errInvalidDuration
			}
			total += sub
		}
		return total, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errInvalidDuration
	}
	return d, nil
}
