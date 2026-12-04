// Package cmdasr 以設定檔定義的本機指令執行語音轉錄（ADR-0006、SEC-R3）：
// 參數僅展開模板變數，以 argv 陣列直接傳給子程序（不經過 shell）；
// 環境變數嚴格依 env_allowlist 從注入的環境映射挑選，絕不繼承程序自己的環境；
// 輸出檔案強制限制在隔離的輸出目錄之內，並檢查檔案類型與大小上限。
package cmdasr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

const (
	// MaxOutputBytes 是 command ASR 輸出檔案的大小上限（32 MiB，NFR-SEC-6）。
	MaxOutputBytes int64 = 32 << 20
	// defaultTimeout 是未指定逾時時的預設執行時間上限。
	defaultTimeout = 30 * time.Minute
	// ActionEditConfig 是指令找不到或沒有執行權限時給使用者的修正動作。
	ActionEditConfig = "修改設定檔"
)

// Result 是本機指令語音轉錄的結果。
type Result struct {
	Lang      string
	Cues      []subtitle.Cue
	Timing    string
	DurationS float64
}

// Client 執行設定檔中 type 為 command 的語音轉錄 provider。
type Client struct {
	Provider config.ASRProvider
	Runner   toolexec.Runner
	Env      map[string]string
	// LookPath 尋找可執行檔；nil 時使用 exec.LookPath。
	LookPath func(string) (string, error)
	// Timeout 覆寫預設執行逾時；<= 0 時使用 defaultTimeout。
	Timeout time.Duration
}

// SourceID 回傳這個 provider 宣告的來源 ID。
func (c *Client) SourceID() string { return c.Provider.ID }

// Spec 回傳這個 client 對應的設定檔規格（供計算快取鍵與參數雜湊使用）。
func (c *Client) Spec() config.ASRProvider { return c.Provider }

// CacheIdentity 回傳會影響轉錄結果的執行環境與執行檔指紋（僅回傳 SHA-256 雜湊，不洩漏環境變數值或本機路徑）。
func (c *Client) CacheIdentity() string {
	h := sha256.New()
	for _, kv := range buildEnv(c.Provider.EnvAllowlist, c.Env) {
		h.Write([]byte(kv))
		h.Write([]byte{0})
	}
	if len(c.Provider.Command) > 0 {
		if bin, err := c.resolveBinary(c.Provider.Command[0]); err == nil {
			h.Write([]byte("bin:"))
			h.Write([]byte(bin))
			if st, serr := os.Stat(bin); serr == nil {
				fmt.Fprintf(h, "|%d|%d", st.Size(), st.ModTime().UnixNano())
			}
		} else {
			h.Write([]byte("unresolved:"))
			h.Write([]byte(c.Provider.Command[0]))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TimingGranularity 回傳這個來源宣告的預設時間粒度。
func (c *Client) TimingGranularity() string {
	if c.Provider.Timing != "" {
		return c.Provider.Timing
	}
	if c.Provider.Output.Format == "whisperx-json" {
		return "segment"
	}
	return "cue"
}

// Transcribe 執行 command provider 轉錄 audioPath；dir 是這次轉錄專用的暫存目錄，由呼叫端清除。
func (c *Client) Transcribe(ctx context.Context, audioPath, dir, langHint string) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := c.SourceID()
	if c.Provider.Type != config.ASRTypeCommand || len(c.Provider.Command) == 0 {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "不是有效的 command provider 設定"}
	}
	if c.Runner == nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "沒有可用的指令執行器"}
	}

	bin, err := c.resolveBinary(c.Provider.Command[0])
	if err != nil {
		return nil, err
	}

	outDir, err := prepareOutDir(dir)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "無法建立隔離的輸出目錄", Err: err}
	}

	base := filepath.Base(audioPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	repl := strings.NewReplacer(
		"{audio}", audioPath,
		"{out}", outDir,
		"{stem}", stem,
		"{lang}", groq.LangHint(langHint),
	)

	// 展開前先檢查輸出路徑是否嚴格落在 outDir 之內，避免在執行指令前就存在逃逸路徑。
	expandedOut := repl.Replace(c.Provider.Output.Path)
	relOut, err := resolveOutputRel(outDir, expandedOut)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "輸出路徑不在隔離目錄之內", Err: err}
	}

	args := make([]string, 0, len(c.Provider.Command)-1)
	for _, a := range c.Provider.Command[1:] {
		args = append(args, repl.Replace(a))
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	res, err := c.Runner.Run(ctx, toolexec.Cmd{
		Path:    bin,
		Args:    args,
		Dir:     outDir,
		Timeout: timeout,
		Env:     buildEnv(c.Provider.EnvAllowlist, c.Env),
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, toolexec.ErrOutputTooLarge) {
			return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "指令輸出超過大小上限", Err: err}
		}
		return nil, &errclass.Error{Class: errclass.ClassRetryable, Source: id, Detail: "執行轉錄指令失敗", Err: err}
	}
	if res.ExitCode != 0 {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: fmt.Sprintf("指令結束碼 %d", res.ExitCode)}
	}

	data, err := readSandboxedOutput(outDir, relOut)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "讀取轉錄輸出失敗", Err: err}
	}

	parsed, err := ParseOutput(c.Provider.Output.Format, c.Provider.Timing, data)
	if err != nil {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: id, Detail: "解析轉錄輸出失敗", Err: err}
	}
	if len(parsed.Cues) == 0 {
		return nil, fmt.Errorf("%s：沒有轉錄結果：%w", id, errclass.ErrNoResult)
	}
	return parsed, nil
}

