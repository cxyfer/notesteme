# AGENTS.md — Notesteme 開發與協作指南

> 本檔嚴守 **Rule Push-Down（規則下推）** 原則：能由型別（Layer 1）、靜態分析與架構測試（Layer 2）、屬性／契約／變異測試（Layer 3）、形式化驗證（Layer 4）或 CI 門檻（Layer 6）強制執行的規則，**一律不重複寫成 prose**；此處只保留地圖索引與工具無法判定的判斷準則。

## 1. 專案地圖（單一真相來源）

- **能力規格與驗收**：`docs/specs/README.md`、`docs/specs/*.md`、`features/*.feature`、`docs/specs/steps.md`
- **非功能需求**：`docs/specs/nfr.md`
- **架構決策（ADR）**：`docs/adr/README.md`
- **專案交接與近期脈絡**：`docs/handoff.md`
- **形式化模型與不變量**：`formal/`
- **UI 設計與頁面規格**：`docs/ui/README.md`、`docs/ui/pages.md`、`docs/ui/design-language.md`
- **切片協作細節**：`docs/slice-protocol.md`

## 2. 標準驗證與產生指令

一律透過根目錄 `Makefile` 執行，不要手工拼湊分散在多個 workflow 的指令：

```bash
make check-fast      # 日常快速回饋：gofmt / vet / golangci-lint / archtest / deadcode / web typecheck+lint+knip
make test-unit       # 受影響套件或核心單元＋屬性測試（低記憶體環境已預設 -p 2）
make test-prop       # Go rapid 與前端 fast-check 屬性／狀態機測試
make test-bdd        # Godog 驗收場景（預設 tag 與 @M3,@M4,@M5）
make spec-check      # 規格步驟與追溯一致性檢查
make gen-api         # 動過 Huma 路由／schema 時重產 OpenAPI 快照與前後端 schema.d.ts（一起 commit）
make mutate-diff     # 對目前變更執行自動化變異測試（gremlins）
make formal          # 執行形式化模型與 Z3 契約檢查
make check           # 交付前完整驗證
```

**本機環境注意**：
- 低記憶體環境請優先測受影響套件；全套 `-race` 以 `-p 2` 執行（`make test-race`）；`govulncheck` 若本機 OOM 交由 CI `lint` job 驗證。
- `internal/toolexec` 的 `TestRunKillsWholeProcessGroupOnCancel` 在部分 WSL 環境可能失敗（CI 綠燈），判斷時留意環境差異。
- `-godog.*` 旗標只能傳給 `./features`（不要寫 `./features/...`）。

## 3. 工具無法代勞的判斷紅線

1. **規格優先，不偷改驗收場景**：程式行為與 `.feature`／規格不一致時，不可為了讓測試通過而私自改動 `.feature`。先確認意圖或記錄至規格的「待決問題」；確定要調整行為時，規格與 `.feature` 必須在同一個 commit 同步修改。
2. **步驟詞彙紀律**：撰寫 Gherkin 場景只用 `docs/specs/steps.md` 既有句型；確需新增句型時須同步登記並說明語意。
3. **重大決策先立 ADR**：破壞性 API 變更、跨模組架構邊界調整或新增持久化／部署依賴前，須先在 `docs/adr/` 記錄決策（若為核准的破壞性 OpenAPI 變更，依 `nfr.md` 同步更新 `.github/oasdiff-err-ignore.txt`）。
4. **不可信輸入威脅邊界**：字幕檔、LLM 輸出、RSS/Atom feed、匯入 bundle、上傳媒體與外部工具（`yt-dlp`/`ffmpeg`）輸出皆視為**不可信輸入**。新增任何不可信輸入解析器時，必須同時補齊單元測試、不變量檢查與 fuzz target；絕不可讓 secret 或憑證流進 log、錯誤訊息或子程序參數。
5. **反膨脹守則**：想在 `AGENTS.md` 新增規則前，先問「這能寫成具名型別、`internal/archtest`、`.golangci.yml`、ESLint 規則或 `rapid` property test 嗎？」能機械化就寫工具，不加 prose。
6. **語言與提交慣例**：
   - 程式碼識別符與 Gherkin 使用英文；程式碼註解與規格說明使用精簡繁體中文；`sqlc` SQL 註解使用英文。
   - Commit 格式：`<emoji> <type>(<scope>): <description>`（`<60` 字元、小寫、祈使語氣、一個 commit 單一 type）。
   - 禁止 `git stash`、`git reset --hard` 與未經授權推送 `master`；`features/passing.txt` 只允許以 `-update-passing` 遞增。

## 4. Code Review Rubric（只審工具抓不到的維度）

提交或審查 PR 時，專注檢核以下 5 項工具無法判定的面向：

1. **規格與意圖對齊**：變更是否完整反映規格與邊界條件，而非只湊合特定測試案例？
2. **深模組與邊界清晰度**：介面是否隱藏複雜度、方向是否符合 `internal/archtest` 層級，沒有把新邏輯硬塞進既有超大檔案或 `internal/pipeline`？
3. **崩潰、重試與付費安全**：中斷（`kill -9`）、租約過期、重跑（`Rerun`）或併發取消時，是否可能造成重複付費、舊任務蓋寫新結果或誤刪 `pinned` 產出？
4. **威脅面與最小權限**：新端點／解析器／檔案路徑／外連是否正確經過 `auth`、`pathguard`、`netguard`、`toolexec` 與三語 `apierr` 目錄？
5. **測試 Oracle 強度**：測試是否真正驗證語意不變量與失敗路徑，而非只驗證 mock 被呼叫或 tautology？
