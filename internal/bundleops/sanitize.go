// Package bundleops 封裝 bundle 匯入／匯出的安全清理、洩漏檢查、衝突判斷與檔案同步邏輯。
// 套件位於 internal/pipeline 之下，不反向依賴核心管線引擎，並可供 Hub 分享與日誌遮蔽共用。
package bundleops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/bundle"
	"github.com/cxyfer/notesteme/internal/profile"
)

// ErrBundleLeak 表示組好的 bundle 含有本機路徑或 secret（BND-R2 的最後一道檢查）；這是程式錯誤，回 500。
var ErrBundleLeak = errors.New("bundle 含有本機路徑或 secret，已停止匯出")

// SourceHub 是從 Hub 取得的字幕的來源 ID（steps.md 第 3 節）與 executor。
const SourceHub = "hub"

var (
	// CookieKey 比對 provenance 或環境變數中與 cookie 相關的鍵名。
	CookieKey = regexp.MustCompile(`(?i)cookie`)
	// WindowsPath 比對以磁碟代號開頭的 Windows 路徑（C:/、C:\）。
	WindowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// secretKeyParts 是鍵名正規化（小寫、去掉 _ 與 -）之後，含有就視為 secret 的子字串（BND N11，安全修補 B 起改成子字串比對：
// accessToken、private_key、x-api-key 這類寫法原本會漏掉）。
var secretKeyParts = []string{"apikey", "accesskey", "privatekey", "secretkey", "masterkey", "signingkey", "token", "secret",
	"password", "passwd", "passphrase", "authorization", "credential", "bearer", "sessionid", "signature"}

// secretKeyExact 只在整個鍵名（正規化後）相同時才視為 secret：當子字串會誤刪 author、needs_auth 等合法欄位。
var secretKeyExact = []string{"auth", "pass", "pwd", "sid"}

// IsSecretKey 回報鍵名像不像 secret。計數欄位（max_tokens、input_tokens 這類以 tokens 結尾的）不算。
func IsSecretKey(k string) bool {
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(k))
	if slices.Contains(secretKeyExact, n) {
		return true
	}
	for _, part := range secretKeyParts {
		if !strings.Contains(n, part) {
			continue
		}
		if part == "token" && strings.HasSuffix(n, "tokens") && strings.Count(n, "token") == 1 {
			continue
		}
		return true
	}
	return false
}

// SanitizeProvenance 去掉來源紀錄中的 secrets 與本機路徑：像 secret 的欄位刪除；cookie 只留布林值 cookies_used；
// 路徑只留檔名；網址去掉帳密與 query，指向本機或私有網段的網址整個刪除。沒有可以留下的內容時回傳 {}。
func SanitizeProvenance(raw json.RawMessage) json.RawMessage {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return json.RawMessage(`{}`)
	}
	m, ok := sanitizeValue(v).(map[string]any)
	if !ok || m == nil {
		return json.RawMessage(`{}`)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func sanitizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		cookies := false
		sawCookie := false
		for k, x := range t {
			switch {
			case k == "cookies_used":
				sawCookie = true
				cookies = cookies || truthy(x)
			case CookieKey.MatchString(k):
				sawCookie = true
				cookies = cookies || truthy(x)
			case IsSecretKey(k):
			default:
				if s, drop := sanitizeOne(x); !drop {
					out[k] = s
				}
			}
		}
		if sawCookie {
			out["cookies_used"] = cookies
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for _, x := range t {
			if s, drop := sanitizeOne(x); !drop {
				out = append(out, s)
			}
		}
		return out
	}
	return v
}

// sanitizeOne 清理一個值；drop 為 true 代表整個刪除。
func sanitizeOne(v any) (any, bool) {
	s, ok := v.(string)
	if !ok {
		return sanitizeValue(v), false
	}
	return sanitizeString(s)
}

func sanitizeString(s string) (string, bool) {
	// 磁碟代號（C:/、C:\）先當成路徑：單一字母的 scheme 不是網址。
	if WindowsPath.MatchString(s) {
		return BaseName(s), false
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return "", true
		}
		if privateHost(u.Hostname()) {
			return "", true
		}
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		return u.String(), false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `\\`) {
		return BaseName(s), false
	}
	return s, false
}

func privateHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || !strings.Contains(h, ".") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified())
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		return t.String() != "0"
	case map[string]any:
		return len(t) > 0
	case []any:
		return len(t) > 0
	}
	return true
}

// ImportProvenance 保留原本的來源紀錄，加上 imported_from 與 verified: false；executor 是 agent 時加上 model_verified: false（BND-R8）。
// bundle 自帶的同名欄位一律被覆寫；自稱 executor: hub 者一律降級為 import（BND 待決問題 N27）。
func ImportProvenance(raw json.RawMessage, by bundle.CreatedBy, bundleSHA string, now time.Time) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		obj = map[string]json.RawMessage{}
	}
	set := func(k string, v any) error {
		b, err := json.Marshal(v)
		obj[k] = b
		return err
	}
	if err := set("imported_from", map[string]string{"instance_id": by.InstanceID, "app_version": by.AppVersion,
		"bundle_sha256": bundleSHA, "imported_at": now.Format(time.RFC3339)}); err != nil {
		return nil, err
	}
	if err := set("verified", false); err != nil {
		return nil, err
	}
	var executor string
	if e, ok := obj["executor"]; ok {
		_ = json.Unmarshal(e, &executor)
	}
	// bundle 自稱 executor: hub 不可信：分享時 hub 來源可以略過「需要登入」的檢查並帶上 hub_origin（HSHR-R4、R6），
	// 所以改成 import，原本的值與 hub_origin 改名保留（BND 待決問題 N27）。
	if executor == SourceHub {
		executor = ExecutorImport
		if err := set("executor", ExecutorImport); err != nil {
			return nil, err
		}
		if err := set("imported_executor", SourceHub); err != nil {
			return nil, err
		}
		if o, ok := obj["hub_origin"]; ok {
			obj["imported_hub_origin"] = o
			delete(obj, "hub_origin")
		}
	}
	if executor == profile.ExecutorAgent {
		if err := set("model_verified", false); err != nil {
			return nil, err
		}
	} else {
		delete(obj, "model_verified")
	}
	return json.Marshal(obj)
}

