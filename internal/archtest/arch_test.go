// Package archtest 以 Go 原生套件圖與 AST 檢查強制守護模組分層與依賴邊界（Layer 2）。
//
// 設計原則：
//   - 不依賴外部二進位，隨 go test ./... 與 make arch 立即執行；
//   - 既有乾淨邊界（sqlcdb、internal/hub、os/exec、純領域葉套件、核心下層方向）採硬規則 0 容忍；
//   - 歷史遺留耦合（internal/api 直接匯入底層套件）採單向棘輪（ratchet）：禁止新增，且清理後須刪減白名單。
package archtest

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePrefix = "github.com/cxyfer/notesteme/"

type listedPkg struct {
	Dir        string   `json:"Dir"`
	ImportPath string   `json:"ImportPath"`
	GoFiles    []string `json:"GoFiles"`
	Imports    []string `json:"Imports"`
	Deps       []string `json:"Deps"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func loadPackages(t *testing.T) []listedPkg {
	t.Helper()
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-json", "./cmd/...", "./internal/...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list 失敗：%v", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	var pkgs []listedPkg
	for {
		var p listedPkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("解析 go list JSON 失敗：%v", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

func relPath(importPath string) string {
	return strings.TrimPrefix(importPath, modulePrefix)
}

// TestSQLCDBEncapsulation 確保 sqlc 產生的 sqlcdb 套件只能由緊鄰上層 store 套件匯入。
func TestSQLCDBEncapsulation(t *testing.T) {
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		for _, imp := range p.Imports {
			if !strings.HasPrefix(imp, modulePrefix) {
				continue
			}
			target := relPath(imp)
			if strings.HasSuffix(target, "/sqlcdb") {
				parent := strings.TrimSuffix(target, "/sqlcdb")
				if src != parent {
					t.Errorf("違規匯入 sqlcdb：%s 不可直接匯入 %s（只允許 %s）", src, target, parent)
				}
			}
		}
	}
}

// TestHubIsolation 確保 Client 與 Hub 程式碼嚴格隔離：internal/hub/... 只允許 Hub 自身與 cmd/notesteme-hub 匯入。
func TestHubIsolation(t *testing.T) {
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		isHubSide := src == "internal/hub" || strings.HasPrefix(src, "internal/hub/") || src == "cmd/notesteme-hub"
		if isHubSide {
			continue
		}
		for _, imp := range p.Imports {
			target := relPath(imp)
			if target == "internal/hub" || strings.HasPrefix(target, "internal/hub/") {
				t.Errorf("跨服務違規匯入：%s（Client 端）不可匯入 Hub 套件 %s", src, target)
			}
		}
	}
}

// TestOSExecEncapsulation 確保正式程式碼只能透過 internal/toolexec 執行或搜尋外部程序（ADR-0009）。
func TestOSExecEncapsulation(t *testing.T) {
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		if src == "internal/toolexec" {
			continue
		}
		if slices.Contains(p.Imports, "os/exec") {
			t.Errorf("違規匯入 os/exec：%s 必須透過 internal/toolexec（Runner 或 SystemLookPath）", src)
		}
	}
}

// TestPureLeafPackages 確保純領域葉套件保持無副作用、不反向依賴儲存層、網路層或流程引擎。
func TestPureLeafPackages(t *testing.T) {
	pureLeaves := map[string]bool{
		"internal/clock":      true,
		"internal/compat":     true,
		"internal/errclass":   true,
		"internal/faultpoint": true,
		"internal/invariant":  true,
		"internal/langdetect": true,
		"internal/langtag":    true,
		"internal/notes":      true,
		"internal/pathguard":  true,
		"internal/profile":    true,
		"internal/subtitle":   true,
		"internal/validate":   true,
		"internal/zhconv":     true,
	}
	forbidden := []string{
		"database/sql",
		"net/http",
		"os/exec",
		modulePrefix + "internal/api",
		modulePrefix + "internal/app",
		modulePrefix + "internal/cli",
		modulePrefix + "internal/pipeline",
		modulePrefix + "internal/queue",
		modulePrefix + "internal/store",
		modulePrefix + "internal/worker",
	}
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		if !pureLeaves[src] {
			continue
		}
		for _, imp := range p.Imports {
			if slices.Contains(forbidden, imp) || strings.HasPrefix(imp, modulePrefix+"internal/hub") {
				t.Errorf("純領域葉套件 %s 不可匯入 %s", src, relPath(imp))
			}
		}
	}
}

// TestDownwardCoreHierarchy 確保下層基礎元件（store、queue、worker）不反向依賴上層（pipeline、api、app、cli、mcptools）。
func TestDownwardCoreHierarchy(t *testing.T) {
	coreLower := map[string]bool{
		"internal/store":  true,
		"internal/queue":  true,
		"internal/worker": true,
	}
	upper := []string{
		modulePrefix + "internal/api",
		modulePrefix + "internal/app",
		modulePrefix + "internal/cli",
		modulePrefix + "internal/mcptools",
		modulePrefix + "internal/pipeline",
	}
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		if !coreLower[src] {
			continue
		}
		for _, imp := range p.Imports {
			if slices.Contains(upper, imp) {
				t.Errorf("違反分層方向：基礎套件 %s 不可反向匯入上層套件 %s", src, relPath(imp))
			}
		}
	}
}

// TestAPILowLevelRatchet 以單向棘輪限制 internal/api 對底層套件的直接匯入：
// 既有檔案列於基線白名單，禁止任何新檔案直接繞過服務層；既有檔案移除依賴時須同步刪減白名單。
func TestAPILowLevelRatchet(t *testing.T) {
	restricted := map[string]bool{
		modulePrefix + "internal/store":       true,
		modulePrefix + "internal/queue":       true,
		modulePrefix + "internal/media":       true,
		modulePrefix + "internal/tools/ytdlp": true,
		modulePrefix + "internal/pathguard":   true,
		modulePrefix + "internal/netguard":    true,
	}
	// 既有基線（單向棘輪：只減不增；internal/media 與 internal/netguard 已全數清除）
	baseline := map[string]bool{
		"api.go -> internal/pathguard":        true,
		"api.go -> internal/queue":            true,
		"api.go -> internal/store":            true,
		"batch.go -> internal/store":          true,
		"costs.go -> internal/store":          true,
		"glossaries.go -> internal/store":     true,
		"importfile.go -> internal/pathguard": true,
		"items.go -> internal/store":          true,
		"queue.go -> internal/queue":          true,
		"search.go -> internal/store":         true,
		"tools.go -> internal/tools/ytdlp":    true,
		"views.go -> internal/store":          true,
	}

	apiDir := filepath.Join(repoRoot(t), "internal", "api")
	entries, err := os.ReadDir(apiDir)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	fset := token.NewFileSet()
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(apiDir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s 失敗：%v", name, err)
		}
		for _, spec := range f.Imports {
			imp := strings.Trim(spec.Path.Value, `"`)
			if !restricted[imp] {
				continue
			}
			key := name + " -> " + relPath(imp)
			seen[key] = true
			if !baseline[key] {
				t.Errorf("internal/api 新增違規底層依賴：%s（請經由領域服務介面，不可直接匯入底層套件）", key)
			}
		}
	}
	for key := range baseline {
		if !seen[key] {
			t.Errorf("internal/api 棘輪白名單有過期項目 %q，請從 baseline 移除以鎖緊邊界", key)
		}
	}
}

