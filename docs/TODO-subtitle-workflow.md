# 字幕翻譯與校對工作流 — 後續 TODO 清單

本文件記錄「字幕翻譯與校對工作流」第一期實作（Phase 1–4）之外，已納入規劃但延後至後續迭代處理的項目。

## 已完成項目（Phase 1–4 摘要）

- **Phase 1 — LLM 基礎強化**：
  - 雙語詞彙表語法（`Term`、`Source => Target`、`Source => KEEP`、`[lang] Source => Target`）與長詞優先（Longest-Match-First）動態檢核。
  - 上游確定性 `summary` 摘要注入 `<video_metadata>`（嚴守不可信輸入防護與快取一致性）。
  - 輕量 JSON 修復器（去除 `<think>` 標籤、code fence、擷取平衡物件、修尾隨逗號，仍嚴守 schema 驗證）與明確錯誤回灌。
  - `stages.translate.reflect` 單次呼叫反思翻譯模式。
- **Phase 2 — 獨立 `proofread` Stage 與 `VariantProofread`**：
  - 管線新增 `proofread` 步驟（預設 `off`，不破壞既有快取與設定快照）與內建 `proofread-default` 提示詞。
  - 雙語對照輸入（原文＋初譯、絕不傳時間戳）、支援 `reflect` 反思欄位與 Strictly Non-degrading 逐句退回初譯守衛。
  - 下游輸出、筆記、搜尋、Bundle、Hub、OpenAPI 與 Web UI 基礎顯示全鏈路支援。
- **Phase 3 — 獨立 `PlatformSubtitle`（`sub:...`）**：
  - 支援本機路徑、HTTP 上傳、Inbox 監控三入口自動分流純字幕檔（`.srt`／`.vtt`／`.ass`／`.ssa`），免 `ffprobe`／`ffmpeg`。
  - 檔名去語言尾碼、無尾碼時文字語言偵測、結構特徵自動判斷 `manual_captions`、影音步驟自動短路與 `sidecar` 原檔保護。
- **Phase 4 — 影音銜接與 CLI 補強**：
  - 內建 `subtitle` 處理方案（關閉 `sponsorblock`／`chapters`／`frames`／`note`，保留翻譯、潤飾與 `sidecar` 匯出）。
  - CLI `items rerun` 支援省略 `--from` 自動從第一個 `pending` 步驟續跑，並補齊 `--until`、`--profile`、`--chunks`、`--wait`、`--timeout`（保留既有 `items continue` 與 `DIG-R7` 契約）。
  - CLI `export` 補齊 `bilingual-srt` 與 `cues-json` 格式。

---

## 後續 TODO 清單

1. ~~**`proofread` 支援 Batch API**~~（已完成）
   - [x] 讓 `stages.proofread` 納入 `batchStages`，支援 `batch: auto` 非同步批次送出、逾時降級與費用估算。
2. ~~**`proofread`（及 `translate`）支援 MCP Agent 模式**~~（已完成）
   - [x] 開放 `executor: agent` 認領與回交 `translate`／`proofread` 任務，並統一雙語校對與句群切分輸入／輸出契約與驗證守衛。
3. ~~**Web UI「初譯 vs 校對」Diff 檢視與 `reflection` 面板**~~（已完成）
   - 在影音詳情頁的字幕檢視區新增 `translated` 與 `proofread` 的逐句 Diff 模式（`proofread-diff`），並保留／呈現每句反思摘要（`reflection`）供人工審校；同步補齊處理方案 `translate.reflect`／`proofread` 設定與上傳 `.srt`/`.vtt`/`.ass`/`.ssa` 控制項。
4. **本機 ASR 執行器接線（`config/asr.go` 的 `command` / `openai-compatible`）**（已完成）
   - 已實作 `internal/source/cmdasr`（支援 `whisperx-json`、`srt`、`vtt`、`notesteme-cues+json`，嚴格環境隔離與 `os.OpenRoot` 沙盒讀檔），並將 `command` 與 `openai-compatible` 接上 `app`、`providers`（含 `Testable: true`）、`secrets`（`/api/settings/services`）與 `pipeline`（`ResourceASR`、`asr_providers` 快取命名空間、`Estimate`/`EstimateRerun`）。
5. ~~**先純字幕、後補掛影音（Attach & Re-time）**~~（已完成）
   - 已支援在不改動 `sub:...` 外部 ID 的前提下，透過 `POST /api/items/{id}/media`（本機路徑／multipart 上傳／YouTube・Bilibili 網址）、`POST /api/items/{id}/subtitles/retime`、CLI `notesteme items attach-media` 與前端「關聯媒體／對齊時間軸…」對話框補掛影音、以單一原子交易同步平移或對齊全部現行字幕版本，並解鎖 HTML5／IFrame 播放器、Range 串流、靜音檢測與畫面擷取。