// resolveBinary 解析 Command[0]；禁止在 Command[0] 使用模板變數。
func (c *Client) resolveBinary(cmd0 string) (string, error) {
	id := c.SourceID()
	if strings.TrimSpace(cmd0) == "" || strings.Contains(cmd0, "{") {
		return "", &errclass.Error{
			Class: errclass.ClassPermanent, Source: id,
			Detail: "command[0] 不合法或包含模板變數",
		}
	}
	notFound := &errclass.Error{
		Class: errclass.ClassNeedsAction, Source: id,
		Message: fmt.Sprintf("找不到 command provider %s 的指令，或沒有執行權限。", id),
		Actions: []string{ActionEditConfig},
	}
	if strings.ContainsRune(cmd0, os.PathSeparator) || strings.Contains(cmd0, "/") {
		abs, err := filepath.Abs(cmd0)
		if err != nil {
			return "", notFound
		}
		st, err := os.Stat(abs)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
			return "", notFound
		}
		return abs, nil
	}
	look := c.LookPath
	if look == nil {
		look = exec.LookPath
	}
	resolved, err := look(cmd0)
	if err != nil || strings.TrimSpace(resolved) == "" {
		return "", notFound
	}
	return resolved, nil
}

// prepareOutDir 在 dir 下建立權限 0700 的隔離輸出目錄 cmd-out。
func prepareOutDir(dir string) (string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	outDir := filepath.Join(absDir, "cmd-out")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(outDir, 0o700); err != nil {
		return "", err
	}
	return outDir, nil
}

// resolveOutputRel 確認展開後的輸出路徑嚴格落在 outDir 之下，並回傳相對路徑。
func resolveOutputRel(outDir, expanded string) (string, error) {
	cleanOut := filepath.Clean(outDir)
	target := expanded
	if !filepath.IsAbs(target) {
		target = filepath.Join(cleanOut, target)
	}
	target = filepath.Clean(target)
	if !strings.HasPrefix(target, cleanOut+string(filepath.Separator)) {
		return "", fmt.Errorf("輸出路徑跳脫隔離目錄")
	}
	rel, err := filepath.Rel(cleanOut, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("輸出路徑不合法")
	}
	return rel, nil
}

// buildEnv 只依 EnvAllowlist 從注入的 vars 組出環境變數；一律回傳非 nil 切片，
// 確保 toolexec 不會繼承程序環境或使用預設 allowlist。
func buildEnv(allowlist []string, vars map[string]string) []string {
	env := []string{}
	seen := make(map[string]bool, len(allowlist))
	for _, name := range allowlist {
		if seen[name] {
			continue
		}
		seen[name] = true
		if v, ok := vars[name]; ok {
			env = append(env, name+"="+v)
		}
	}
	slices.Sort(env)
	return env
}

// readSandboxedOutput 透過 os.OpenRoot(outDir) 以 O_RDONLY|O_NONBLOCK 讀取輸出檔，
// 拒絕任何 symlink、非常規檔案或超過 MaxOutputBytes 的檔案。
func readSandboxedOutput(outDir, relPath string) ([]byte, error) {
	root, err := os.OpenRoot(outDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	lfi, err := root.Lstat(relPath)
	if err != nil {
		return nil, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("輸出路徑不可以是符號連結")
	}

	f, err := root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("輸出檔案不是一般檔案")
	}
	if fi.Size() > MaxOutputBytes {
		return nil, fmt.Errorf("輸出檔案超過大小上限（%d bytes）", MaxOutputBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxOutputBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxOutputBytes {
		return nil, fmt.Errorf("輸出檔案超過大小上限（%d bytes）", MaxOutputBytes)
	}
	return data, nil
}