// TestProfilePackagePurity 確保 internal/profile 連同全部轉移依賴（Deps）都維持零 IO／DB／HTTP／行程純度。
func TestProfilePackagePurity(t *testing.T) {
	forbidden := []string{
		"database/sql",
		"net/http",
		"os/exec",
		modulePrefix + "internal/api",
		modulePrefix + "internal/app",
		modulePrefix + "internal/cli",
		modulePrefix + "internal/pipeline",
		modulePrefix + "internal/queue",
		modulePrefix + "internal/store",
		modulePrefix + "internal/worker",
	}
	found := false
	for _, p := range loadPackages(t) {
		if relPath(p.ImportPath) != "internal/profile" {
			continue
		}
		found = true
		for _, dep := range p.Deps {
			if slices.Contains(forbidden, dep) || strings.HasPrefix(dep, modulePrefix+"internal/hub") {
				t.Errorf("internal/profile 不可直接或間接依賴 %s", relPath(dep))
			}
		}
	}
	if !found {
		t.Fatal("找不到 internal/profile 套件")
	}
}

// TestPipelineSubdomainHierarchy 確保自 internal/pipeline 抽離的外圍子領域套件保持單向依賴，
// 不可反向匯入 internal/pipeline、上層傳輸層或 Hub 套件。
func TestPipelineSubdomainHierarchy(t *testing.T) {
	subdomains := map[string]bool{
		"internal/bundleops":  true,
		"internal/estimate":   true,
		"internal/playground": true,
		"internal/profile":    true,
	}
	forbidden := []string{
		modulePrefix + "internal/pipeline",
		modulePrefix + "internal/api",
		modulePrefix + "internal/app",
		modulePrefix + "internal/cli",
		modulePrefix + "internal/mcptools",
	}
	for _, p := range loadPackages(t) {
		src := relPath(p.ImportPath)
		if !subdomains[src] {
			continue
		}
		for _, imp := range p.Imports {
			if slices.Contains(forbidden, imp) || strings.HasPrefix(imp, modulePrefix+"internal/hub") {
				t.Errorf("違反管線子領域分層：%s 不可反向匯入 %s", src, relPath(imp))
			}
		}
	}
}