// LeakConfig 描述收集洩漏檢查目標字串（本機路徑與 secret 明文）所需的環境資訊。
type LeakConfig struct {
	DataDir      string
	Roots        []string
	Env          map[string]string
	SecretValues func(context.Context) ([]string, error)
}

// CollectLeakNeedles 回傳不能出現在 bundle 中的字串：paths 是本機路徑（資料目錄、本機檔案的根目錄、家目錄），
// secrets 是環境變數中像 secret 的值與資料庫中所有 secret 的明文（至少 8 個字元，避免誤判）。
func CollectLeakNeedles(ctx context.Context, cfg LeakConfig) (paths, secrets []string, err error) {
	add := func(s string) {
		s = strings.TrimRight(s, `/\`)
		if len(s) >= 2 {
			paths = append(paths, s)
		}
	}
	if cfg.DataDir != "" {
		add(cfg.DataDir)
		if abs, err := filepath.Abs(cfg.DataDir); err == nil {
			add(abs)
		}
	}
	for _, r := range cfg.Roots {
		add(r)
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
	}
	for k, v := range cfg.Env {
		if len(v) >= 8 && (IsSecretKey(k) || CookieKey.MatchString(k)) {
			secrets = append(secrets, v)
		}
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "NOTESTEME_") && len(v) >= 8 && (IsSecretKey(k) || CookieKey.MatchString(k)) {
			secrets = append(secrets, v)
		}
	}
	if cfg.SecretValues != nil {
		vals, err := cfg.SecretValues(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, v := range vals {
			if len(v) >= 8 {
				secrets = append(secrets, v)
			}
		}
	}
	return paths, secrets, nil
}

// isPathNameByte 回報 b 是否屬於路徑段中的名稱字元。
func isPathNameByte(b byte) bool {
	return b == '_' || b == '-' || b == '.' || b == '~' || b == '+' || b == '@' ||
		(b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b >= 0x80
}

// ContainsPath 回報 hay 中是否出現完整的路徑 needle：前面是開頭或不是名稱字元與 '/'，後面是結尾、'/'、'\' 或不是名稱字元
// （/data 不會命中 /database 或 /home/u/data）。
func ContainsPath(hay []byte, needle string) bool {
	n := []byte(needle)
	for off := 0; ; {
		i := bytes.Index(hay[off:], n)
		if i < 0 {
			return false
		}
		i += off
		end := i + len(n)
		before := i == 0 || (!isPathNameByte(hay[i-1]) && hay[i-1] != '/')
		after := end == len(hay) || hay[end] == '/' || hay[end] == '\\' || !isPathNameByte(hay[end])
		if before && after {
			return true
		}
		off = i + 1
	}
}

// CheckLeak 是匯出前的最後一道檢查：manifest（影音 metadata 與清理過的來源紀錄，產品組出的欄位）不能含本機路徑；
// 任何項目都不能含 secret 的值。字幕與筆記的本文是使用者的內容，提到 /data 這類字串不算洩漏。
func CheckLeak(ctx context.Context, log *slog.Logger, cfg LeakConfig, man bundle.OutManifest, entries []bundle.OutEntry) error {
	mj, err := json.Marshal(man)
	if err != nil {
		return err
	}
	paths, secrets, err := CollectLeakNeedles(ctx, cfg)
	if err != nil {
		return err
	}
	leak := func(what string) error {
		if log != nil {
			log.ErrorContext(ctx, "bundle 含有本機路徑或 secret", "entry", what)
		}
		return ErrBundleLeak
	}
	for _, n := range paths {
		if ContainsPath(mj, n) {
			return leak(bundle.ManifestName)
		}
	}
	// 檔案項目每個只讀一次，記下出現了哪些 secret；判定的順序與在記憶體中比對時相同。
	found := map[int][]bool{}
	contains := func(i int, k int) (bool, error) {
		e := entries[i]
		if e.File == "" {
			return bytes.Contains(e.Data, []byte(secrets[k])), nil
		}
		if _, ok := found[i]; !ok {
			f, err := FileContainsAny(e.File, secrets)
			if err != nil {
				return false, err
			}
			found[i] = f
		}
		return found[i][k], nil
	}
	for k, n := range secrets {
		if bytes.Contains(mj, []byte(n)) {
			return leak(bundle.ManifestName)
		}
		for i, e := range entries {
			hit, err := contains(i, k)
			if err != nil {
				return err
			}
			if hit {
				return leak(e.Path)
			}
		}
	}
	return nil
}

// FileContainsAny 逐段讀檔，回報每個 needle 是否出現在檔案中；相鄰兩段之間保留 (最長的 needle − 1) 個位元組，
// 跨段的出現也找得到。
func FileContainsAny(path string, needles []string) ([]bool, error) {
	out := make([]bool, len(needles))
	keep := 0
	for _, n := range needles {
		keep = max(keep, len(n)-1)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const chunk = 64 << 10
	buf := make([]byte, keep+chunk)
	carry := 0
	for {
		n, err := io.ReadFull(f, buf[carry:])
		data := buf[:carry+n]
		for k, nd := range needles {
			if !out[k] && bytes.Contains(data, []byte(nd)) {
				out[k] = true
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		carry = min(keep, len(data))
		copy(buf, data[len(data)-carry:])
	}
}
