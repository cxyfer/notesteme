# AST Codemods（語法樹批次改寫）

全 repo 的重複型別遷移、API 簽章升級或重構改寫，一律使用語法樹（AST）工具而非文字 find-and-replace，避免誤改註解、字串常值或非目標套件的同名符號（Layer 1）。

## 工具選用

1. **Go 語意範本改寫（`eg`）**：鎖定在 `tools/go.mod`，適合以型別感知方式替換運算式：
   ```bash
   go tool -modfile=tools/go.mod eg -t <template.go> -w ./internal/...
   ```
2. **Go 自訂 AST 腳本（`scripts/codemods/*`）**：使用標準庫 `go/parser` + `go/ast` + `go/format`，適合精準修改宣告結構（例如將未具名 `const` 群組升級為具名列舉型別）：
   ```bash
   go run ./scripts/codemods/consttype -file internal/cost/service.go -prefix Source -type PriceSource -write
   ```
3. **驗證要求**：任何 codemod 執行後必跑 `make check-fast` 與受影響套件的 `go test`，確認格式化、型別、`exhaustive` 與既有測試全部綠燈。
