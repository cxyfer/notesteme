# 切片工作規程

> 用途：委派 subagent／child 實作一個切片時的協作附錄。通用專案地圖、驗證指令（`Makefile`）、判斷紅線與 Review Rubric 已統一收斂於根目錄 [`AGENTS.md`](../AGENTS.md)；現況見 [handoff.md](handoff.md)，規格規則見 [specs/README.md](specs/README.md)。

## 1. 協作方式

- 在獨立的 worktree 與 feature branch 完成切片，不直接推送 `master`（除非 owner 明確指示）。
- child 只改自己的 worktree 與分支；**不要 push、不要開 PR、不要碰主 checkout 或其他 worktree**；完成後在分支 commit 並交由主代理驗證整合。
- 需要決策時：採保守預設、記錄在對應規格的「待決問題」並標註「待 owner 追認」，於交付報告明確列出選項與影響。

## 2. 切片執行紀律

- 通用規則（規格優先、步驟詞彙、語言與 commit 格式、不可信輸入、Git 安全）一律遵循 [`AGENTS.md`](../AGENTS.md)。
- **紅燈要紅得正確**：撰寫新 step definition 或 regression test 後先執行一次，確認失敗原因確實是目標行為尚未實作，再動手實作。
- **反退步比對**：修改會影響 BDD 場景的功能前，先以 `go test -v ./features -run TestFeatures -godog.format=junit` 留存基準，確認原本 `passed` 的場景 0 退步；必要時對 `@M3,@M4,@M5` 做相同比對。

## 3. 交付前驗證

以根目錄 `Makefile` 為準，交付前至少執行並貼上結果摘要：

```bash
make check-fast       # gofmt、go vet、golangci-lint、archtest、deadcode、web typecheck/lint/knip
make test-race        # 受影響套件或全套 -race 測試（-p 2）
make test-bdd         # 預設 tag（@M1,@M2）與 @M3,@M4,@M5 場景
make spec-check       # 規格步驟與追溯一致性檢查
make mutate-diff      # 針對本次變更自動跑變異測試（取代過往人工破壞檢查）
```

若動到 SQL、OpenAPI 路由或安全／狀態機核心，另行執行對應目標：
- SQL 變更：`make sqlc-check`
- Huma 路由或 API schema 變更：`make gen-api`（快照與前端 `schema.d.ts` 一併 commit；rebase 衝突時直接重產）
- 狀態機／權限／協議變更：`make test-prop` 與 `make formal`

## 4. 交付報告（精簡）

1. 分支名與 commit 清單（`git log --oneline origin/master..HEAD`）。
2. 驗證結果摘要（`check-fast`、單元／屬性／BDD 場景前後數字、覆蓋率或變異測試結果）。
3. 需要 owner 決策或追認的項目。
4. 新增或調整的規格／ADR／API／migration／設定欄位。
5. 已知限制與後續注意事項。
