# Notesteme UI 規格總覽

> 狀態：草案 v0.1（2026-11-11）

| 文件 | 內容 |
|---|---|
| [design-language.md](design-language.md) | 設計概念、色彩、字體、版面、核心元件（時間帶、字幕句列表、印樣）、動態 |
| [pages.md](pages.md) | 各頁面的目的、版面、元件、互動、狀態與 API |
| 本文件 | 頁面清單、共用互動模式、文案原則、用語表、無障礙、多語系、響應式 |

技術架構見 [ADR-0008](../adr/0008-web-ui-architecture.md)。

## 1. 原則

1. **所有功能都能從 UI 操作。** UI、CLI、MCP 都呼叫同一套 API，不會有只能從 CLI 執行的功能。
2. **時間是主要的組織方式。** 進度、錯誤、畫面、字幕都畫在影音自己的時間軸上（時間帶）。
3. **出錯時告訴使用者怎麼修。** 每個錯誤都附上原因，以及一個可以直接處理的按鈕。
4. **校對只靠 LLM。** 字幕與筆記在 UI 中是唯讀的對照檢視，改善結果的方式是調整 prompt 和處理方案。

## 2. 頁面清單與里程碑

| 頁面 | 路由 | 里程碑 |
|---|---|---|
| [總覽](pages.md#1-總覽) | `/` | M4（M1–M3 先導到媒體庫） |
| [新增](pages.md#2-新增) | 抽屜，可從任何頁面開啟 | M1 |
| [媒體庫](pages.md#3-媒體庫) | `/library` | M1 基本版，M4 完整版 |
| [影音詳情](pages.md#4-影音詳情) | `/items/:id` | M1 字幕；M2 對照與重新處理；M3 畫面與筆記 |
| [訂閱](pages.md#5-訂閱) | `/subscriptions`、`/subscriptions/:id` | M4 |
| [佇列](pages.md#6-佇列) | `/queue` | M1 |
| [Prompt 庫](pages.md#7-prompt-庫) | `/prompts`、`/prompts/:id` | M2 |
| [處理方案](pages.md#8-處理方案) | `/profiles`、`/profiles/:id` | M2 |
| [字幕樣式](pages.md#9-字幕樣式) | `/styles`、`/styles/:id` | M2 |
| [筆記模板](pages.md#10-筆記模板) | `/note-templates`、`/note-templates/:id` | M3 |
| [成本](pages.md#11-成本) | `/costs` | M4 |
| [設定](pages.md#12-設定) | `/settings/:section` | M1 起逐步補齊 |
| [登入](pages.md#13-登入) | `/login` | M1 |

## 3. 共用互動模式

### 3.1 指令面板

- `Ctrl K`（macOS 為 `⌘ K`）開啟。
- 可以做三類事：
  - 搜尋影音標題和字幕內容。
  - 跳到任何頁面。
  - 直接執行動作，例如「新增」「暫停佇列」「更新 yt-dlp」。

### 3.2 在任何地方貼上網址

焦點不在輸入框時，貼上 YouTube、Bilibili 或 Podcast 網址，會直接打開「新增」抽屜，並帶入貼上的網址。

### 3.3 篩選條件存在網址裡

- 媒體庫、佇列、成本頁的篩選條件都存在 URL 參數中，可以加書籤或分享。
- 媒體庫可以把常用的篩選條件存成「檢視」，例如「码农高天，校正未完成」。

### 3.4 即時更新

- 用 SSE 接收事件，更新時間帶、佇列和需要你處理的數量。
- 不會因為即時更新而打亂使用者正在看的列表。新項目只會在列表頂部顯示「有 3 個新項目」，點擊後才插入。

### 3.5 確認與復原

- 可以復原的操作（例如從列表移除）不跳確認框，改用 toast 提供「復原」。
- 無法復原的操作（例如刪除媒體檔或產出）先跳確認框，並說明會失去什麼、會保留什麼。

### 3.6 鍵盤快捷鍵

| 按鍵 | 動作 |
|---|---|
| `Ctrl K` | 指令面板 |
| `N` | 新增 |
| `/` | 聚焦到目前頁面的搜尋框 |
| `G` 然後 `L`／`Q`／`S` | 前往媒體庫、佇列、訂閱 |
| `Space` | 影音詳情頁：播放或暫停 |
| `←`／`→` | 影音詳情頁：前後移動 5 秒 |
| `[`／`]` | 影音詳情頁：上一個或下一個章節 |
| `Shift + ←／→` | 影音詳情頁的時間帶有焦點時：上一個或下一個章節（10.26 第 3 點） |
| `1`–`4` | 影音詳情頁：切換分頁（字幕、畫面、筆記、紀錄） |
| `?` | 顯示所有快捷鍵 |

## 4. 文案原則

- **從使用者的角度命名。** 例如寫「通知」，不寫「webhook 設定」；寫「由 Claude Code 處理中」，不寫「leased」。
- **按鈕直接說出會發生什麼。** 例如寫「開始處理」，不寫「送出」。同一個動作在整個流程中用同一個名稱。
- **錯誤說清楚發生了什麼、怎麼修。** 不道歉，也不含糊。
- **空狀態是邀請使用者行動的時機。** 說明可以做什麼，並附上按鈕。
- 用 sentence case、簡單的動詞，不加填充字。

### 4.1 動作與回饋

| 按鈕 | 完成後的提示 |
|---|---|
| 開始處理 | 已開始處理 2 部 |
| 重新處理 | 已排入重新處理，從校正開始 |
| 匯出 | 已匯出 SRT |
| 儲存變更 | 已儲存 |
| 另存新版本 | 已存為 v4 |
| 設為預設 | 已設為預設 |
| 暫停佇列／繼續處理 | 已暫停佇列／已繼續處理 |
| 刪除媒體檔 | 已刪除媒體檔，字幕與筆記都保留 |
| 更新 yt-dlp | 已更新到 2026.11.08 |
| 改用 API 處理 | 已改用 API 處理，原本的 Agent 任務已取消 |

### 4.2 錯誤範例

| 情境 | 訊息 | 動作按鈕 |
|---|---|---|
| YouTube 403 | YouTube 拒絕了下載請求（403）。先更新 yt-dlp 再重試；如果仍然失敗，上傳 YouTube cookie。 | 更新 yt-dlp、上傳 cookie |
| Bilibili AI 字幕需要登入 | 這部影片的 AI 字幕需要登入 Bilibili 才能取得。上傳 Bilibili cookie，或改用語音轉錄。 | 上傳 cookie、改用語音轉錄 |
| Cookie 過期 | YouTube cookie 已失效，3 部影片無法下載。 | 上傳新的 cookie |
| 超出預算 | 本月預算 $20 已用完，4 個任務暫停中。提高預算，或等到 12 月 1 日自動恢復。 | 調整預算 |
| LLM 驗證失敗 | 第 10 段的校正結果和原文差異過大（相似度 0.42），已退回原文。可以換一個 prompt 或模型後重新校正。 | 重新校正這段、開啟 Prompt |
| 自動字幕還沒生成 | YouTube 還沒產生自動字幕，預計 2 小時後再檢查。 | 現在改用語音轉錄（`POST /api/items/:id/use-asr-now`，SRC-R6：略過等待、立刻改用下一個來源；transcript 不是 `waiting` 或任務正在執行時回 409 `not_waiting`） |
| git push 被拒 | Vault 的遠端有新的 commit，push 被拒。在本機 pull 之後，再按「重新寫入」。 | 重新寫入 |

### 4.3 空狀態範例

| 頁面 | 訊息 | 動作按鈕 |
|---|---|---|
| 媒體庫 | 還沒有任何影音。貼上 YouTube、Bilibili 或 Podcast 網址，或把影片檔拖進來。 | 新增 |
| 佇列 | 佇列是空的。新增影音，或等訂閱的頻道有新內容。 | 新增 |
| 訂閱 | 還沒有訂閱。訂閱頻道後，新內容會自動處理。 | 新增訂閱 |
| 篩選結果為空 | 沒有符合條件的影音。 | 清除篩選條件 |
| 垃圾桶 | 垃圾桶是空的。刪除的影音會在這裡保留 30 天。 | — |

## 5. 用語表

| 系統概念 | 繁中 | 简中 | English |
|---|---|---|---|
| item | 影音 | 音视频 | Media |
| library | 媒體庫 | 媒体库 | Library |
| stage | 步驟 | 步骤 | Step |
| artifact | 產出 | 产出 | Output |
| provenance | 來源紀錄 | 来源记录 | Source record |
| profile | 處理方案 | 处理方案 | Preset |
| task | 任務 | 任务 | Task |
| queue | 佇列 | 队列 | Queue |
| leased（Agent） | 由 Agent 處理中 | 由 Agent 处理中 | Being handled by agent |
| awaiting_agent | 等待 Agent | 等待 Agent | Waiting for agent |
| needs_action | 需要你處理 | 需要你处理 | Needs you |
| budget_blocked | 超出預算 | 超出预算 | Over budget |
| waiting | 稍後檢查 | 稍后检查 | Checking later |
| awaiting_user | 等你決定 | 等你决定 | Awaiting your decision |
| output target | 輸出目標 | 输出目标 | Output target |
| trash | 垃圾桶 | 回收站 | Trash |
| purge | 永久刪除 | 永久删除 | Delete forever |
| subscription | 訂閱 | 订阅 | Subscription |
| channel | 頻道 | 频道 | Channel |
| cue | 字幕句 | 字幕句 | Line |
| transcript（source） | 原始字幕 | 原始字幕 | Original transcript |
| corrected | 校正字幕 | 校正字幕 | Corrected |
| translated | 譯文 | 译文 | Translation |
| keyframe | 關鍵畫面 | 关键画面 | Keyframe |
| contact sheet | 印樣 | 印样 | Contact sheet |
| note | 筆記 | 笔记 | Note |
| time ribbon | 時間帶 | 时间带 | Time ribbon |
| executor: api／agent／off | API 處理／交給 Agent／不執行 | API 处理／交给 Agent／不执行 | Use API／Hand to agent／Skip |

## 6. 無障礙

- 符合 WCAG 2.2 AA。對比數值見 [design-language.md §3.3](design-language.md#33-對比wcag-22-aa)。
- 焦點框：
  - 淺色主題：2px Ink 外框，間隔 2px。Cue 在淺色底上對比不足，所以不用。
  - 深色主題：2px Cue。
- 可點擊目標至少 24×24px。
- 狀態不能只靠顏色區分，一律加上形狀、紋理和文字。
- 時間帶的資訊都有對應的文字版本（`aria-label`，或列表中的狀態欄）。
- 即時更新：只有「完成」「失敗」「需要你處理」會透過 `aria-live="polite"` 宣告，進度百分比不宣告。
- 支援 `prefers-reduced-motion` 和 `prefers-color-scheme`。

## 7. 多語系

- UI 語言有繁中、简中、English，和字幕目標語言分開設定。
- `<html lang>` 跟隨 UI 語言，字型堆疊依語言切換（見 [design-language.md §4.2](design-language.md#42-依語言的字型堆疊)）。
- 顯示字幕內容的元素要設定字幕自己的 `lang`。
- 日期、數字、金額用 `Intl` 格式化。時間碼一律是 `MM:SS` 或 `H:MM:SS`，不隨語言改變。
- 英文字串大約比中文寬 30%，版面要用彈性寬度，不能固定寬度。

## 8. 響應式

| 寬度 | 版面 |
|---|---|
| 1280px 以上 | 左側導覽展開，影音詳情頁的播放器與字幕左右並排 |
| 768–1279px | 左側導覽收合成圖示；影音詳情頁的播放器在上、字幕在下 |
| 767px 以下 | 導覽改成底部分頁列（總覽、媒體庫、新增、佇列、更多）；媒體庫的時間帶移到標題下方；播放器固定在頂部 |

手機上的主要用途是查看進度、處理「需要你處理」的項目、貼網址新增，所以這三件事在手機上都要順手。

## 9. Hub UI（M5）

Hub 是公開的資源站，會另外設計一套風格，以和 Client 區隔。兩者共用時間帶與字幕句列表元件，但 Hub 的重點是瀏覽、比較版本與下載。規格在 M5 前補上。

- **修訂（2026-11-24，M5-S9／UI-6，依 /goal 採 advisor 建議，待 owner 追認）**：Hub UI 的頁面清單與路由見 [pages.md §14](pages.md#14-hub-uim5)，實作與決定見 10.16、10.17。配色是淺色「文庫」（米白紙底、深綠墨色、黃銅色記號）與深色「閱覽室」，token 名稱與 Client 相同（`web/hub/src/styles/tokens.css`）；版面是頂端列，不是 Client 的左側導覽。

## 10. 實作現況

### 10.1 UI-0：骨架（2026-11-23）

UI-1～UI-3 疊在這個骨架上。開發方式與專案慣例（目錄、路由、API 呼叫、i18n、元件、測試、CSP 限制、bundle 預算）見 [web/client/README.md](../../web/client/README.md)。

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 靜態檔案服務、SPA fallback、快取、安全標頭（NFR-SEC-1） | 完成 | `internal/webui`、`internal/api/ui.go` |
| `go:embed`；沒有 Node 也能建置（placeholder） | 完成 | `web/client/embed.go`、`web/client/dist/.gitkeep` |
| Docker 多階段建置、goreleaser 先建前端、release-check 檢查內嵌產物 | 完成 | `deploy/docker/Dockerfile`、`.goreleaser.yaml`、`.github/workflows/ci.yml` |
| OpenAPI 快照與 TypeScript 型別 | 完成 | `internal/api/openapi.json`、`internal/api/cmd/openapi`、`web/client/src/api/schema.d.ts` |
| 路由、API client、401 → 登入、登入頁、登出 | 完成 | `web/client/src/router.tsx`、`src/api`、`src/pages/LoginPage.tsx` |
| App shell：導覽（M1：媒體庫、佇列、設定）、skip link、主題、介面語言 | 完成 | `web/client/src/shell` |
| SSE：快取失效表、重連、頁面隱藏時斷線 | 完成 | `web/client/src/events` |
| i18n 三語與字典檢查 | 完成 | `web/client/src/i18n`、`scripts/check-i18n.mjs` |
| 設計 token 與元件：Button、TextField、Dialog／Drawer、Toast、Spinner、StatusBadge、ErrorCallout | 完成 | `web/client/src/styles`、`src/components` |
| 頁面：`/library`、`/queue`、`/items/:id`、`/settings/:section` | `/library`（UI-1）、`/items/:id` 與 `/queue`（UI-2）完成；設定仍是空頁 | `web/client/src/pages` |
| CI：tsc、eslint、prettier、vitest（axe、對比、i18n）、build、bundle 預算、OpenAPI drift、npm audit | 完成 | `.github/workflows/web.yml` |
| 新增抽屜、媒體庫（M1 基本版）、精簡版時間帶、`N`／`/` 快捷鍵、貼上網址 | 完成（UI-1，見 10.4） | `web/client/src/add`、`src/pages/library`、`web/shared` |
| 書籤小工具分區、`/add` 落地頁、登入的 `next`、PWA（manifest 引用、service worker 註冊、icon） | 完成（M4 ENTRY，見 ENTRY 規格待決問題 E7、E9、E11） | `web/client/src/add/{entry.ts,AddEntryPage.tsx}`、`src/pages/settings/BookmarkletSection.tsx`、`public/icons`；manifest 與 `sw.js` 由 `internal/entry` 提供 |
| 指令面板（`Ctrl K`） | 未做 | 之後的切片 |
| `G` 開頭的快捷鍵、`?` 快捷鍵說明、影音詳情的 `1`–`4` | 完成（UI-7，見 10.18） | `src/shell/{AppShell,ShortcutsDialog}.tsx`、`src/pages/item/ItemPage.tsx` |
| Prompt 庫、處理方案、字幕樣式 | 完成（UI-3a，見 10.8） | `web/client/src/pages/{prompts,profiles,styles}` |
| 設定各分區、詞彙表與術語候選、設定匯出與匯入 | 完成（UI-3b，見 10.10；後端沒有的部分見 10.10 的「未做」） | `web/client/src/pages/settings` |
| 影音詳情、佇列 | 完成（UI-2，見 10.6） | `web/client/src/pages/item`、`src/pages/queue` |
| 登入頁背景的時間帶（§13） | 完成（2026-11-25，見 10.28）；2026-12-01 換成 Liquid Glass 與 Client／Hub 共用的 `LoginBackdrop`（固定示意資料、`aria-hidden`、lazy 載入，見 10.35） | `src/pages/LoginPage.tsx`、`web/shared/src/{LoginBackdrop.tsx,login-glass.css}` |
| 768–1279px 的收合導覽（只剩圖示） | 完成（2026-11-25，Phosphor Icons 一併引入，見 10.31） | `src/shell/{AppShell.tsx,media.ts,navIcons.ts}`、`src/styles/base.css` |
| 訂閱、成本、筆記模板、設定的通知與預算、影音詳情的畫面與筆記 | 完成（UI-4，見 10.12） | `src/pages/{subscriptions,costs,noteTemplates}`、`src/pages/settings`、`src/pages/item/NotePanels.tsx` |
| 字幕全文搜尋、術語審核、bundle 匯出與匯入、系統告警與備份、摘要與彙整、更好的字幕來源 | 完成（UI-5，見 10.14） | `src/pages/search`、`src/pages/settings`、`src/pages/item`、`src/pages/library` |
| 總覽、批次操作、垃圾桶 | 完成（UI-7，見 10.18） | `src/pages/{overview,trash}`、`src/pages/library` |
| Hub UI（`web/hub`）、Client 的「分享到 Hub」與設定「Hub」分區 | 完成（UI-6／M5-S9，見 10.16） | `web/hub`、`internal/hub/ui.go`、`web/client/src/pages/hub` |

### 10.2 UI-0 的決定

以下細節 ADR-0008 沒有規定，依 /goal 採 advisor 建議（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）：

1. **工具鏈**：npm（`package-lock.json` commit、CI 用 `npm ci`）；Node 24.12.0（`.nvmrc`、`engines`、Dockerfile、CI 一致）；套件版本寫死，挑發佈至少 2 週的版本。TypeScript 用 5.9（typescript-eslint 與 openapi-typescript 還不支援 7.x）；i18next 26／react-i18next 17（27／18 是 2026-11-07 才發佈的新 major）；jsdom 29（30 以上要求 Node 24.15）。
2. **測試**：vitest + Testing Library + axe-core（直接用 axe-core，不用已停止維護的 vitest-axe）；不引入 Playwright。jsdom 無法檢查對比，改成從 `tokens.css` 計算 §3.3 的對比表。（2026-11-25 補上：真實瀏覽器的檢查改用 Playwright，放在 `web/client/e2e/`，由 browser.yml 在每晚與 push 到 master 時執行，不在 PR 的必過檢查裡；vitest 與 jsdom 的測試不變。見 10.32。）
3. **路由**：TanStack Router 的程式碼式路由，集中在 `src/router.tsx`。
4. **session 判斷**：後端沒有「目前 session」的路由，不新增；以 CSRF cookie（非 HttpOnly）當作「可能已登入」的提示，任何 401 `unauthorized` 再導到登入頁。
5. **主題防閃爍**：CSP 不允許 inline script，改用 `light-dark()` 與 `color-scheme`：JS 載入前跟隨系統；手動選擇與系統不同時可能短暫閃一下。
6. **主題與介面語言的切換**暫時放在導覽底部；UI-3 的「外觀」「語言」分區完成後再決定是否移過去。
7. **OpenAPI 取得方式**：`internal/api.OpenAPISpec()` 只註冊路由、不需要資料庫；快照 commit 在 `internal/api/openapi.json`，Go 測試檢查它與路由一致（go job 不需要 Node），web.yml 檢查由它產生的型別已 commit。
8. **非後端路徑的分派**：在 api 層 authn 之前包一層，`/api`、`/mcp`、`/healthz`、`/readyz` 照舊進入 mux；不在 mux 上註冊 `/` catch-all（會改變 405 與未知 `/api/*` 的語意）。UI 只掛在 TCP listener，不掛在 CLI 用的本機 socket。
9. **字型**：Barlow 與 Barlow Semi Condensed 用 Fontsource 的 latin 子集自架（400／500／600 與 Semi Condensed 600）；閱讀區的 Source Serif 4 等到 UI-2 需要時再加。（2026-11-25 補上：Source Serif 4 與 Noto Serif TC／SC 已自架，只留 woff2，Barlow 的 woff 備援也一併拿掉，見 10.31。）
10. **錯誤類別**：`ErrorCallout` 的類別先依狀態碼推測（網路錯誤與 5xx 是「暫時無法完成」，其餘是「需要你處理」），頁面可以覆寫；後端的 `Error` 還沒有類別欄位（`internal/api/errors.go` 的 TODO）。

### 10.3 待決問題

- **CSP 的 `style-src 'unsafe-inline'`**（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）：NFR-SEC-1 只限制 `script-src`。React 的 `style` 屬性走 CSSOM，不受 CSP 限制；但 Radix Dialog 的捲動鎖定（react-remove-scroll）會插入 `<style>` 元素，`style-src 'self'` 會擋掉它。預設允許 `'unsafe-inline'`（只限 style）；風險是 CSS injection（例如用屬性選擇器外洩資料），前提是先有 HTML injection，而 NFR-SEC-2 已禁止原始 HTML。替代方案：用 nonce（需要伺服器端渲染 `index.html`）或換掉會插入 `<style>` 的套件。
- **縮圖與嵌入的網域**（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）：`img-src` 開放 `https://*.ytimg.com`、`https://*.hdslb.com`；`frame-src` 開放 `https://www.youtube.com`、`https://www.youtube-nocookie.com`、`https://player.bilibili.com`。如果之後改成由後端代理縮圖，就可以從 `img-src` 移除。UI-3a 另外加了 `blob:`（字幕樣式預覽的 PNG，見 10.7 第 1 點）。
- **`X-Frame-Options: DENY`、`Permissions-Policy`、`Cross-Origin-Opener-Policy: same-origin`** 是 NFR-SEC-1 以外另外加的標頭（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）。

### 10.4 UI-1：媒體庫與「新增」抽屜（2026-11-23）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 媒體庫列表：縮圖、標題、平台、頻道、發布日、長度、精簡版時間帶、狀態欄、需要處理的列附錯誤說明與動作 | 完成 | `src/pages/LibraryPage.tsx`、`src/pages/library/LibraryRow.tsx` |
| 篩選條件存在 URL：平台、頻道、各步驟的狀態、錯誤類別、原文語言、發布日、長度、時間來源、標題搜尋；已套用條件可個別移除或全部清除 | 完成 | `src/pages/library/filters.ts`、`FilterBar.tsx` |
| keyset cursor 無限捲動、總數、虛擬化（10,000 列只渲染可視範圍） | 完成 | `src/components/VirtualList.tsx`、`LoadMore.tsx` |
| 即時更新：「有 N 個新項目」、步驟狀態只更新那一列、重新連上的提示、aria-live 宣告 | 完成 | `LibraryPage.tsx`、`src/events` |
| 空狀態與篩選結果為空（§4.3） | 完成 | `src/components/EmptyState.tsx` |
| 「新增」抽屜：貼上網址辨識預覽（影片、播放清單、頻道、Podcast 各集、Bilibili 分P）、本機檔案上傳、處理方案、依 `code` 的錯誤與修正動作、toast | 完成 | `src/add` |
| 導覽的「新增」按鈕、`N`、焦點不在輸入框時貼上網址 | 完成 | `src/shell/AppShell.tsx`、`keyboard.ts` |
| 時間帶（精簡版）放進 `web/shared` | 完成 | `web/shared/src/StatusBand.tsx`、[web/shared/README](../../web/shared/README.md) |
| 依頻道／發布日／狀態分組、「格」檢視、儲存檢視 | 分組完成（收尾 D1，見 10.22）；「格」檢視完成（UI-8）；儲存檢視完成（2026-11-25，見 10.29） | `src/pages/library/SavedViews.tsx` |
| 批次操作、垃圾桶檢視 | 完成（UI-7，見 10.18） | `src/pages/library/BulkBar.tsx`、`src/pages/trash` |
| 預估花費（`POST /api/estimate`） | 完成（10.24 第 3 點） | `src/add/AddDrawer.tsx` |
| 「調整這次的設定」 | 完成（10.27） | `src/add/RunOverrides.tsx` |
| 一次貼上多個網址 | 完成（10.27） | `src/add/MultiAdd.tsx` |
| 把檔案拖進視窗 | 完成（10.27） | `src/add/AddContext.tsx` |

### 10.5 UI-1 的決定

（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）

1. **不改後端**。列表 API 沒有步驟狀態、頻道名稱、縮圖網址，UI 用現有 API 組合：每一列另外讀 `GET /api/items/{id}`（只有渲染出來的列，虛擬列表大約 20 列）；頻道顯示 ID（收尾 D1 起列表有 `channel_name`，10.27 第 2 點改成顯示頻道名稱）；縮圖只有 YouTube（由影片 ID 推得 `i.ytimg.com`），其他平台用占位。代價是捲動時的 N+1 請求（本機 SQLite，可接受）。之後在 `GET /api/items` 加 `stages` 摘要、頻道名稱與縮圖網址時，列元件改用列表的資料即可。
2. **即時更新不重抓列表**：UI-0 的失效表中 `stage.status` 與重新連上會讓 `items.lists` 失效，重抓時新項目會插到頂端（違反 §3.4、LIB-R9）。改成只讓 detail 失效；重新連上時顯示「列表可能不是最新的」由使用者重新載入。刪除與還原仍讓列表失效（通常是使用者自己的操作）。
3. ~~**預設不分組**（LIB-R4 的「預設依頻道分組」沒做）：列表依建立時間的 keyset cursor 分頁，前端分組會讓同一個頻道散在不同頁；而且 API 沒有頻道名稱。等 API 有 `group_by`（LIB 規格待決問題已記錄）再做。~~ 收尾 D1 已做：API 加了 `group_by` 與頻道名稱，媒體庫預設依頻道分組（見 10.22）。
4. **篩選的 URL 參數**與 API 同名，除了發布日存 `YYYY-MM-DD`（當地時區的整天）、長度存分鐘（`dur_min`／`dur_max`）。頻道沒有列表 API，改成文字輸入，並可以點列上的頻道「只看這個頻道」。
5. **步驟狀態的對應**：`blocked` 依 `block_reason` 對應到需要你處理／超出預算／等你決定，認不得的當成需要你處理。狀態欄顯示最需要注意的步驟（失敗 > 停住 > 等待 Agent > 處理中 > 稍後檢查，否則是最後完成的步驟）。失敗的列提供「從該步驟重新處理」（`POST /api/items/{id}/rerun`），停住（非預算）的列提供「開啟帳號與 Cookie 設定」。步驟的 `message` 是後端的繁中文字，原樣顯示（沒有 code 可以查字典）。
6. **抽屜的範圍**：一次一個網址或一個檔案（上傳 API 一次只收一個檔案；10.27 第 8 點改成網址一行一個）；播放清單整份新增（API 沒有範圍參數，見 LIB／ING 待決問題）；Bilibili 沒有指定分P 時可以選「全部」或輸入編號（resolve 不回分P 數，不為了列出分P 呼叫會跑 yt-dlp 的 estimate）；頻道只提示訂閱（M4）。預估花費與單次覆寫留給之後的切片。（10.24 已補預估花費與頻道的「建立訂閱」；單次覆寫在 10.27 第 7 點補上。）
7. **新增相依**：`@tanstack/react-virtual` 3.14.26（2026-11-03 發佈；3.14.27／28 是 11-22 才發佈）。初始 JS 由約 137KB 增加到約 174KB（gzip），沒有另外做 lazy route。
8. **`web/shared` 的接線**：沿用 brief 把 StatusBand 放進 `web/shared`（web/shared/README 原本寫「穩定後再搬」）；`react` 由 `web/client` 解析，lint、prettier、tsc 都涵蓋它，Dockerfile 一併複製。
9. **測試替身**：不引入 MSW，用自寫的 `src/test/mockApi.ts`；vitest 的 `testTimeout` 提高到 15 秒（多個 child 同時跑時，整頁的互動測試在 5 秒內跑不完）。
### 10.6 UI-2：影音詳情與佇列（2026-11-23）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 詳情的標題列（標題帶原文 `lang`、頻道、平台連結、發布日、長度、原文語言、處理方案、字幕來源）與主要動作（重新處理、下載 SRT、停止處理、移到垃圾桶） | 完成 | `src/pages/item/ItemPage.tsx` |
| 完整版時間帶：72px 底軌、刻度、6px 步驟帶與逐列文字標籤、播放頭、處理範圍；`role="slider"`，←／→ 5 秒、PageUp／PageDown 30 秒、Home／End、點擊跳播、hover 顯示時間與字幕句 | 完成 | `web/shared/src/StatusBand.tsx`（`variant="full"`） |
| 播放器：YouTube 嵌入（postMessage，無回應時改成更新 `start` 重新載入）、Bilibili 嵌入（`t` 參數重新載入＋「在 Bilibili 開啟這個時間」）、本機 `<video>`／Podcast `<audio>` 指向 `/media` | 完成 | `src/pages/item/Player.tsx` |
| 字幕句列表：虛擬化、點時間碼跳播、目前句高亮（色條＋`aria-current`）、播放時跟隨與「回到目前位置」、搜尋、時間來源標示、純文字與字幕自己的 `lang` | 完成 | `src/pages/item/CueList.tsx` |
| 顯示模式：原始、正規化、校正、差異（逐字）、譯文、對照、已編輯；切換時捲回同一個時間；模式存在 URL | 完成 | `CueList.tsx`、`diff.ts`、`cues.ts`、`search.ts` |
| 步驟：狀態、執行方式、provider／model／prompt 摘要、時間、嘗試次數；failed／blocked／有訊息的 skipped 顯示錯誤類別＋訊息＋動作 | 完成 | `src/pages/item/StagePanel.tsx`、`actions.ts` |
| 紀錄分頁（`GET /runs`：狀態、時間、耗時、設定快照） | 完成 | `RunsPanel.tsx` |
| 重新處理對話框：起始與結束步驟、處理方案、單次覆寫（provider、model、prompt 與版本）、只重跑指定 chunk、422／409 顯示 | 完成 | `RerunDialog.tsx` |
| 改用 API 處理（`switch-executor`）、上傳 cookie、更新 yt-dlp、停止處理（`cancel`） | 完成 | `ItemPage.tsx`、`SmallDialogs.tsx` |
| 刪除：`deletion-preview` 的產出數、空間、花費；「同時刪除未修改過的輸出檔」與改過的檔案；回到媒體庫的 toast「復原」 | 完成 | `DeleteDialog.tsx` |
| 輸出：下載（SRT、VTT、ASS、雙語 SRT、純文字）、寫出的檔案、匯入修正過的字幕（422 指出第幾句或檔案第幾行） | 完成 | `OutputsPanel.tsx` |
| SSE：`stage.status` 讓 detail、runs 失效；產生字幕的步驟 `done` 才讓字幕失效、`publish` `done` 才讓輸出失效；頁面層級 aria-live | 完成 | `src/events/invalidation.ts` |
| 佇列：各資源類別的通道（分段量條：段數＝上限、實心＝使用中，超過 8 段改為連續比例條，見 10.33）、上限 +／−、整個佇列與各類別的暫停／繼續、暫停橫幅、任務列表（虛擬化、篩選在 URL）、「需要你處理」依步驟計數、影音層級的停止處理 | 完成 | `src/pages/queue` |
| 時間帶的章節線與 hover 的章節名稱、播放器下的章節清單、`Shift + ←／→`、拖曳選取範圍後「複製這段字幕」 | 完成（見 10.26） | `src/pages/item/{Chapters.tsx,ItemPage.tsx}`、`web/shared/src/StatusBand.tsx` |
| 說話密度、畫面刻度 | 完成（見 10.30） | `src/pages/item/density.tsx`、`web/shared/src/StatusBand.tsx` |
| 拖曳選取後「重新校正這段」、步驟帶的 chunk 進度 | 完成（見 10.30；後端加 `GET /api/items/{id}/chunks`，LIB-R29） | `src/pages/item/chunks.ts`、`internal/api/chunks.go` |
| 佇列的單一任務重試／取消、「失敗與停住」清單與「全部重試」 | 完成（收尾 D1，見 10.22） | `src/pages/queue/FailedTasks.tsx`、`QueuePage.tsx` |
| 佇列的 Agent 任務（由哪個 Agent 處理、租約剩餘時間的倒數、改用 API 處理） | 完成（見 10.23） | `src/pages/queue/QueuePage.tsx` |
| 佇列的優先順序 | 未做 | API 缺口（10.7 第 8 點） |
| 匯出選單的 ASS 樣式選擇 | 完成（見 10.26） | `OutputsPanel.tsx` |
| 匯出選單的 Markdown 筆記、bundle | 完成（UI-4 的筆記分頁「下載 Markdown」、UI-5 的動作列「匯出 bundle」） | `NotePanels.tsx`、`ItemPage.tsx` |
| 兩個版本之間的比較（紀錄分頁） | 完成（見 10.26） | `src/pages/item/Versions.tsx` |

### 10.7 UI-2 的決定

（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）

1. **不改後端**。全部用既有 API 組合；沒有新增路由、欄位，OpenAPI 與 `schema.d.ts` 沒有變動。
2. **路由參數可能是代號**（`/items/yt:…`）：detail 讀到之後，字幕、紀錄、輸出、媒體、重新處理等呼叫與 query key 一律用 `detail.id`，SSE 的失效表才對得上；用代號進來時頁面另外讓路由參數的 detail 失效。
3. **字幕的快取不放在 `items.detail` 底下**（`items.cues(id, {variant, lang})`）：每個 `stage.status` 都讓 detail 失效，上千句的字幕不能跟著重抓。只在 transcript、normalize、segment、correct、translate `done` 時失效；重新讀取期間保留舊資料（`keepPreviousData`），列表不卸載，捲動位置不變。
4. **差異的比較方式**：校正後（`corrected`）對「校正前實際存在的最近變體」（segmented → normalized → source）。兩邊依**時間重疊**分組（校正可能合併或拆句），每組以 code point 做 LCS 逐字比對（不切開 surrogate pair）；超過 400 萬格時退化成整段刪除＋新增。刪除用 `<del>`（刪除線）、新增用 `<ins>`（底線），另有 visually-hidden 的「刪除：」「新增：」文字。沒有校正結果的段落顯示原文並標「尚未校正」。**自寫元件，不用 CodeMirror merge view**：字幕是逐句的短文字，自寫的 diff 約 2KB；整個詳情頁是 lazy route（gzip 13.8KB），初始 JS 188.5KB（UI-1 是 174.2KB，增加的是佇列頁與共用的 query key／VirtualList）。
5. **模式依步驟狀態決定**（預設模式在第一次決定後固定，SSE 改變步驟狀態不會換掉正在看的模式；「校正」在 corrected 還不存在時顯示校正前的句子並標「尚未校正」；差異模式在校正完成後，沒有對應的句子代表 LLM 刪掉了整句，整段顯示成刪除；分組要求重疊超過 0.1 秒或句子長度的一半，相鄰句子重疊幾毫秒不會串成一組）：transcript `done` 才有「原始」、normalize `done` 才有「正規化」、correct 已開始（不含 skipped）才有「校正」「差異」、translate `done` 才有「譯文」「對照」、有 `edited` 字幕才有「已編輯」。預設是校正（只在校正完成時）> 正規化 > 原始。譯文的語言用最近一次執行的設定快照 `language.targets`，多個時可以選。沒有 `convert`／`localize` 的區分（pages.md §4 的「只差字形」規則）：API 沒有提供，譯文與對照只在 translate 完成時出現。
6. **YouTube 播放器不載入 IFrame API 的 script**：CSP 的 `script-src` 只有 `'self'`，不放寬。用嵌入網址的 `enablejsapi=1&origin=…` 加 postMessage（送 `listening`，收 `infoDelivery.currentTime`；跳播送 `seekTo`、`playVideo`）；訊息只接受 YouTube 的 origin 且 `source` 是這個 iframe。`listening` 每 250ms 重送直到收到第一則訊息，4 秒內沒有收到就降級成「更新 `start` 重新載入」；訊息只送到嵌入的 origin（nocookie）。協定是 YouTube 未公開文件化的部分，**需要在真實瀏覽器人工驗證**（LIB-03 是 `@manual`）。頁面的 `Referrer-Policy` 是 `same-origin`，YouTube 嵌入需要來源網域，只在 iframe 元素上設 `referrerpolicy="strict-origin-when-cross-origin"`（不改全站標頭）。Bilibili 沒有公開的控制介面，跳播用 `t` 參數重新載入，另附「在 Bilibili 開啟這個時間」。
7. **步驟的 `actions` 是後端的繁中字串**：`src/pages/item/actions.ts` 用對照表對應到三語文案與實際動作（重試、重新翻譯、重新校正這段、處理該檔案後重新發布、更換模型、開啟 Prompt → 重新處理對話框並預選該步驟；改用 API 處理 → `switch-executor`；上傳 cookie → `POST /api/cookies`；更新 yt-dlp → `POST /api/tools/yt-dlp/update`；設定 API key、語音轉錄、額度、安裝工具 → 設定頁對應分區）。認不得的字串原樣顯示並附「開啟設定」。失敗與停住的步驟一定有「從這個步驟重新處理」，等待 Agent 一定有「改用 API 處理」。
8. **API 缺口**（記在這裡，之後的後端切片處理）：
   - `Stage.actions` 應改成動作代碼（現在是繁中按鈕文字，前端只能比對字串）。部分處理（收尾 D2，2026-11-24，依 /goal 採 advisor 建議，待 owner 追認）：`Stage` 多了 `action_codes`（只列出有穩定代碼的動作，目前只有 `use_asr_now`），`mapActions` 先依代碼對應、同一個動作的文字不重複；其他動作仍比對文字，沒有大改。
   - 沒有 log 片段（OBS-2 的「相關 log 片段」）：步驟面板改連到「紀錄」分頁，顯示 `GET /runs` 的狀態、時間與設定快照；`runs` 也沒有花費、provider 實際回應等欄位。
   - rerun 沒有 `estimate`／`estimate_usd`：對話框顯示「無法預估」。沒有拿 `POST /api/estimate` 代替（它針對網址，可能呼叫 yt-dlp）。（有更好的字幕來源時改顯示 `better_source.estimate_usd`，見 10.24 第 2 點。）
   - 沒有 provider 列表 API：provider 用文字輸入，建議值取自處理方案設定。（2026-11-25 起後端有 `GET /api/providers`〔SEC-R11〕，這裡還沒有改用，列為後續，見 10.25。）
   - ~~沒有列出影音有哪些字幕變體與語言的 API~~：`GET /api/items/:id/artifacts`（LIB-R25）已經能列出各變體、語言與版本（見 10.26 第 6 點），目前只用在紀錄分頁的版本比較；字幕分頁的顯示模式仍依步驟狀態推得，`edited` 仍用一次 `variant=edited` 的查詢確認，沒有改。
   - ~~沒有章節~~、~~說話密度~~（前端依原始字幕計算，見 10.30 第 1 點）、~~LLM chunk 的時間範圍~~（`GET /api/items/{id}/chunks`，LIB-R29；步驟帶的 chunk 進度與「重新校正這段」見 10.30 第 3、4 點）。章節：`GET /api/items/{id}` 已有 `chapters`（CHAP-R7），章節線、章節清單與拖曳選取後的「複製這段字幕」已做（見 10.26）。
   - `ItemDetail` 沒有處理方案名稱：從設定快照的 `profile` 取（沒有就不顯示）。
   - 佇列：~~`GET /api/queue` 只列內建 worker 的任務~~：AGT A13 補上 Agent 任務與租約到期時間，佇列頁已顯示（見 10.23）；仍沒有優先順序欄位與調整優先順序的 API，頁面上明說。~~`POST /api/tasks/{id}/retry`、`cancel` 回 501~~：收尾 D1 已實作，佇列頁接上單一任務的取消與重試（見 10.22）。
   - 「需要你處理」沒有彙總 API：依步驟各查一次 `GET /api/items?status=<stage>:failed&status=<stage>:blocked&limit=1` 的 `total`（7 個請求；同一部影音可能在不同步驟各算一次）。佇列頁收到 failed／blocked／pending／done／skipped 的 `stage.status`、刪除、還原或重新連上時，2 秒 debounce 後重新讀取。
9. **其他**：用垃圾桶中的影音連結進入詳情時提供「從垃圾桶還原」；cookie 對話框關閉時清掉貼上的內容；拖曳捲軸（不只 wheel／touch／按鍵）也會停止跟隨播放。
10. **501 不重試**：TanStack Query 的預設重試排除 501（功能還沒做），佇列沒有啟用時立即顯示說明。
11. **axe 不進 iframe**（`iframes: false`）：嵌入的播放器是跨來源的；`routes.a11y.test.tsx` 用 `defaultRoutes()` 替身，不連網路。
12. **新增相依**：無。`api.patch`、`VirtualListHandle.scrollToIndex`／`firstVisibleIndex`、`formatBytes`／`formatUsd` 是新增的 API，不改既有的意義。
### 10.8 UI-3a：Prompt 庫、處理方案、字幕樣式（2026-11-23）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 導覽的「調整」組（Prompt 庫、處理方案、字幕樣式）、六條路由；`/prompts/$id` 是 lazy route | 完成 | `src/shell/AppShell.tsx`、`src/router.tsx` |
| Prompt 列表：依用途分組（分段、校正、翻譯、選圖、筆記、其他）、目前版本與最新版本、使用中的處理方案、最後修改時間；新增 prompt | 完成 | `src/pages/prompts/PromptsPage.tsx`、`NewPromptDialog.tsx` |
| Prompt 編輯：版本列（切換、未儲存時確認放棄）、CodeMirror 6（`{{變數}}` 高亮、未定義／無法解析的變數 lint 成錯誤，另附文字清單）、可用變數、另存新版本（422 `undefined_variables`）、設為預設、內建唯讀＋另存為新的 prompt | 完成 | `PromptEditorPage.tsx`、`PromptCodeEditor.tsx`、`promptModel.ts` |
| 試跑面板：影音（搜尋＋選擇）、範圍、provider、model；結果用逐字差異＋驗證結果、用量與花費；501／429／409 `needs_action` 各有說明 | 完成 | `playground.tsx` |
| 比較版本：逐行差異；可選「同一段字幕試跑兩個版本」（寫明花費兩倍）並排顯示輸出 | 完成 | `PromptEditorPage.tsx` 的 `CompareDialog` |
| 刪除 prompt：不可復原，先確認（寫明版本數）；409 `prompt_in_use` 列出 `used_by`（處理方案連到編輯頁，影音覆寫連到影音詳情，其他純文字） | 完成 | `DeleteDialog` |
| 處理方案列表與新增、複製（POST，剝掉 null）、設為預設 | 完成 | `src/pages/profiles` |
| 處理方案編輯：流程列（不執行的步驟變淡、刪除線）、編號步驟：1 字幕來源（順序、平台機器翻譯字幕）、2 分段（執行方式、provider／model、prompt＋版本、段內切分、有人工字幕時）、3 校正（＋最低相似度）、4 翻譯（＋OpenCC、目標語言、中文只差字形時）、5 輸出（目標、路徑、格式、ASS 樣式） | 完成 | `ProfileEditorPage.tsx`、`profileModel.ts` |
| 儲存：RFC 7396 merge patch（只送改過的鍵）、422 `errors[].path` 顯示在欄位旁、版本衝突提示 | 完成 | 同上 |
| 字幕樣式列表（內建在前、自訂在後）、複製成自訂樣式、匯入 .ass（讀檔內容送 `content`） | 完成 | `src/pages/styles` |
| 字幕樣式編輯：原文行／譯文行／版面三個分頁（鍵盤可切換）、目標語言與原文語言（帶入預設字型）、前端先檢查顏色與範圍、PATCH 只送改過的欄位；內建唯讀 | 完成 | `StyleEditorPage.tsx`、`styleModel.ts` |
| 預覽：`POST /api/ass-styles/preview` 回 PNG 與雙來源標頭；無影片預設以合成範例畫布即時預覽（支援背景、比例、單／雙語、自訂範例文字與放大彈窗），可切真實影音影格，debounce 300ms、新請求取消舊的、501/502 框外顯示錯誤原因並提供明確標示之瀏覽器近似預覽 | 完成 | `src/components/{AssStylePreview.tsx,AssStylePreviewModal.tsx,AssStyleApproxPreview.tsx}` |
| 逐字差異元件（`diffChars`、`DiffText`） | 完成 | `web/shared/src/diff.ts`、`DiffText.tsx` |
| 被頻道訂閱使用的處理方案，修改前提示受影響的訂閱 | 完成（2026-11-25，見 10.28）：儲存前讀 `GET /api/subscriptions` | `ProfileEditorPage.tsx` |
| 處理方案刪除、版本紀錄（`GET /api/profiles/{id}/versions`）的檢視與還原 | 未做：pages.md §8 沒有要求，留給之後 | — |
| 處理方案的 `llm`、`agent`、`subtitle_rules`、`glossary`、`supadata`、`translate.length_ratio`、`outputs[].lang` | 未做：pages.md §8 的線框沒有這些欄位；表單不顯示，但原樣保留（儲存只送改過的鍵） | — |
| 輸出的 `on_user_change`、字幕來源的後備 `language.fallback` | 完成（2026-11-25，見 10.28） | `ProfileEditorPage.tsx`、`profileModel.ts` |
| 關鍵畫面（frames）與筆記（note）步驟、流程列 | 完成（2026-11-25，見 10.28）：schema 在 M3-S0 就已接受，原本的理由失效 | `ProfileEditorPage.tsx`、`profileModel.ts` |
| sponsorblock、chapters、summary 步驟 | 不顯示：不在 pages.md §8 的線框中（沒有要求）；原樣保留 | — |
| 內建樣式用同一張畫面渲染成縮圖並排比較（無媒體預設使用範例畫布，支援背景切換、捲入視窗才載入、一次一張與點擊開啟預覽彈窗） | 完成（Issue #51 更新） | `src/pages/styles/BuiltinCompare.tsx` |
| libass 真實渲染的視覺驗收、CodeMirror 在真實瀏覽器的鍵盤與螢幕閱讀器操作 | owner 手動驗收 | — |

### 10.9 UI-3a 的決定

（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）

1. **唯一的後端改動：CSP 的 `img-src` 加 `blob:`**（`internal/webui/webui.go`，測試檢查 `img-src` 只有 `'self'`、`blob:` 與兩個縮圖網域）。預覽 API 回 PNG，前端以 object URL 顯示；jsdom 不執行 CSP，沒有這項時測試全綠、真實瀏覽器卻是破圖。替代方案（改成 GET 圖片網址、data URI）都要改 API 或放寬更多。風險：`blob:` 只能由同源的 JS 產生，前提是已經有 script 執行。
2. **「被哪些處理方案使用」在前端組合**：`GET /api/prompts` 沒有這項資料，列表另外讀 `GET /api/profiles`，解析 `config.stages.*.prompt`（`<id>`、`<id>@default`、`<id>@N`）。代價：多一次請求；只看處理方案目前的版本，看不到全域設定、頻道與影音層的引用（刪除時後端的 409 `used_by` 會列出全部）。
3. **可用變數寫在前端**（`promptModel.ts` 的 `PROMPT_VARIABLES`，規則與 `internal/prompts/vars.go` 一致）：後端所有類型共用 7 個變數、沒有清單 API。後端改了要同步；依類型區分時改 `promptModel.ts`。
4. **試跑只能用已儲存的版本**（API 只接受 `<id>@N`）：有未儲存的修改時提示「試跑已儲存的 vN」。試跑前沒有預估 API，只在完成後顯示用量；`estimate_usd` 是 null 時寫明「計價表沒有這個模型的價格」，不自己算。（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）pages.md §7 線框的「預估 $0.004」不實作：PRM 待決問題 P10 規定 `estimate_usd` 以 provider 回報的用量計算（試跑之後才有），而 `POST /api/estimate`（ING-R8）的輸入是網址與處理方案、估的是整部影音的處理，不能估「某段字幕 × 某個 prompt 版本 × 某個 model」；要在試跑前估就得新增 dry-run 端點。以能力規格為準，pages.md 的線框說明已更正，PRM P10 的措辭一併更正。
5. **刪除 prompt 用確認框**（§3.5 不可復原的操作）：後端是硬刪除，沒有可以還原的方式。
6. **處理方案的樂觀鎖在前端補**：PATCH 沒有 If-Match。儲存前先讀一次，版本和開始編輯時不同就跳出衝突（重新載入／仍要儲存：只寫改過的鍵）；儲存後回應的版本不是「開始時 + 1」時也明確告知。兩次請求之間仍有很小的窗口；要完全關閉需要後端支援 `If-Match` 或 `expected_version`。
7. **處理方案表單編輯 config 的副本**，儲存時算 merge patch；選「沿用全域設定」就刪掉該鍵（送 null），讓步驟的 executor 回到「沿用全域設定」時整個 `stages.<步驟>` 一起刪掉（寫出來的步驟會被檢查完整性，D8）。「複製」用已儲存的設定，不含未儲存的修改。
8. **provider 沒有列表 API**：文字欄位加 `datalist`（內建的 anthropic、openai），model 自由輸入；試跑面板同樣。（2026-11-25 起後端有 `GET /api/providers`，`datalist` 還沒有改用它，列為後續，見 10.25。）
9. **用語**：步驟 `segment` 沿用既有字典的「分段」（`stage.segment`），pages.md 的「斷句」沒有改既有字串；Prompt 庫的分組也用「分段」。英文的處理方案沿用用語表的 Preset。
10. **字型**：API 依 `lang` 帶入預設字型後，分不出原本是不是空字串（自動）。表單只送改過的欄位，所以打開表單不會把自動字型寫死；把字型欄位清空就送 `""`（依語言自動）。顏色用文字欄位（`<input type="color">` 會丟掉不透明度）加色塊。
11. **共用元件**：`SelectField`、`ItemPicker`（試跑與樣式預覽都要選影音；只列 `GET /api/items` 的前 50 部，用標題搜尋縮小）放進 `components/`（ItemPicker 用獨立的 `queryKeys.items.picker(q)`，不放在媒體庫 infinite query 的 `items.lists()` 前綴下）；逐字差異放 `web/shared`，與 UI-2 分支的 `pages/item/diff.ts` 形狀相同，合併時改成都從 `@shared` 匯入、刪掉重複的一份。
12. **新增相依**：`@codemirror/state` 6.7.6、`view` 6.43.15、`commands` 6.11.1、`lint` 6.9.7（都發佈超過 2 週）；transitive 的 `@lezer/common`、`style-mod` 用 npm `overrides` 鎖在 1.5.5、4.1.4（最新版未滿 2 週）。CodeMirror 只在 lazy chunk（約 104KB gzip），初始 JS 由約 174KB 增加到約 198KB（三個頁面與共用元件）。CodeMirror 透過 style-mod 插入 `<style>`，依賴 10.3 的 `style-src 'unsafe-inline'`。
13. **eslint**：`i18next/no-literal-string` 的屬性排除清單加上事件處理器（`on[A-Z].*`）與 `form`、`accept`、`list`、`stage`、`path`：這些屬性裡的字串是欄位路徑與列舉值，不是顯示的文字。
14. **測試**：`src/test/setup.ts` 補上 `Range.getClientRects`／`getBoundingClientRect`（CodeMirror 在 jsdom 需要）；預覽的 debounce 用真實計時器驗證（連續改三次只送一次、內容是最後一次）。


頁面清單（2026-11-23，M5 規格展開時暫定，視覺與文案待 Hub UI 切片補上）：登入、帳號（登入方式、Hub token、我的分享）、管理（使用者與群組、檢舉、下架申請、稽核紀錄）、下架申請表單見 [HACC](../specs/HACC-hub-accounts.md) 的介面；首頁與搜尋、影片頁（版本比較）、版本頁見 [HREP](../specs/HREP-hub-repository.md) 的介面；Client 端的「分享到 Hub」對話框與設定頁的 Hub 區段見 [HSHR](../specs/HSHR-hub-sharing.md) 的介面。

### 10.10 UI-3b：設定、詞彙表與術語候選、設定匯出與匯入（2026-11-23）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 設定頁版面：左側分區清單、右側表單、每個分區各自儲存；窄螢幕（< 768px）清單收成頂部的下拉選單；未知分區導到第一個分區 | 完成 | `src/pages/SettingsPage.tsx`、`src/styles/settings.css` |
| 服務與金鑰：7 個 provider 的 API key（只顯示末四碼，只能設定、更換或清除，清除先確認）、Supadata 取得字幕的方式、`command` provider 的唯讀說明 | 完成 | `src/pages/settings/ServicesSection.tsx` |
| 服務與金鑰：「測試連線」、模型停用公告、列出設定檔中的 `command` provider | 完成（2026-11-25，後端加 `GET /api/providers` 與 `POST /api/providers/{id}/test`，SEC-R11；見 10.25） | `src/pages/settings/ServicesSection.tsx` |
| 帳號與 Cookie：上傳 YouTube／Bilibili cookie（貼上或選擇檔案）、這次上傳的數量與時間、`cookie_*` 錯誤的說明 | 完成 | `AccountsSection.tsx` |
| 帳號與 Cookie：最後一次成功使用的時間、是否失效 | 已做（2026-11-25）：`GET /api/cookies`（SEC-R12）回每個平台的狀態，UI 顯示狀態、上傳時間、最近一次成功使用與使用（相對時間，滑過顯示完整時間）；失效時顯示提示與「重新上傳」（焦點移到該平台的貼上欄位）。失效只認「帶 cookie 仍被要求登入」（目前只有 Bilibili 判定得到，YouTube 只會是可以使用或未知），見 SEC 待決問題 | — |
| 語言：預設目標語言、中文變體、原文字幕的語言優先順序（新增、移除、上下移）、平台翻譯字幕、fallback；介面語言 | 完成 | `LanguageSection.tsx` |
| 輸出：本機影片旁與資料夾的說明（在處理方案中設定）；vault 與 hook 唯讀說明「尚未啟用（M3 起提供）」（10.24 第 8 點改成唯讀列出設定檔的 vault 與 hook） | 完成 | `OutputsSection.tsx` |
| MCP 與 Agent：token 列表（名稱、前綴、scope、建立、最後使用、到期、狀態）、建立（scope、到期 7 天／30 天／90 天〔預設〕／1 年／不設到期）、只顯示一次並可複製、撤銷先確認；Claude Code 指令；Agent 的 `max_claims`、`lease`、`timeout`、`on_timeout`、`on_validation_failure` | 完成 | `AgentSection.tsx` |
| token 輪替（AUTH-R21） | 未做：M4 | — |
| 詞彙表：全域與頻道詞彙表的檢視與整份取代；頻道的術語候選（接受、拒絕、409 `term_candidate_decided` 顯示「已被處理」並重新整理；已處理的收在 `<details>`） | 完成 | `GlossarySection.tsx` |
| 詞彙表：修改後接受、批次決定、頻道選單 | 未做：沒有 API（GLOS 是 M4；沒有頻道列表 API） | — |
| 系統：外部工具的路徑、來源與能否使用；更新 yt-dlp、回到上一個版本；資料目錄與監聽位址 | 完成 | `SystemSection.tsx` |
| 系統：程式、schema 與工具的版本；磁碟用量 | 完成（2026-11-25，見 10.28）：版本來自 `GET /api/system`（新增 OPS-R22），磁碟用量讀總覽的 `GET /api/overview`（LIB-R22） | `SystemSection.tsx`、`internal/app/toolversions.go` |
| 系統：媒體檔保留天數 | 未做：媒體檔保留策略不在 M4（ADR-0021 第 8 點），沒有設定可以顯示 | — |
| 匯出與匯入：下載 YAML、匯入前先確認、422 逐項顯示 `errors[]`、成功時列出新建立／新版本／沒有變更／預設處理方案 | 完成 | `ConfigSection.tsx` |
| 匯入前的 dry-run 差異預覽 | 未做：後端沒有 dry-run（SEC 規格的待決問題） | — |
| 外觀：淺色／深色／跟隨系統（和導覽底部共用同一個值） | 完成 | `AppearanceSection.tsx`、`src/theme/useTheme.ts` |
| 外觀：介面密度 | 完成（2026-11-25，見 10.28）：design-language.md 新增 §5.5（舒適、緊湊） | `AppearanceSection.tsx`、`src/theme/density.ts`、`src/styles/density.css` |
| 登入：修改密碼（目前的密碼、新密碼、再輸入一次；錯誤與鎖定倒數） | 完成（新增後端路由，見決定 1） | `LoginSection.tsx`、`internal/api/auth_password.go` |
| 登入：工作階段列表、反向代理驗證、OIDC | 未做：M4 | — |
| 通知、預算 | 分區列出，內容是「M4 起提供。」，沒有表單（UI-4 已補上，見 10.12） | `PlannedSection.tsx` |
| 測試：每個分區一個 axe 測試（有 API 替身資料）、key 只顯示末四碼且不留在畫面上、token 只顯示一次、cookie 上傳與錯誤、改密碼錯誤與不一致、候選 409、匯入逐項錯誤、匯出、更新 yt-dlp、語言整段送出、主題同步 | 完成 | `src/pages/settings/settings.test.tsx` |

### 10.11 UI-3b 的決定

（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）

1. **唯一的後端改動：`POST /api/auth/password`**。AUTH-R2 要求「修改密碼要透過設定頁」，但沒有路由，`notesteme password set` 當時還沒實作（現在已實作，見 AUTH 待決問題 A28），沒有替代方案。只有 owner（token 即使有 `admin` 也 403）、與登入共用鎖定（AUTH-R6）、目前的密碼錯誤回 422 `invalid_password`（不用 401，避免被當成 session 失效而導到登入頁）、新密碼只要求非空、成功後在同一個交易中撤銷目前以外的所有 session。細節記在 AUTH 規格的待決問題。其他缺口（測試連線、cookie 狀態、工具版本、磁碟用量、匯入 dry-run、頻道列表）都**不補後端**，UI 明確寫「後端還沒有提供」；有排程的寫「M3／M4 起提供」，沒有排程的不捏造里程碑。（測試連線之後在 2026-11-25 補上後端，見 10.25；工具版本與磁碟用量見 10.28。）
2. **分區**：依 pages.md §12 的順序，另外加一個「匯出與匯入」分區（`config`），不併進「系統」：兩者的權限與風險不同（匯入會取代處理方案）。詞彙表放在設定頁的「詞彙表」分區（pages.md §12 已列），不另開 `/channels/:id/glossary`。
3. **未知分區**導到第一個分區（`<Navigate replace>`，不改 `router.tsx`）；原本 UI-0 的「顯示找不到」測試一併改掉。
4. **窄螢幕**：分區清單在 767px 以下隱藏，改成頂部的 `<select>`（切換時導到該分區）。
5. **主題與介面語言的快速切換保留在導覽底部**（UI-0 決定 6 的後續），設定頁的「外觀」「語言」分區有同樣的選項；主題改由 `theme.ts` 的 `subscribeTheme`／`useTheme` 共用，兩邊不會不同步。介面語言本來就由 i18next 共用。
6. **secrets 的處理**：API key、cookie、token 明文、密碼只放在元件的 `useState`，送出時立即清空（失敗也要重新輸入）；不用 TanStack Query 的 `useMutation`（`variables`、`data` 會留在 MutationCache），不放進 URL、localStorage、toast、錯誤訊息。API key 欄位 `type="password"`、`autocomplete="new-password"`；cookie 的 textarea `autocomplete="off"`，選擇檔案時內容不顯示；token 對話框關閉時清掉。
7. **服務與金鑰的 provider 清單**照抄後端白名單（`internal/secrets/services.go` 的 `allowedServiceProviders`）：後端沒有列表 API（2026-11-25 起有 `GET /api/providers`，但它列的是 provider 本身，不是「可以設定 API key 的服務商」，所以 API key 的清單仍照抄白名單，見 10.25）。後端增減 provider 時要同步改 `SERVICE_PROVIDERS`。PUT services 是部分更新，每次只送正在改的那一個 provider（`api_key: ""` 是清除）。
8. **整段取代的區段**（`language`、`agent`、`supadata`）：GET 後在本地修改、整段 PUT；沒有填的欄位直接省略（不送 `""` 或 `null`，後端不接受）。`language` 的 GET 已合併預設值；`agent` 沒有存過時是 `{}`，表單顯示預設值的提示（AGT 待決問題 A3 的預設）。422 的 `errors[]` 逐項顯示 path 與訊息。
9. **輸出**：全域設定沒有 `outputs` 區段（`/api/settings/outputs` 不存在），所以「輸出」分區只說明在處理方案中設定；沒有連到 `/profiles`（UI-3a 同時在做，避免互相依賴的路由型別）。
10. **詞彙表的頻道**用文字輸入（UUID 或 `平台:頻道 ID`），選擇只在元件 state，不加 search 參數（不改 `router.tsx`）。接受候選後同時讓頻道詞彙表重新讀取；409 `term_candidate_decided` 顯示「已被處理」並重新讀取候選。
11. **token 的 Claude Code 設定片段**用 `claude mcp add --transport http notesteme <origin>/mcp --header "Authorization: Bearer <token>"`；分區上顯示占位字串，建立後的對話框可以複製含真正 token 的指令。輪替（AUTH-R21）是 M4。
12. **匯入沒有預覽**：先跳確認框說明「同名取代、不刪除、可能改預設處理方案」，再套用；成功後讓 `profiles` 的 query 失效。匯出用 Blob 下載 `notesteme-config.yaml`（`blob:` 的下載不受 CSP 的 `connect-src` 限制）。
13. **bundle**：設定頁沒有做 lazy route（不改 `router.tsx`），初始 JS 由約 174KB 增加到約 194KB（gzip，預算 300KB）。


### 10.12 UI-4：訂閱、成本、筆記模板、通知與預算、影音詳情的畫面與筆記（2026-11-23）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 導覽：工作組加「訂閱」、調整組加「筆記模板」、系統組加「成本」；五條新路由都是 lazy route | 完成 | `src/router.tsx`、`src/shell/AppShell.tsx` |
| 訂閱列表（頻道或網址、平台、檢查頻率、上次與下次檢查、處理方案、最近的錯誤）、空狀態 | 完成 | `src/pages/subscriptions/SubscriptionsPage.tsx` |
| 新增訂閱抽屜：網址、處理方案、檢查頻率、回補範圍、過濾條件（片長、Shorts、直播、標題 regex）、「同一個頻道只在一台實例上訂閱」提醒、422 逐欄、重複訂閱連到已有的訂閱 | 完成 | `SubscriptionForm.tsx`、`subModel.ts` |
| 試跑預覽（`POST /api/subscriptions/preview`、`/{id}/preview`）：會連外與消耗 rate limit 的提示、第一次要按「試跑預覽」、之後 800ms debounce 並取消舊請求、429 顯示 `retry_after_s`、`none` 模式的說明、略過原因的三語對照 | 完成 | `SubscriptionForm.tsx` |
| 訂閱詳情：PATCH 只送改過的欄位、立即檢查、停用（確認）、啟用、刪除（確認，寫明影音保留）、探索到的條目（依決定篩選、limit 每次加 200，上限 5000） | 完成 | `SubscriptionPage.tsx` |
| OPML／Takeout 匯入（multipart）與結果（新增數、重複、逐列失敗） | 完成 | `SubscriptionsPage.tsx` |
| SSE：`subscription.checked`／`check_failed` 讓訂閱的 query 失效 | 完成 | `src/events/{types,invalidation}.ts` |
| 成本頁：本月花費／預算／預計月底（2 位小數）與「調整預算」、`notices`（`prices_stale` 依 code 提供「確認計價表」）、找不到單價的次數、日期範圍與分組在 URL、依分組的長條圖（附同資料的表格）、明細（cursor 分頁，未知單價顯示「未知單價」、預留顯示「預留」）、CSV 匯出（範圍超過 366 天時停用） | 完成 | `src/pages/costs` |
| 計價表：內建與覆寫、確認日期與過期、確認內建計價表、新增或覆寫單價（已有單價時先確認舊價 → 新價）、移除覆寫（確認） | 完成 | `src/pages/costs/PricesPanel.tsx` |
| 筆記模板列表（內建在前、版本、檢查數）、新增與複製（`from`） | 完成 | `src/pages/noteTemplates/NoteTemplatesPage.tsx` |
| 筆記模板編輯（三欄）：模板內文、名稱、「閱讀」按鈕、可用變數、五項自動檢查（全部取消時送 `checks: []`）、另存新版本（422 顯示在內文旁）；內建唯讀只能複製；中欄連到 `note-default`、`note-map-default`；右欄用一部影音的筆記預覽已儲存的版本（`<id>@<版本>`），`409 no_note` 顯示說明（10.24 改成有修改時用草稿預覽、內文改用 CodeMirror） | 完成 | `NoteTemplateEditorPage.tsx` |
| 設定的「通知」分區：端點列表（類型、主機／末四碼、事件、啟用狀態）、新增與編輯（四種 notifier 的欄位、密鑰只寫不讀、七個事件）、傳送測試通知與結果、停用與刪除（確認）、最近的通知（outbox） | 完成 | `src/pages/settings/NotificationsSection.tsx` |
| 設定的「預算」分區：月預算、單部上限、提醒門檻、預算時區；本月花費、預留與剩餘 | 完成 | `src/pages/settings/BudgetSection.tsx` |
| 影音詳情的「畫面」分頁：印樣（只看選中的／全部候選）、時間（點擊跳播）、章節、圖說、排除原因、張數摘要與不足提示 | 完成 | `src/pages/item/NotePanels.tsx` |
| 影音詳情的「筆記」分頁：閱讀字體渲染（標題、段落、清單、callout、表格、程式碼、連結只留 http／https 與站內路徑（2026-11-25 依 NFR-SEC-2 修正，原本放行 mailto，見 10.31）、wikilink 轉文字）、同一部影音的時間連結點擊跳播、`![[…frame_NNNN.jpg]]` 對應到畫面圖片、自動檢查、寫入 vault 的路徑與 commit、過時提示與「重新產生筆記」、下載 Markdown | 完成 | `NotePanels.tsx`、`src/notes` |
| 總覽（`/`，依賴 LIB-09 `/api/overview`）、媒體庫的批次操作（LIB-08 `POST /api/items/batch`）、搜尋、Hub | 未做：後端還沒有（不放會 501 的入口） | — |
| 訂閱列表的「新內容」欄 | 完成（10.24 第 6 點，SUB-R14） | `src/pages/subscriptions/SubscriptionsPage.tsx` |
| 處理方案被訂閱使用時的提示 | 未做：沒有「哪些訂閱用這個處理方案」的查詢（可以從列表的 `profile` 組合，留給之後） | — |
| 筆記模板的檔名與資料夾版面規則 | 不提供：vault 只在設定檔定義（ADR-0020、VAULT V1），頁面只說明 | — |
| `G` 然後 `S` 的快捷鍵、`1`–`4` 切換詳情分頁 | 未做：快捷鍵仍是之後的切片（10.1） | — |
| 真實瀏覽器的視覺、鍵盤與螢幕閱讀器驗收（`@ui @manual`） | owner 手動驗收 | — |

驗證：vitest 34 個檔案 375 個測試（每個新頁面與分區都有 axe 測試，`a11yRoutes` 加了 10 條路徑）、i18n 三語各 1384 個 key、初始 JS 260.4KB gzip（UI-3b 後約 241.5KB；增加的主要是三語字串與設定頁的兩個分區，頁面本身都在 lazy chunk）。

### 10.13 UI-4 的決定

（2026-11-23，依 /goal 採 advisor 建議，待 owner 追認）

1. **不改後端**：沒有新增路由或欄位，OpenAPI 與 `schema.d.ts` 沒有變動。
2. **介面語言**：brief 寫的 zh-TW／ja 與 repo 不符；照 repo 的 `zh-Hant`、`zh-Hans`、`en`。
3. **scope**：沒有查詢目前身分與 scope 的 API（`/api/auth` 只有 login、logout、password，`/api/auth/sessions` 當時尚未實作，AUTH 切片已補上）。Web UI 以 owner 的 session 登入，有全部權限，所以不依 scope 隱藏按鈕；token 才有 scope 限制，萬一收到 403 由 `ErrorCallout` 顯示。之後有 `GET /api/auth/me` 之類的路由時再依 scope 停用按鈕。
4. **金額**：API 回傳的是浮點數美元（micro-USD ÷ 1e6），前端不自己加總，只顯示伺服器算好的總額、預留與預計。頂部一行與預算分區依 COST 規格用 2 位小數；明細的單筆金額常小於 1 美分，沿用 `formatUsd`（小於 $0.01 時最多 4 位，**偏離規格「四捨五入到兩位」**）；單價最多 6 位。幣別符號用 `Intl`（繁中、簡中是 `US$`），與 UI-2 的 `formatUsd` 一致，不硬寫 `$`。`state: unknown` 顯示「未知單價」，不顯示 `$0.00`；`unknown_calls` 在頂部說明並連到計價表。
5. **訂閱的試跑預覽不在開頁時自動執行**：預覽會連外並消耗 rate limit（SUB-R10、handoff 給 UI 的提醒），開啟頁面或抽屜時不送；按過一次「試跑預覽」之後，修改設定才以 800ms debounce 即時更新（pages.md 的「即時更新」），新請求取消舊的，429 不自動重試。新增時網址要先像 http(s) 網址才能預覽。
6. **訂閱詳情是頁面，不是抽屜**：pages.md §5 畫的是抽屜，§2 的路由表有 `/subscriptions/:id`；做成獨立頁面（可加書籤，條目列表也放得下）。
7. **訂閱 PATCH 只送改過的欄位**：`backfill` 一送就會在下一次檢查重新評估（SUB-R3），沒改就不送；`overrides` 是整個取代，表單沒有它，永遠不送；處理方案改回預設送 `profile: ""`。片長在表單用分鐘（API 是秒）。
8. **條目列表沒有 cursor**：`GET /entries` 只有 `limit`，「載入更多」改成每次把 limit 加 200（上限 5000），不另做虛擬化。
9. **成本的長條圖**：用表格的列畫水平長條（`aria-hidden`），金額與次數以文字放在同一列，所以不另外需要文字替代；不加圖表套件。依日期分組時每列是一天（不是直立的長條）。
10. **CSV 匯出**是 `<a download>` 的 GET；錯誤時瀏覽器會下載到 JSON，所以前端先檢查範圍（1～366 天）不合法時不顯示連結。匯出用回應中的 `from`、`to`（伺服器依預算時區決定的預設值），不用瀏覽器的時區計算本月。
11. **計價表放在成本頁**（`#prices`），`prices_stale` 的「調整單價」捲到那裡；pages.md §11 沒有畫計價表，COST-03 與 COST-R13 的動作需要它。覆寫已有的單價時先在對話框內顯示「舊價 → 新價」，再按一次「確認覆寫」。
12. **通知的密鑰**比照 UI-3b 決定 6：只放在元件 state，送出時立即清空（失敗也要重新輸入），不用 `useMutation`；編輯時沒有重新輸入就不送（後端保留原值，NOTIFY-R6），清空選填的非機密欄位送 `null`。ntfy 的 token 目前沒有「移除」的操作（PATCH 的 `null` 可以刪，UI 沒有做）。
13. **還沒有產生端的事件**（`digest`、`alert`、`source.better_available`：DIG、OPS 告警、SRC-10 尚未實作）仍可勾選，旁邊標示「尚未會發出」（已過期：DIG、OPS、SRC-10 實作後這個標示已經移除）。
14. **預算分區** PUT 只送 `monthly_usd`、`per_item_usd`、`warn_at_percent`、`timezone` 四個欄位（GET 另外回傳的 `month`、`spent_usd` 等送回去會 422）；空白送 `null`（不限）。時區用文字輸入，驗證交給後端。
15. **筆記模板**：沒有單筆 GET，編輯頁從列表找；預覽只能用已儲存的版本（API 吃 `<id>@<版本>`），有未儲存的修改時提示（10.24 第 7 點已改成用草稿預覽）。三欄的中欄只連到 Prompt 庫：沒有 API 把模板和 prompt 綁在一起（處理方案分別選）。可用變數與五項檢查寫在前端（`NOTE_CHECKS`、`TEMPLATE_VARS`，與 NOTE-R7、R11 一致；後端改了要同步）。
16. **Markdown renderer 自寫**（`src/notes/markdown.ts`、`NoteMarkdown.tsx`）：輸出 React element，不用 `dangerouslySetInnerHTML`，不加相依；原始 HTML 一律是文字，連結只留 http／https 與站內路徑（2026-11-25 依 NFR-SEC-2 修正，原本放行 mailto、丟掉站內路徑，見 10.31），`![](…)` 外部圖片只顯示替代文字，wikilink 只留文字，標題層級往下移一層（頁面已有 h1）。只支援筆記會用到的語法（巢狀清單攤平成一層）。
17. **筆記中的畫面嵌入**以檔名的 `frame_NNNN` 對應到 `GET /api/items/{id}/frames/{n}?size=thumb`（`internal/notes/render.go` 的 `%04d` 就是畫面編號）。待決：frames 重跑後版本會換，筆記若還沒重新產生，NNNN 可能指到新版本的另一張畫面（vault 內的檔案是 pin 住的舊版本，不受影響）；需要的話 API 要讓筆記帶畫面版本。
18. **時間連結跳播**只在連結指向同一部影音時（比對主機、路徑與 YouTube 的 `v`；`t=` 或 `#t=`）攔截，其他連結開新分頁。
19. **畫面與筆記只在切到該分頁時讀取**，404 `no_frames`／`no_note` 是「還沒有」，顯示說明不當成錯誤；SSE 的 `stage.status` 在 frames、note、publish `done` 時讓兩者失效。詳情頁的分頁順序是字幕、畫面、筆記、步驟、紀錄、輸出（README §3.6 的 1–4 是字幕、畫面、筆記、紀錄）。
20. **共用檔案只增不改**：`router.tsx`、`queryKeys.ts`、locale JSON、`SettingsPage.tsx`（通知、預算改接新的元件，`PlannedSection` 保留但目前沒有分區使用）、`a11yRoutes.ts`、`fixtures.ts`；`router.test.tsx` 的導覽清單與 `settings.test.tsx` 的「通知與預算只說明 M4 起提供」測試依新行為修改。新的樣式在 `src/styles/m4.css`（由 `main.tsx` 載入）。

### 10.14 UI-5：搜尋、術語審核、bundle、系統告警與備份、摘要與彙整、更好的字幕來源（2026-11-24）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 字幕全文搜尋 `/search?q=&lang=`（lazy route）：送出前檢查空白與 200 個 code point、伺服器 422 顯示訊息、依影音分組、命中範圍依 `highlights` 切成 `<mark>`（React 節點，不用 innerHTML）、前後文、字幕帶 `lang`、游標「載入更多」與游標失效重讀、點結果跳到影音詳情的那一句（`?t=`） | 完成 | `src/pages/search` |
| 媒體庫搜尋欄下的「在字幕內容中搜尋」入口 | 完成 | `src/pages/LibraryPage.tsx` |
| 設定「詞彙表」分區的術語審核（GLOS-R7）：狀態與頻道篩選、依頻道分組、來源影音與時間、接受／改寫後接受（預填原詞）／拒絕、加到這個頻道或全域、多選後一次接受或拒絕（上限 100）、422 的 `decisions.<n>` 對回那一列、409 `glossary_full` 與 `term_candidate_decided` 分開處理、游標分頁 | 完成（lazy） | `src/pages/settings/TermReview.tsx` |
| 影音詳情的「匯出 bundle」（`<a download>`） | 完成 | `src/pages/item/ItemPage.tsx` |
| 設定「系統」分區的「匯入 bundle」：multipart 上傳、「影音已存在時加成新版本」（`on_existing=add_versions`）、上限提示（不在前端擋）、422 的訊息與 `entry`／逐欄錯誤、413、409 已存在時提示勾選、成功時顯示匯入與略過數並連到影音 | 完成（lazy） | `src/pages/settings/BundleImport.tsx` |
| 設定「系統」分區的系統告警（種類、訊息、對象、開始時間與已持續多久）與每日備份（最近一次成功、下一次執行或已停用、最近一次失敗的原因） | 完成（lazy） | `src/pages/settings/OpsStatus.tsx` |
| 影音詳情的摘要（譯名、摘要、重點，純文字、帶 `lang`）與摘要後暫停的「繼續處理」「取消處理」；步驟分頁的 `繼續處理`、`取消`、`重新產生摘要`、`改用更好的字幕重跑`、`重新查詢 SponsorBlock`、`從章節重跑` 對應到動作 | 完成 | `src/pages/item/{SummaryBlock.tsx,actions.ts}` |
| 媒體庫「等你決定」（`/library?blocked=awaiting_user`，彙整的連結）與「繼續處理已載入的 N 部」（確認後每 100 部一批） | 完成（近似篩選，見 10.15 第 4 點） | `src/pages/library/{filters.ts,ContinueBar.tsx}` |
| 設定「通知」分區的彙整：列表、新增與編輯（PATCH 只送改過的欄位）、只能選勾了「彙整」事件的端點（1～5 個）、停用與刪除先確認、預覽 | 完成（lazy） | `src/pages/settings/DigestsPanel.tsx` |
| 影音詳情的「有更好的字幕來源」提示（`estimate_usd` 為 null 時寫「無法預估費用」）與「改用更好的字幕重跑」（從字幕步驟重新處理）；排定的重新 Probe 時間 | 完成 | `src/pages/item/BetterSource.tsx` |
| 通知分區移除「彙整」「系統告警」「有更好的字幕來源」的「尚未會發出」標示 | 完成 | `src/pages/settings/NotificationsSection.tsx` |
| AUTH 的 token 輪替、工作階段列表、OIDC 登入按鈕 | AUTH 切片已完成，沒有重做 | `src/pages/settings/{AgentSection,LoginSection}.tsx`、`src/pages/LoginPage.tsx` |
| 總覽（LIB-09）、媒體庫的批次操作（LIB-08）、Hub UI | 未做：`/api/overview`、`/api/items/batch` 仍是 501 stub，不放入口 | — |
| 匯出時選擇產出種類 | 未做：`GET /api/items/{id}/bundle` 沒有參數（見 10.15 第 6 點） | — |
| 真實瀏覽器的視覺、鍵盤與螢幕閱讀器驗收（`@ui @manual`：SRCH、GLOS、BND、OPS、DIG、SRC-10） | owner 手動驗收 | — |

驗證：vitest 42 個檔案 414 個測試（新頁面與新區塊都有 axe 測試，`a11yRoutes` 加了 `/search` 兩條路徑）、i18n 三語各 1537 個 key、初始 JS 271.2KB gzip（UI-4 之後約 261.6KB；增加的主要是三語字串，設定的四個新區塊與搜尋頁都在 lazy chunk）。**沒有改後端**（OpenAPI 與 `schema.d.ts` 不變）。

### 10.15 UI-5 的決定與待決問題

（2026-11-24，依 /goal 採 advisor 建議，待 owner 追認）

1. **搜尋是獨立的 lazy route `/search`**，入口在媒體庫的搜尋欄下方（「在字幕內容中搜尋「…」」，帶入目前的標題搜尋文字）；不加導覽項目，也不做指令面板（§3.1 仍是之後的切片）。SRCH 的 `@ui @manual` 場景寫「在搜尋欄選擇『字幕內容』」，這裡是搜尋欄旁的連結，不是同一個欄位的切換。查詢與語言存在 URL。
2. **搜尋結果依影音分組**（SRCH 待決問題 S5 允許前端分組）：只把相鄰的同一部影音放在一起，順序照 API（SRCH-R7）。單頁 50 句；OpenAPI 把 `limit` 定成字串，照字串送。
3. **跳轉時間**：影音詳情的 `?t=` 只收整數秒（會 floor），結果的 `start` 是毫秒，所以送 `ceil(start)`，超過這一句的 `end` 時退回 `floor(start)`，避免定位到前一句。
4. **「等你決定」是近似篩選**：`GET /api/items` 沒有依 `block_reason` 篩選，`/library?blocked=awaiting_user` 換成 `status=summary:done&status=summary:skipped&status=segment:blocked`（DIG-R6 的下一步是 `segment`）。會混入因預算等其他原因停在分段的影音，以及漏掉「這次執行不含 segment」時停在更後面步驟的影音；橫幅寫明，批次繼續時伺服器會以 `not_awaiting_user` 略過。**待決**：建議 API 加 `blocked=<reason>` 篩選（或在列表回傳 `awaiting_user`）。（後端補洞切片已在 `GET /api/items` 加上 `blocked=<原因>`，見 LIB 待決問題；UI-8 已改用它，見 10.21 第 1 點。）
5. **批次繼續**只送「已載入」的影音（不是篩選結果的全部），先確認（之後的步驟會計入預算），每 100 部一批，toast 顯示繼續與略過的數量。沒有做逐列選取（那屬於 LIB-08 的批次操作）；DIG 的 `@ui @manual` 場景「Continuing several items from the library」若要求逐列勾選，等 LIB-08 一起做。
6. **bundle 匯出沒有選產出種類**：API 沒有參數，匯出現行版本的全部產出（BND-R1）。**待決**：pages.md §4 的匯出選單與 brief 提到「選產出種類」，需要的話 API 要加 `kinds` 參數。
7. **bundle 匯入的大小上限**只在設定檔（`bundles.import.max_upload_bytes`），API 不提供，前端只提示「預設 64 MiB」、不在前端擋，以 413 的訊息為準。409 `bundle_item_exists` 的訊息提到 `on_existing=add_versions`（給 CLI／API 的說法），UI 改寫成「勾選『影音已存在時，把產出加成新版本』」並提供一鍵勾選。**待決**：409 沒有 `item_id`，不能直接連到已存在的影音；BND 的 `@ui @manual` 場景要求影音詳情顯示「從 bundle 匯入」與來源實例，`GET /api/items/{id}` 沒有 `imported_from`，目前沒有顯示。（後端補洞切片已補：409 `bundle_item_exists` 帶 `item_id`、詳情有 `imported_from`，見 BND 待決問題 N23、N24；UI-8 已加上連結與顯示，見 10.21 第 2、3 點。）
8. **術語審核放在「詞彙表」分區的最上面**（GLOS G1），既有的單一頻道清單（UI-3b）保留不動。單筆與批次都走 `POST /api/term-candidates/decide`（同一條錯誤處理路徑）；每一列的「加到哪裡」預設是這個頻道，批次接受時各列用自己的選擇。**待決（API 與規格不一致）**：GLOS-R5 說來源影音永久刪除時 `item` 是 `null`，但 OpenAPI 的 `TermCandidateReview.item` 不是 nullable；前端照 null 處理（顯示「來源影音已刪除」）。（後端補洞切片已把 schema 改成 nullable。）
9. **彙整放在「通知」分區**（DIG 介面）：時區預設為瀏覽器的時區；端點只列出勾了 `digest` 事件的 notifier（編輯時已選但取消勾選事件的端點也列出，方便移除）；沒有這樣的端點時「新增彙整」停用並說明。預覽把伺服器組好的文字原樣放在 `<pre>`。
10. **系統告警只顯示目前成立的告警**：`GET /api/system` 沒有已解除的告警或歷史，「恢復狀態」以「目前沒有告警」與說明（解除時會送出解除通知）表示。持續時間以讀到資料的時間計算，用 `Intl` 的單位格式（分鐘／小時／天），不另加字串。沒有放「立即備份」（`/api/backup` 是下載備份檔，不在 brief 範圍）。
11. **摘要與「有更好的字幕來源」放在標題資訊與時間帶之間**；摘要是 LLM 輸出，一律當純文字（保留換行），帶 `summary.language`。「改用更好的字幕重跑」打開既有的重新處理對話框並帶 `from: transcript`（handoff 的 SRC-10 說明），金額由對話框照 UI-2 的方式處理（10.24 第 2 點已改成顯示 `better_source.estimate_usd`）；提示中的預估為 null 時寫「無法預估費用」，不顯示 $0.00。沒有 SSE 事件告知 `better_source` 出現，詳情在步驟狀態改變或重新開啟時才會更新。
12. **術語的拒絕（單筆與多選批次）不跳確認框**：和 UI-3b 的單筆拒絕一致，GLOS 的 `@ui @manual` 場景（「選取其餘兩個並一起拒絕」）也沒有確認步驟；拒絕只改候選的狀態，不刪除任何詞彙表內容（被拒絕的詞之後仍可能再被提出）。代價是一次最多 100 項、UI 上不能撤回；需要的話之後加 toast 的「復原」（API 要能把候選改回 pending）。
13. **匯出 bundle 用 `<a download>`**：沿用 UI-4 決定 10（CSV 匯出）的做法；出錯時瀏覽器會下載到 JSON 錯誤。影音詳情只會顯示不在垃圾桶中的影音，所以 404 `in_trash` 不會從這裡發生；bundle 只含字幕、筆記與選中的畫面，大小通常在幾十 MiB 以內（BND N4），不另做進度顯示。
14. **跳轉後的字幕定位**：影音詳情的字幕列表在掛載時就跟隨 `?t=` 的目前句捲動（UI-2 的行為），測試確認 `?t=2` 時目前句是第 2 句。
15. **共用檔案只增不改**：`router.tsx`（`/search`）、`queryKeys.ts`（`search`、`termCandidatesAll`、`termReview`、`digests`）、locale JSON（新增 key；移除不再使用的 `settings.notify.notYetEmitted`）、`SettingsPage.tsx` 沒有改；`GlossarySection`、`SystemSection`、`NotificationsSection` 各只加一個 lazy 掛載點。步驟動作的對照表（`actions.ts`）加了六個後端字串，`ActionKind` 的 `rerun` 多了選填的 `from`，另加 `continue`、`cancel`。新的樣式在 `src/styles/ui5.css`（由 lazy 模組載入），媒體庫的兩個小樣式加在 `library.css`。

### 10.16 UI-6：Hub UI 與 Client 的分享頁面（M5-S9，2026-11-24）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| Hub UI 的獨立 Vite 專案（React 19、TanStack Router／Query、i18next 三語、vitest＋axe、token 對比測試、i18n 字典檢查、bundle 預算、OpenAPI 型別），`go:embed` 由 `notesteme-hub` 提供；CSP、`no-cache`、SPA fallback；`/api`、`/auth`、`/mcp`、`/healthz`、`/readyz` 交給 API | 完成 | `web/hub`、`web/hub/embed.go`、`internal/hub/ui.go`、`internal/webui`（`NewWithOptions`） |
| 登入頁（依序列出已啟用的登入方式，HACC-R1）、登入前的頁面在登入後回來 | 完成 | `web/hub/src/pages/LoginPage.tsx` |
| 首頁的瀏覽與篩選（平台、頻道、影片、語言、種類、變體、三個模型、排除未記錄的模型、排序；在 URL；cursor 分頁；422 的欄位錯誤）、結果的分數、授權、上傳者與「模型未經記錄」標示（HREP-R16） | 完成 | `src/pages/browse` |
| 影片頁（依種類、變體、語言分組，HREP-R17）、兩個字幕版本並排比較（`web/shared` 的 StatusBand 與 DiffText） | 完成 | `src/pages/video` |
| 版本頁：來源紀錄、衍生關係（「以 @alice 的原始字幕重新生成」）、下載、內容預覽（字幕、筆記用 `web/shared` 的 NoteMarkdown、章節）、投票、檢舉、下架申請的連結、版主的隱藏、「在你的 Client 重新生成」的版本 ID（HREP-R6、R13～R15、R17、R18） | 完成 | `src/pages/version` |
| 下架申請表單與狀態查詢（不需要登入，HACC-R15） | 完成 | `src/pages/takedown` |
| 帳號頁：登入方式的連結與移除（`reauth_required`、`last_identity`）、Hub token 的建立（只顯示一次）與撤銷、我的分享（移除原因、撤回） | 完成 | `src/pages/account` |
| 管理頁：檢舉（駁回、移除、狀態篩選）、下架申請（移除、駁回、聯絡 email）、使用者（指派與移除群組、停用與恢復）、稽核紀錄 | 完成 | `src/pages/admin` |
| Client：影音詳情的「分享到 Hub」對話框（產出、授權、可見度、畫面、聲明、預覽會送出的欄位、成功後連到 Hub 的版本頁、`hub_not_configured` 的「設定 Hub」）、已分享清單、`hub` 字幕來源的標示 | 完成（lazy） | `web/client/src/pages/hub/{HubShareDialog,HubShares}.tsx`、`src/pages/item/ItemPage.tsx` |
| Client：設定「Hub」分區（URL 唯讀、token 的設定與移除、測試連線、ASR 前查詢的開關與說明確認、用 Hub 的版本重新生成） | 完成（lazy） | `web/client/src/pages/hub/HubSection.tsx`、`src/pages/SettingsPage.tsx` |
| CI：`web.yml` 的 `hub` job、goreleaser 先建 `web/hub`、release-check 確認 `notesteme-hub` 內嵌真正的 UI、Dockerfile 的 `web-hub` stage | 完成（只改設定檔，沒有在 CI 上跑過） | `.github/workflows`、`.goreleaser.yaml`、`deploy/docker/Dockerfile` |
| 真實瀏覽器的視覺、鍵盤與螢幕閱讀器驗收（`@ui @manual`：HACC、HREP、HSHR） | owner 手動驗收 | — |

驗證：Hub UI vitest 6 個檔案 60 個測試（每頁 axe，`src/test/routes.a11y.test.tsx` 13 條路徑）、i18n 三語各 335 個 key、初始 JS 163.0KB gzip；Client vitest 43 個檔案 424 個測試、i18n 三語各 1591 個 key、初始 JS 274.0KB gzip（UI-5 之後 271.2KB，增加的是三語字串；分享對話框與 Hub 分區都在 lazy chunk）。後端只改了 Hub 的靜態檔案服務（`internal/hub/ui.go`、`internal/webui`），API 與兩份 OpenAPI 快照不變。

### 10.17 UI-6 的決定與待決問題

（2026-11-24，依 /goal 採 advisor 建議，待 owner 追認）

1. **Hub UI 是獨立的 Vite 專案 `web/hub`**，不是 Client 的第二個 entry，也沒有改成 npm workspace。理由：Hub 是獨立部署的 binary（ADR-0030），UI 的 CSP、bundle 預算、相依套件的升級節奏與 Client 無關；workspace 要改 Client 的 lockfile、CI 與 Dockerfile 的建置順序，也會和平行的切片衝突。代價：相依套件安裝兩份、幾個基礎元件（Button、Dialog、TextField、SelectField、ErrorCallout、EmptyState、Spinner、Toast）與 API client 的寫法是從 Client 複製的。之後若要收斂，把這些移到 `web/shared`（需要 i18n 由呼叫端注入）。
2. **只把筆記的 Markdown 解析與渲染搬到 `web/shared/src/notes`**（Hub 的筆記預覽要用同一份「不允許原始 HTML」的實作，HREP-R18）；Client 的 `src/notes/{markdown.ts,NoteMarkdown.tsx}` 改成轉接檔，以 `@shared/notes/…` 的檔案路徑匯入（經過 `@shared` 的 index 會被打包進 Client 的初始 chunk，多 2KB）。Client 與 Hub 的 `tsconfig.json` 都加了 `@shared/*`。
3. **Hub 的靜態檔案服務**：`internal/hub/ui.go` 在 API 之前分派（`/api`、`/auth`、`/mcp` 與其下、`/healthz`、`/readyz` 交給 API，其他交給 UI；同 Client 不在 mux 上註冊 `/` catch-all）。`internal/webui` 加了 `NewWithOptions`（CSP 與 placeholder 可以覆寫，`New` 的行為不變）。Hub 的 CSP 比 Client 嚴：`img-src 'self'`、`media-src 'none'`、`frame-src 'none'`（Hub 不嵌入播放器、不載入外部縮圖，HREP-R12）。驗收 harness 透過 `Server.Handler()` 用到同一個分派，`@M5` 場景不受影響。
4. **登入狀態**：以 `GET /api/v1/me` 為準（401 是未登入，不導頁），所以 `site.visibility: public` 時未登入也能瀏覽；其他 API 回 401 `unauthorized` 時導到 `/login?redirect=`。OAuth callback 一律轉到 `/`（HACC A11，不做 open redirect），登入前的頁面存在 sessionStorage，登入回到首頁後再導過去（只接受站內路徑）。
5. **待決（HACC A11）**：OAuth callback 的錯誤（`oauth_state_invalid`、`oauth_denied`、`oauth_provider_error`、`account_suspended`、連結時的 `identity_in_use`）仍回 JSON，瀏覽器會直接看到 JSON。建議 Hub 對瀏覽器的 callback 改成轉到 `/login?error=<code>`（UI 再顯示訊息），但這會改變 HACC-R3 等場景檢查的狀態碼，需要 owner 決定；這個切片沒有改。
6. **首頁的「搜尋」只有 metadata 篩選**（HREP 不做全文搜尋）：篩選存在 URL，按「套用篩選」才查詢；伺服器的 422 `errors[].path`（`query.<參數>`）顯示在對應欄位旁。
7. **並排比較用 `GET /versions/:id/download?format=cues-json`**：`/content` 要 `regenerate`，一般成員（`members`）沒有；`download` 的回應雖然有 `Content-Disposition: attachment`，`fetch` 仍可讀取。只比較字幕；勾選兩個之後才寫進 URL（`?compare=a,b`，可以分享）。時間帶是 `StatusBand` 的完整版（兩條帶子是兩個版本有字幕的時間範圍），點一句或移動播放頭時兩邊一起跳，下方用 `DiffText` 顯示這個時間點兩句的差異。沒有 `download` 權限時不提供比較與預覽，只顯示說明。
8. **待決（API）**：版本沒有「我投的票」，按鈕的按下狀態只反映這個頁面上剛投的票，重新整理後不保留；建議 `GET /api/v1/versions/:id` 加 `my_vote`。
9. **隱藏沒有對應的「取消隱藏」**（HREP R10 的待決）：版本頁的隱藏確認框寫明「要恢復時需等新的檢舉被駁回」，不另加入口。
10. **在 Client 重新生成**：版本頁對 `source`／`normalized` 的字幕顯示版本 ID 與「複製」，說明貼到 Client 的「設定 → Hub」。Client 的 Hub 分區接受版本 ID 或 Hub 版本頁的網址（只取 `/versions/<id>`）。
11. **使用者管理的群組名稱是輸入框**（附 `contributors`、`moderators` 的建議）：API 沒有列出設定檔群組的路由；`admins`（403 `admin_by_config`）與 `members` 不提供移除按鈕，自己的帳號不提供停用。**待決**：需要的話 API 加「群組清單」。
12. **錯誤訊息的語言**：UI 對常見的 code（`errors.<code>`，例如 `own_version`、`already_reported`、`last_identity`）用自己的三語字典，其他顯示伺服器的訊息。~~**待決**：Hub 是否依 `Accept-Language` 產生訊息~~：（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）Hub 的 API 與 Client 一樣依 `Accept-Language` 選擇頂層 `message` 的語言（AUTH-R23、[AUTH 待決問題 A29](../specs/AUTH-access.md#待決問題)），Hub UI 的 API client 已送這個標頭；欄位錯誤（`errors[].message`）照 AUTH-R23 不隨語言改變，仍是繁中。
13. **Client 的「分享到 Hub」**：可選的產出由步驟狀態推測（API 沒有「這部影音有哪些產出」的清單），預設是「全部」（不送 `artifacts`，伺服器決定，HSHR-R5）；改成「只分享勾選的」時才送清單，不存在的產出由伺服器回 422 `artifact_not_found`。授權沒有預設值（HSHR-R3 要求明確選擇）。「預覽會送出的欄位」列出影音的欄位，產出的內容與來源紀錄只用文字說明。**待決**：要逐欄預覽來源紀錄，需要「試做 bundle」的 API。本機檔案不顯示按鈕。
14. ~~**待決（API）**：`GET /api/items/:id` 沒有 `hub_origin`（上傳者），只顯示「來自 Hub 的原始字幕」~~：HSHR S23 加了 `hub_origin`，影音詳情已顯示「來自 Hub：@alice 的原始字幕」與 Hub 版本頁的連結（見 10.23）。
15. **已分享清單**連到 Hub 的「帳號」頁（Hub 沒有單一分享的頁面）；撤回只在 Hub 進行（HSHR S12）。`hub_url` 不是 https 時不產生連結。
16. **設定「Hub」分區**加在「系統」之後（`SETTINGS_SECTIONS` 只加一項），lazy 載入。ASR 前查詢的說明一律顯示，開啟前要勾「我了解」，送出 `acknowledge: <disclosure_version>`。
17. **commit 的切法**：Hub UI 的頁面共用 router、字典與樣式，拆成每頁一個 commit 時中間的 commit 無法單獨建置，所以 Hub UI 是一個 commit；Go 端、`web/shared` 的搬移、CI 與 Client 各自一個。


### 10.18 UI-7：總覽、媒體庫的批次操作、已讀狀態、垃圾桶、快捷鍵（2026-11-24）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 總覽 `/`（lazy，取代導到媒體庫）：現在（最多 3 部，步驟與任務進度、精簡版時間帶、「還有 N 部」連到佇列）、需要你處理（沒有項目時整個區塊隱藏，每項有直接處理的按鈕與「查看」）、提醒（`terms_pending` 去審核、`prices_stale` 到成本頁）、今天（依時間由新到舊）、近期完成、本月花費與預算、磁碟用量；空媒體庫的空狀態；SSE 節流重讀與每分鐘重讀；導覽第一項「總覽」，標誌連到 `/` | 完成 | `src/pages/overview` |
| 媒體庫的多選：每列的勾選框（可及名稱含標題，Shift 點擊選一段）、「選取已載入的 N 部」、「選取符合條件的全部 N 部」（最多 500 部）、換篩選時清除選取 | 完成 | `src/pages/LibraryPage.tsx`、`src/pages/library/LibraryRow.tsx` |
| 批次操作列（lazy）：重新處理（選起始步驟）、改用其他處理方案（選方案與起始步驟）、匯出 bundle、刪除先 `dry_run`，確認框顯示數量、預估費用、無法預估的任務數、預算剩餘與 `exceeds` 警告、刪除的合計與「同時刪除未修改過的輸出檔（N 個）」、不能處理的影音與原因；分批執行、進度、停止、逐項結果（成功／失敗／cancelled 與原因）、bundle 的下載連結；標為已讀／未讀直接執行並可復原 | 完成 | `src/pages/library/{BulkBar.tsx,bulk.ts}` |
| 「等你決定」的檢視：有選取時批次操作列多一個「繼續處理」（只送勾選的，確認框顯示數量與預估費用）；沒有選取時保留 UI-5 的「繼續處理已載入的 N 部」 | 完成（列表仍是近似篩選，見 10.19 第 9 點） | `src/pages/library/BulkBar.tsx` |
| 已讀狀態（LIB-R19）：列上的「未讀」標示（圓點加文字）、篩選（URL 的 `read_state`）、影音詳情的「標為已讀／未讀」 | 完成 | `src/pages/library`、`src/pages/item/ReadStateButton.tsx` |
| 垃圾桶 `/trash`（lazy）：刪除時間、幾天後永久刪除、還原（不確認）、永久刪除與清空（先確認）；媒體庫搜尋欄下方的入口 | 完成 | `src/pages/trash` |
| `G` 然後 `L`／`Q`／`S`、`?` 快捷鍵說明、影音詳情的 `1`–`4` | 完成 | `src/shell`、`src/pages/item/ItemPage.tsx` |
| 匯入 409 連到既有影音、影音詳情的「從 bundle 匯入」、術語審核 `item` 的型別、「等你決定」改用 `blocked=` 篩選 | 未做：後端補洞切片在交付時還沒有合併到 master（見 10.19 第 9 點）。（UI-8 已做，見 10.20、10.21） | — |
| 指令面板、影音詳情的 `Space`／`←`／`→`／`[`／`]`、依頻道分組、「格」檢視、儲存檢視 | 未做：之後的切片。（UI-8 已做指令面板、播放快捷鍵與「格」檢視；依頻道分組已在收尾 D1 完成（10.22）；儲存檢視已在 2026-11-25 完成（10.28）） | — |
| 真實瀏覽器的視覺、鍵盤與螢幕閱讀器驗收（`@ui @manual`：LIB-08、LIB-09、DIG 的「從媒體庫挑選暫停的影音」） | owner 手動驗收 | — |

驗證：vitest 46 個檔案 444 個測試（總覽、垃圾桶、批次對話框、快捷鍵說明都有 axe；`a11yRoutes` 加 `/`、`/trash`）、i18n 三語各 1695 個 key、初始 JS 281.5KB gzip（UI-6 之後 274.0KB）。**沒有改後端**（OpenAPI 與 `schema.d.ts` 不變）。

### 10.19 UI-7 的決定與待決問題

（2026-11-24，依 /goal 採 advisor 建議，待 owner 追認）

1. **總覽取代 `/` 的導頁**：`/` 是 lazy 的總覽頁，導覽加「總覽」為第一項（工作組）。伺服器登入後的 `next` 預設是 `/`，所以登入後落在總覽；`safeRedirect` 的備用值仍是 `/library`（只在 `next` 不安全時用到）。手機的底部分頁列仍沿用左側導覽的項目（README §8 的「總覽、媒體庫、新增、佇列、更多」版面沒有另外做）。（UI-8 已做，見 10.21 第 6 點。）
2. **總覽的時區**帶瀏覽器的 IANA 時區（L-M8）；伺服器回 422（不認識的時區）時不帶 `tz` 再讀一次，改用預算時區。
3. **總覽的更新**：`stage.status`、`item.*` 事件以 1 秒節流讓總覽失效，重新連上時也是；`today`、`month`、`disk` 有些變化沒有事件（例如預算、磁碟），另外每分鐘重讀。
4. **「需要你處理」的按鈕**：`actions` 是後端的繁中文字。成本的「調整預算」（到設定的預算分區）與「查看成本」在總覽對應；其他沿用影音詳情的對照表（`item/actions.ts`）：重跑類直接 `POST /rerun`（從那個步驟或對照表指定的步驟），「繼續處理」送 `/api/items/continue`，設定類打開對應分區；取消、改用 API、更新 yt-dlp 等需要更多說明的動作改為打開影音詳情的步驟分頁。每項另有「查看」。只列 API 回傳的最多 50 項，超過時提示到媒體庫。
5. **總覽的「今天」**：**待決（API）**：`OverviewEvent` 只有 `{at, type, item, title}`，`stage.status` 沒有步驟與狀態，`items.batch` 沒有動作與數量，所以只能寫「「…」的步驟有新狀態」「執行了一次批次操作」。建議 API 加 `stage`、`status`（與 `items.batch` 的 `action`、`succeeded`、`failed`）。事件的影音只有代號（不是 ID），「今天」的列不連到影音詳情。不認識的類型顯示類型名稱與標題。
6. **空狀態**：各區塊都沒有東西時再讀 `GET /api/items?limit=1`，總數是 0 才顯示媒體庫的空狀態（只有等待中的影音時各區塊也是空的，不能當成空媒體庫）。「現在」沒有影音時顯示「目前沒有正在處理的影音。」而不隱藏（pages.md 只要求「需要你處理」隱藏）。
7. **批次的執行方式**：`dry_run` 一次送全部選取（≤500）；實際執行分批（刪除每批 10 部，其他 50 部），以便顯示進度與「停止（目前這批完成後）」，沒有送出的影音標成 `cancelled`。不在請求中途 abort：中途斷線時伺服器會把剩下的標成 cancelled（L-M15），但瀏覽器拿不到逐項結果。代價是每批各寫一筆 `items.batch` 事件，`dry_run` 與實際執行之間的資料可能已經改變（以實際執行的逐項結果為準）。實際執行只送 `dry_run` 中 `ok: true` 的影音；不能處理的影音在確認框列出原因。
8. **確認方式依動作**：重新處理、改用處理方案、匯出 bundle、刪除、繼續處理都先 `dry_run` 再確認（LIB-R23）；`budget.exceeds` 只顯示警告、不擋確認（LIB-R17：超過預算的步驟是 `budget_blocked`，回應仍是 `ok: true`）；`unknown_estimates > 0` 時寫「另有 N 個任務無法預估費用」。**偏離 LIB-R23 的字面**：標為已讀／未讀可以復原，依 README §3.5 不跳確認框，直接執行並在 toast 提供「復原」（送相反的動作）。匯出 bundle 依 L-M11 在結果中列出每部的下載連結（瀏覽器會擋連續的程式化下載），只接受 `/api/` 開頭的路徑。刪除的結果另提醒可以從垃圾桶還原。
9. **後端補洞切片（`blocked=` 篩選、匯入 409 的 `item_id`、`imported_from`、`TermCandidateReview.item` nullable）在交付時還沒有合併到 master**：「等你決定」維持 UI-5 的近似篩選（10.15 第 4 點）與「繼續處理已載入的 N 部」，另外可以逐列勾選後「繼續處理」（DIG 的 `@ui @manual` 場景）；匯入 409、「從 bundle 匯入」、術語審核維持 UI-5 的行為（10.15 第 7、8 點）。後端合併後，`toApiQuery` 是唯一要改的地方（`blocked` 換成 API 的篩選）。（UI-8 已處理，見 10.20、10.21。）
10. **「繼續處理」的預估**：`/api/items/continue` 沒有 `dry_run`，確認框用 `POST /api/items/batch {action: rerun, from: segment, dry_run: true}` 的 `estimated_usd` 當近似值（DIG-R6 的下一步是 segment），文字標明「以從分段重新處理估算」。送出時送全部勾選的影音，由伺服器略過不是等你決定的（`not_awaiting_user`，結果列出原因）。**待決**：建議 `/api/items/continue` 加 `dry_run`。
11. **選取的範圍**：選取記在當下的篩選條件上，換篩選（含標題搜尋）時清除，避免畫面外、條件外的影音被一起處理；執行完後列表重新載入，關閉結果對話框時才清除選取（結果持續顯示）。「選取符合條件的全部」用同一組條件分頁讀出 ID（每頁 200），是當下的快照；符合的超過 500 部時不提供，改提示上限。載入超過 500 列後全選、或 Shift 範圍選取超過 500 部時，走 `dry_run` 的動作停用並提示上限，標為已讀／未讀（分批送）仍可用。
12. **已讀狀態的顯示**：每部影音預設是未讀（LIB-R19），列上「未讀」以圓點加文字放在標題下的資訊列，不放進標題連結（連結的名稱維持標題）。打開詳情不會自動標為已讀；詳情頁的按鈕用批次 API 送單一影音（沒有單一影音的已讀路由）。
13. **垃圾桶是獨立的 lazy route `/trash`**，入口是媒體庫搜尋欄下方的「垃圾桶」連結，**偏離 pages.md** 的「檢視切換中的『垃圾桶（N）』」：媒體庫沒有檢視切換，而且顯示 N 要在每次打開媒體庫時多讀一次 `GET /api/trash`（沒有分頁，會列出全部）。剩餘天數以 `purge_at` 無條件進位；空狀態寫「預設 30 天」（保留天數在設定檔，API 沒有提供）。
14. **快捷鍵**：`G` 之後 1.5 秒內按 `L`／`Q`／`S`；`?` 打開的說明只列出已經做好的快捷鍵（`Ctrl K`、影音詳情的播放控制還沒做，不列；UI-8 已做並加進說明，見 10.21 第 4、5 點）。影音詳情的 `1`–`4` 依 README §3.6 是字幕、畫面、筆記、紀錄。焦點在輸入框或有對話框時不作用。
15. **bundle 預算**：所有新頁面、批次操作列、快捷鍵說明都是 lazy；主 chunk 只多了選取狀態、勾選框、已讀篩選、快捷鍵的處理與三語字串。總覽 lazy chunk 引用主 chunk 的模組（`useItemDetail`、`stageView`、`@shared` 的時間帶、`AddContext`）使 Rollup 多切出幾個小 chunk，初始 JS 也算進去。沒有調整預算。
16. **共用檔案只增不改**：`router.tsx`（`/` 改成總覽、加 `/trash`）、`queryKeys.ts`（`overviewAll`、`overview`）、locale JSON（只新增 key）、`LibraryPage.tsx`（選取狀態、批次操作列與垃圾桶入口）、`LibraryRow.tsx`（選填的勾選框與未讀標示）、`filters.ts`／`FilterBar.tsx`（`read_state`）、`AppShell.tsx`（導覽項目與快捷鍵）。`router.test.tsx` 的「`/` 導到媒體庫」與 `LoginPage.test.tsx` 的兩個登入後落點依新行為修改。新的樣式在 `src/styles/ui7.css`（由 lazy 模組載入），列的勾選框與未讀標示加在 `library.css`。

### 10.20 UI-8：後端補洞的欄位、指令面板、播放快捷鍵、底部分頁列、「格」檢視（2026-11-24）

| 範圍 | 狀態 | 位置 |
|---|---|---|
| 媒體庫的 `?blocked=<原因>` 直接送 `GET /api/items` 的 `blocked`（格式 `^[a-z_]{1,64}$`，取代 UI-5 的近似條件）；「等你決定」改為逐列勾選（勾選後也可以「選取符合條件的全部」，最多 500 部）再由批次操作列「繼續處理」；其他原因顯示通用的條件標籤 | 完成 | `src/pages/library/{filters.ts,FilterBar.tsx}`、`src/pages/LibraryPage.tsx` |
| bundle 匯入的 409：`bundle_item_exists` 連到既有影音（`item_id`）並保留「一鍵勾選加成新版本」；`bundle_item_in_trash` 提示在垃圾桶並連到 `/trash` | 完成 | `src/pages/settings/BundleImport.tsx` |
| 影音詳情的「從 bundle 匯入」：來源實例、Notesteme 版本、匯入時間（純文字；實例 ID 是空字串時寫「不明」；`null` 時不顯示） | 完成 | `src/pages/item/ItemPage.tsx` |
| AUTH `--insecure-no-auth` 的頂部警告橫幅 | 已確認與後端補洞切片一致（`InsecureBanner` 與測試），沒有重做 | `src/shell/AppShell.tsx` |
| 指令面板（README §3.1）：`Ctrl K`／`⌘ K`（lazy）；影音標題搜尋與「在字幕內容中搜尋」、所有頁面、動作（新增、暫停佇列或繼續處理、更新 yt-dlp）；combobox＋listbox，↑／↓／Enter | 完成 | `src/shell/CommandPalette.tsx` |
| 影音詳情的 `Space`（播放或暫停）、`←`／`→`（前後 5 秒）、`[`／`]`（上一個或下一個章節）；`?` 的說明加上這些與 `Ctrl K` | 完成（Bilibili 不接 `Space` 與方向鍵，見 10.21 第 5 點） | `src/pages/item/{ItemPage.tsx,Player.tsx,playKeys.ts}`、`src/shell/ShortcutsDialog.tsx` |
| 767px 以下的底部分頁列（README §8）：總覽、媒體庫、新增、佇列、更多（對話框：其餘頁面、偏好、登出） | 完成 | `src/shell/{TabBar.tsx,AppShell.tsx}` |
| 媒體庫的「列｜格」切換與「格」檢視（pages.md §3） | 完成（lazy，沒有多選，見 10.21 第 7 點） | `src/pages/library/LibraryGrid.tsx` |
| 媒體庫依頻道分組 | 完成（收尾 D1，見 10.22） | `src/pages/library/groups.ts`、`src/pages/LibraryPage.tsx` |
| 儲存檢視 | ~~未做：LIB 寫明不在 M4，也沒有 `/api/views`~~ 已做（2026-11-25，LIB-R26～R28，見 10.29） | `src/pages/library/SavedViews.tsx` |
| 總覽「今天」的事件缺步驟、狀態與影音 ID | 未做（不改後端）：維持 UI-7 的近似呈現，仍是 10.19 第 5 點的待決 | — |
| 真實瀏覽器的視覺、鍵盤與螢幕閱讀器驗收（`@ui @manual`：BND「匯入的筆記不含 raw HTML」與「從 bundle 匯入」、DIG「從媒體庫挑選暫停的影音」） | owner 手動驗收 | — |

驗證：vitest 51 個檔案 466 個測試（指令面板、底部分頁列與「更多」、格檢視、從 bundle 匯入、等你決定的檢視都有 axe）、i18n 三語各 1714 個 key、初始 JS 283.3KB gzip（UI-8 之前 282.1KB；指令面板與格檢視在 lazy chunk，增加的是分頁列、快捷鍵的處理與三語字串）。**沒有改後端**（OpenAPI 與 `schema.d.ts` 不變）。

### 10.21 UI-8 的決定與待決問題

（2026-11-24，依 /goal 採 advisor 建議，待 owner 追認）

1. **`blocked` 篩選**：網址接受任何符合 API 格式的原因（`^[a-z_]{1,64}$`），原樣送 API。只有 `awaiting_user` 有切換按鈕、提示與批次操作列的「繼續處理」；其他原因（例如佇列或外部連結帶進來的 `budget_blocked`）的條件標籤直接顯示原因代碼（UI 沒有原因的翻譯表）。**移除 UI-5 的「繼續處理已載入的 N 部」**：brief 要求改成逐列勾選，現在的流程是勾選 →（需要時在批次操作列「選取符合條件的全部」，沿用 UI-7 的 500 部上限；這個按鈕在批次操作列裡，要先勾選至少一列才會出現，提示文字也這樣寫）→ 批次操作列「繼續處理」→ 確認框顯示數量與預估費用（DIG 的 `@ui @manual` 場景）。預估仍借用 `rerun from=segment` 的 `dry_run`（10.19 第 10 點，`/api/items/continue` 沒有 `dry_run`，仍待決）。
2. **匯入 409**：`bundle_item_exists` 的訊息與「一鍵勾選」不變，下方另放「打開既有的影音」連結（`item_id` 是非空字串才顯示；`ErrorCallout` 的動作只能放按鈕）。`bundle_item_in_trash` 用前端的文案（「先還原或永久刪除，再匯入」）與「前往垃圾桶」，不提供「加成新版本」（伺服器對垃圾桶中的影音不接受）。
3. **「從 bundle 匯入」放在標題下的資訊列**（`<dl>`），文字是「實例 <ID>（Notesteme <版本>），<時間> 匯入」；`bundle_sha256` 不顯示（太長，API 有）。manifest 的字串不可信，一律是 React 的文字節點；測試確認 `<img onerror>` 不會變成元素。
4. **指令面板**：`Ctrl K` 開啟，macOS 只認 `⌘ K`（Mac 上的 `Ctrl K` 是文字輸入框與 CodeMirror 的「刪到行尾」，不攔；`?` 的說明在 Mac 顯示 `⌘ K`）。焦點在輸入框時也能開；已有對話框、或按鍵已被其他元件處理（`defaultPrevented`）時不作用。影音搜尋沿用 `ItemPicker` 的 query key 與查詢（同一個 key 同一種資料，最多顯示 6 部），輸入延遲 200ms；「在字幕內容中搜尋「…」」導到 `/search?q=`，不在面板裡重做結果列表。「暫停佇列／繼續處理」依 `GET /api/queue` 的 `paused` 只出現一個，讀取失敗（例如佇列沒有啟用的 501）時不出現。動作不另外確認（佇列頁與設定頁的同一個按鈕也不確認），結果用 toast。面板的 `<li role="presentation">` 包分組（`role="group"` 加標題），axe 無違規。
5. **播放快捷鍵**：焦點在按鈕、連結、輸入框、分頁、時間帶的 slider、字幕句等有自己用途的元素上時不接手（`playKeys.ts` 的清單），有對話框時也不作用；播放器不能控制時不 `preventDefault`（不擋 `Space` 捲動）。`←`／`→` 只移動位置、不改變播放或暫停。YouTube 要等播放器回應 postMessage 之後才有作用（降級成重新載入時不作用），播放狀態取自 `infoDelivery` 的 `playerState`。**Bilibili 不接 `Space` 與方向鍵**：嵌入播放器沒有控制介面，每次跳轉都要重新載入 iframe，連按會很糟。`[`／`]` 用 `GET /api/items/{id}` 的 `chapters`（`HH:MM:SS.mmm`），離目前章節開頭超過 2 秒時 `[` 先回到開頭；跳章節和點時間帶一樣會開始播放；沒有章節時不作用。
6. **底部分頁列只在 767px 以下渲染**（`matchMedia`），那時側邊導覽不渲染，避免兩組相同的連結同時出現在無障礙樹中（jsdom 沒有 `matchMedia`，測試另外模擬）。「新增」在中間；「更多」是對話框，列出其餘頁面（依工作、調整、系統分組）、偏好（主題、語言）與登出，點頁面後關閉。README §8 的其他手機版面（媒體庫的時間帶移到標題下方、播放器固定在頂部）不在這次範圍。
7. **「格」檢視**：網址的 `view=grid`（可以加書籤），不是篩選條件：不送 API、不影響選取與「清除篩選」（清除時保留）。只用列表已載入的資料（每格是縮圖、標題、長度、發布日，不像列檢視每列再讀 detail，所以沒有時間帶與狀態）、不虛擬化（一頁 100 部加「載入更多」）。**格檢視沒有多選與批次操作**：要選取時切回列檢視。縮圖只有 YouTube（由影片 ID 推得），其他平台是占位（API 沒有縮圖網址）。
8. ~~**依頻道分組沒有做（待決，API）**：pages.md §3 寫「預設依頻道分組，也可以改成依發布日或依狀態分組」，但 `GET /api/items` 只依建立時間分頁、沒有排序參數，前端只能把相鄰的同頻道列放在一起（同一個頻道會散在很多組），而且列表只有 `channel_id`。建議 API 加 `sort=channel|published|status`（或分組的計數）與頻道名稱，再做分組。**儲存檢視**不在 M4（LIB），沒有做。~~ 收尾 D1 已做（見 10.22）。
9. **總覽「今天」**：沒有改後端，維持 UI-7 的近似呈現；10.19 第 5 點的待決（`stage`、`status`、批次的 `action` 與數量、影音 ID）仍有效。
10. **bundle 預算**：指令面板與格檢視是 lazy（樣式在 `src/styles/ui8.css`，由 lazy 模組載入）；主 chunk 只多了分頁列、`Ctrl K` 與播放鍵的處理、三語字串，拿掉 `ContinueBar` 抵掉一些。沒有調整預算，也沒有拆分 locale。
11. **共用檔案只增不改**：`router.tsx`、`queryKeys.ts`、`client.ts` 沒有改；locale JSON 新增 key，並移除不再使用的 `library.awaiting.{continueAll,confirmTitle,confirmBody,done}`、改寫 `library.awaiting.hint`；`LibraryPage.tsx` 加「列｜格」切換、格檢視與等你決定的提示（取代 `ContinueBar`）；`AppShell.tsx` 把導覽分組抽成 `NavGroups`（側邊導覽與「更多」共用）並加 `Ctrl K` 與分頁列；`base.css` 的手機版導覽改成 `.tabbar`，`library.css` 移除不再用到的手機版 `.nav__add` 規則並加 `.library__view`。


### 10.22 收尾 D1：佇列的重試／取消、媒體庫的分組（2026-11-24）

（依 /goal 採 advisor 建議，待 owner 追認；後端的決定見 PIPE 規格與 LIB 規格的待決問題）

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 佇列：每個任務的「取消…」（`POST /api/tasks/{id}/cancel`，只停這個任務所屬的步驟）與影音層級的「停止處理…」並存，同一個確認對話框 | 完成 | `src/pages/QueuePage.tsx` |
| 佇列：「失敗與停住」清單（`GET /api/queue` 的 `failed`）：每列重試（`POST /api/tasks/{id}/retry`）、超過一列時「全部重試」 | 完成 | `src/pages/queue/FailedTasks.tsx` |
| 媒體庫：預設依頻道分組，可以切換成依發布日、依狀態或不分組；每組第一列上方顯示組名 | 完成 | `src/pages/library/groups.ts`、`src/pages/LibraryPage.tsx` |

1. **重試與取消的單位是步驟**：一個 LLM 步驟有多個任務（plan、chunk、assemble），取消或重試其中一個就是整個步驟，對話框寫明「其他步驟不動」，佇列頁上方的說明區分「取消」與「停止處理」。409 的 `task_not_retryable`、`task_not_cancellable` 有三語字典（`errors.task_not_*`），其他錯誤照 `describeError`，都用 toast。
2. **「全部重試」依序送出**：同時送出上百個請求沒有好處；一個失敗不影響其他，結束後的 toast 寫成功的數量與最後一個錯誤。按鈕不另外確認（重試不會付兩次費：LLM 的 chunk 快取照常重用）。
3. **被取消的步驟也列在「失敗與停住」**，標籤是「已取消」，重試就會接著處理（後端把之後被取消的步驟一起改回等待）。
4. **佇列頁改成 lazy route**：這次加的對話框與清單只在佇列頁用到。
5. **分組的網址參數**是 `group`（`published`、`status`、`none`；省略時是預設的 `channel`，不合法的值丟掉），不是篩選條件：「清除篩選」時保留，切回預設時從網址移除。送 API 的 `group_by` 跟著它，不分組時省略；換分組會換 query key，從第一頁重讀（游標不能跨分組方式使用）。
6. **組名**：頻道用 API 的 `channel_name`，沒有名稱時用頻道 ID，沒有頻道寫「沒有頻道」；發布日依當地時區的日期，相鄰的同一天合併成一組，沒有發布時間寫「沒有發布日期」；狀態用 API 的 `group`（有步驟失敗、需要你處理、處理中、其他）。組名是列表中的 `<h2>`（在該組第一列的 `listitem` 裡，虛擬列表依實際高度量測），「格」檢視只照分組的順序，不顯示組名。
7. **bundle 預算**：媒體庫改成 lazy route（和佇列頁一樣），分組只多了很小的 `groups.ts` 與字串；初始 JS 由 281.6KB 降到 271.6KB／預算 300KB（gzip）。
8. **已知限制**：依狀態或頻道分組時，翻頁期間組鍵可能改變（LIB 待決問題），已載入的頁不會跟著移動；依 LIB-R9 不自動重抓。

### 10.23 佇列的 Agent 任務、影音詳情的 Hub 來源（2026-11-24）

（2026-11-24，依 /goal 由實作者暫定，待 owner 追認）

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 佇列：Agent 任務也列在任務列表（AGT A13）：被領取的顯示「由 Claude Code 處理中」與「租約剩 7:42」（每秒倒數），等待中的顯示「等待 Agent」；Agent 的列有「改用 API 處理」（`POST /api/tasks/{id}/switch-executor`）；通道的使用中／等待仍只算內建 worker | 完成 | `src/pages/queue/QueuePage.tsx` |
| 影音詳情：字幕來源是 Hub 時顯示「來自 Hub：@alice 的原始字幕」與「在 Hub 查看這個版本」（`GET /api/items/{id}` 的 `hub_origin`，HSHR S23） | 完成 | `src/pages/hub/HubOrigin.tsx`、`src/pages/item/ItemPage.tsx` |

1. **Agent 任務在列表中的位置**：沿用既有的排序（被領取的在前，同狀態維持 API 的順序）。API 先列內建 worker 的任務（A13），所以被 Agent 領取的排在被內建 worker 領取的之後、所有等待中的之前。篩選不另外加「執行方式」：資源類別照 `resource_class`（Agent 任務是 `llm`），狀態的「執行中」包含被 Agent 領取的。
2. **狀態的用字**：被領取的是「由〈Agent 名稱〉處理中」（README 用字表的「由 Agent 處理中」，`agent` 是領取者的 token 名稱；沒有名稱時用「由 Agent 處理中」），等待中的用既有的「等待 Agent」。token 名稱是使用者自己取的文字，一律當文字節點顯示。
3. **租約剩餘時間**：照 pages.md §6 的「租約剩 7:42」，用 `formatTimecode`（MM:SS，超過一小時是 H:MM:SS），每秒倒數；整頁共用一個計時器，只在畫面上有 Agent 租約時計時。外層是 `<time datetime>`，滑過時顯示到期的絕對時間。已經過了 `lease_until` 但還沒被放回佇列時顯示「租約已到期，稍後放回佇列」，不顯示 `00:00`。
4. **租約延長的更新**：Agent 呼叫 `extend_lease` 不會發 SSE 事件（`stage.status` 不變），所以有 Agent 租約時每 30 秒重新讀取佇列；沒有 Agent 租約時不輪詢（照舊靠 SSE）。
5. **通道不算 Agent 任務**：`lanes` 的使用中與等待照 API（只算內建 worker，AGT-R2、A13），UI 不自己加總；任務列表上方的說明改成「交給 Agent 的任務也列在這裡……它們不佔上面各資源類別的並行名額」，避免看到 LLM 通道「使用中 0」卻有 Agent 任務時誤會。
6. **「改用 API 處理」只在 Agent 的列**：送 `{executor: "api"}`，不另外確認（影音詳情的同一個動作也不確認）；成功的 toast 沿用「〈步驟〉已改用 API 處理。」，`api_not_configured`、`no_agent_tasks` 等錯誤用既有的字典。「失敗與停住」清單不加這個按鈕：那些任務已經結束，切換只會得到 409 `no_agent_tasks`。Agent 任務照樣有「取消…」與「停止處理…」（取消以步驟為單位，Agent 的任務一起取消、租約失效）。
7. **Hub 來源的顯示條件**：有 `hub_origin` 時一律以它為準；`uploader` 是空字串、或 `hub_origin` 是 `null` 但使用中的來源是 `hub` 時，維持通用的「來自 Hub 的原始字幕」。
8. **上傳者名稱**：Hub 的顯示名稱是不可信的文字（S23 已去掉控制與格式字元、最多 64 字），UI 只用文字節點渲染，超過 32 個字（以 code point 計，不切開 surrogate pair）時截斷加「…」，完整名稱放在 `title`。
9. **版本頁的連結只給 https 的 Hub**：網址是 `hub_origin.url` 加 `/versions/<version_id>`，沿用 `hubLink`（「已分享到 Hub」的同一個規則，10.17 第 15 點），`http:`、`javascript:` 等都不產生連結，比「接受 http／https」更保守；另開分頁並帶 `rel="noopener noreferrer"`。

### 10.24 Client UI 的 `@ui @manual` 缺口（2026-11-24）

一次唯讀對帳找出七個 `@ui @manual` 場景背後的畫面功能還沒有做或只做了一部分，這個切片補齊。下面的決定都是「（2026-11-24，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 影音詳情的「更多」選單（刪除移進去；DEL 的「The delete dialog explains the consequences and can be undone」） | 完成 | `src/components/MoreMenu.tsx`、`src/pages/item/ItemPage.tsx` |
| 「改用更好的字幕重跑」的對話框顯示預估花費（SRC 的「The item page offers the upgrade with its estimated cost」） | 完成 | `src/pages/item/RerunDialog.tsx` |
| 訂閱列表的「新內容」欄（SUB 的「The subscriptions page lists each subscription with its schedule」） | 完成（後端加 `new_items`，SUB-R14） | `internal/subscription/service.go`、`src/pages/subscriptions/SubscriptionsPage.tsx` |
| 筆記模板編輯的即時預覽與未知變數的標示（NOTE 的「Editing a template shows a live preview on a real item」） | 完成（預覽 API 加草稿欄位，NOTE-R12） | `src/pages/noteTemplates/{NoteTemplateEditorPage.tsx,templateVars.ts}`、`src/pages/prompts/PromptCodeEditor.tsx` |
| 總覽的系統告警與最近沒有送出的通知（OPS 的「Active alerts are shown on the overview」） | 完成（沒有改後端） | `src/pages/overview/AlertsSection.tsx` |
| 設定 › 輸出唯讀列出 vault 與 hook；處理方案的輸出目標可以選 vault 與 hook（VAULT 的「The output settings show the vaults and hooks from the config file」） | 完成（後端加 `GET /api/hooks`，VAULT-R10、V18） | `src/pages/settings/OutputsSection.tsx`、`src/pages/profiles/{ProfileEditorPage.tsx,profileModel.ts}`、`src/api/outputCatalog.ts`、`internal/api/vaults.go` |
| 「新增」抽屜的預估花費（ENTRY 的「Clicking the bookmarklet on a video page fills in the add drawer」）與貼上頻道時的「建立訂閱」（SUB 的「Pasting a channel address offers to subscribe」） | 完成 | `src/add/AddDrawer.tsx`、`src/pages/subscriptions/SubscriptionsPage.tsx`、`src/router.tsx` |

1. **「更多」選單是 disclosure，不是 `role="menu"`**：按鈕帶 `aria-expanded`，展開後是一組普通按鈕；Esc 或點外面就收起（不在失焦時收起：Safari 與 macOS 的 Firefox 點按鈕不給焦點，會在點到項目之前就收起）。選了項目之後先把焦點還給「更多」再打開對話框，所以對話框關閉時焦點回到「更多」。目前只有「刪除…」一項（pages.md §4 只列刪除）；按鈕文字從「移到垃圾桶…」改成「刪除…」，對齊場景與 pages.md 的用字，確認框的標題仍是「移到垃圾桶？」。
2. **重新處理對話框的預估**：rerun 的 API 仍然沒有 `dry_run`。影音有 `better_source` 時，`estimate_usd`（SRC-R23）就是「用現行設定從 `transcript` 做到最後」的金額，所以只在起點是「字幕」、而且沒有改做到哪裡、處理方案、provider、模型、prompt 與 chunk 時顯示「用目前的設定從字幕步驟做到最後，預估花費 $X。」；其他情況與 `estimate_usd` 為 null 時仍是「無法預估」，不自己推算。不論從哪個按鈕打開對話框都一樣（從字幕步驟重跑時一定會改用更好的來源）。
3. **「新增」抽屜的預估花費**：辨識成功、不是頻道、Bilibili 的分P 格式正確、Podcast 至少勾一集時，用和「開始處理」相同的內容（網址、處理方案、分P、集）呼叫 `POST /api/estimate`；內容停止變動 400ms 後才送出、不重試、同樣的內容 60 秒內不重送，因為估算可能呼叫 yt-dlp（10.5 第 6 點的顧慮仍在，只是改成「辨識成功之後才估」）。只顯示已知金額：全部未知寫「無法預估花費。」（不顯示 $0.00），部分未知寫「預估花費至少 $X，有些部分無法預估。」；伺服器的 `notes` 原樣列在下面。估算失敗（例如 429）只寫一行原因，不擋「開始處理」。書籤、分享帶進來的網址（ENTRY-R2、R4）走同一個抽屜，所以也會顯示預估。
4. **貼上頻道時的「建立訂閱」**：頻道（`subscribable`）在預覽中顯示「這是頻道。要追蹤新內容，請建立訂閱。」與「建立訂閱」按鈕，「開始處理」維持停用。按下後關閉抽屜，前往 `/subscriptions?subscribe=<貼上的網址>`，訂閱頁直接打開「新增訂閱」抽屜並帶入網址（抽屜的說明就是「同一個頻道只在一台實例上訂閱，避免重複處理。」），關閉時從網址移除參數。帶的是貼上的網址（resolve 對頻道回的 `url` 就是原網址）；SUB-R1 不接受的形式（例如 `/c/<名稱>`、UP 主空間）由建立時的 422 說明。Podcast feed 仍然可以勾選集數新增，另外多一個「建立訂閱」的文字按鈕（pages.md §2 寫「貼上頻道或 RSS 網址時」提示訂閱），不擋新增。訂閱頁的參數只做長度上限（2048），不在前端判斷格式。
5. **總覽的告警讀既有的 API，沒有加到 `/api/overview`**：brief 原本要在 `OverviewResult` 加 `alerts`，但 OPS 規格的介面寫「`GET /api/system` 加上 `alerts`……總覽（LIB-09）讀這兩個欄位」，`system.go` 的註解也這樣寫；而且 `/api/overview` 是 `read` scope、`/api/system` 只有 owner，告警訊息含排程的錯誤與影音標題，放進 overview 會讓只有 `read` 的 token 也看得到。所以總覽另外讀 `GET /api/system` 的 `alerts`，與 `GET /api/notifications?state=dropped`（NOTIFY-R8 寫 `notify.dropped`「總覽顯示」）。兩個查詢各自每 5 分鐘重讀（告警每 15 分鐘才檢查一次），不跟著 SSE 失效、不重試；讀不到（403、501、其他錯誤）或兩者都是空的時整區隱藏。告警列出種類、訊息、開始時間與已持續多久（沿用設定「系統」的字串；`formatElapsed` 從 `OpsStatus` 搬到 `src/i18n`）。沒有送出的通知只列**建立時間在最近 24 小時內**的（API 沒有「何時 dropped」，只有 `created_at`；24 小時與 NOTIFY-R10 的去重視窗相同），最多 5 則，連到通知設定。「今天」裡的 `notify.dropped` 事件照舊保留（那是時間軸，這裡是狀態），兩處都會出現。
6. **訂閱的「新內容」**：SUB 規格原本沒有定義這個數字，定為「這個訂閱建立、還沒有標為已讀、不在垃圾桶中的影音數」（SUB-R14、SUB 待決問題 S11）：讀過就歸零，與媒體庫的已讀狀態一致。後端在訂閱的每個回應加 `new_items`（列表用一次 `GROUP BY` 算出），場景是 `features/SUB-subscriptions.feature` 的「The subscription list counts the new items that are still unread」（`@M4`）。列表在「處理方案」與「狀態」之間多一欄「新內容」，數字不連到媒體庫（`GET /api/items` 沒有依訂閱篩選）。
7. **筆記模板的草稿預覽與未知變數**：預覽 API 原本只接受已儲存的 `<id>@<版本>`。`POST /api/note-templates/:id/preview` 加選填的 `body`、`read_button`、`checks`（NOTE-R12、NOTE 待決問題 N23），伺服器套在模板的副本上、走與儲存相同的檢查（未知變數 422），不建立版本；場景是 `features/NOTE-notes.feature` 的「An unsaved draft can be previewed without creating a version」「An unsaved draft with an unknown variable is refused」（`@M3`）。編輯頁有修改時把草稿一起送出（停止輸入 500ms 後），說明改成「預覽的是編輯中的內容，還沒有儲存。」；沒有修改時照舊預覽 `<id>@<版本>`。內文從 textarea 改成 Prompt 庫的 CodeMirror 編輯器（`PromptCodeEditor` 多了 `scan` 參數，沒有複製一份）：筆記模板的掃描（`templateVars.ts`）只看 `{{ … }}` 中的欄位參照（`.Title`、`.Item.URL`），在 NOTE-R11 清單中的高亮、不在的加波浪底線並列出「不認識的變數 .X。」（與後端訊息相同）；`if`／`else`／`end`、函式、字串常數與註解不判斷，交給後端，寧可少標也不誤標。模板頁因此也載入 `prompt-editor.css`。
8. **vault 與 hook 的清單**：`GET /api/vaults` 早就有（VAULT-R1），hook 沒有 API，新增唯讀的 `GET /api/hooks`（`admin`），只回 id（VAULT-R10、VAULT 待決問題 V18：`argv` 可能含參數形式的秘密）；場景是 `features/VAULT-vault-output.feature` 的「The vaults and hooks from the config file are listed by id only」（`@M3`）。設定 › 輸出把「尚未啟用」換成兩個唯讀清單：vault 列 id、adapter（本機資料夾或 git repo）與根資料夾，hook 只列 id，沒有任何輸入框（V1：只能在設定檔修改）。處理方案的輸出目標多了「Vault」：選用設定檔的 vault（預設第一個）、vault 內的資料夾（選填，`folder`）、勾選寫入後的 hook；vault 沒有「字幕樣式」，字幕檔格式可以全部不勾（送 `[]`，只寫筆記與圖片，VAULT-R5）。換目標時只留下新目標認得的欄位（`retarget`，對照 `internal/pipeline/schema.go` 的兩組欄位），避免伺服器回「不認識的欄位。」；處理方案中已經寫了、但設定檔沒有的 vault 或 hook 仍會列出，讓使用者看得到、改得掉。`lang`、`on_user_change` 仍不在表單中、原樣保留（10.8）。

### 10.25 設定頁的 provider 目錄與測試連線（2026-11-25）

pages.md §12 的「服務與金鑰」要求每個 provider 都有「測試連線」、顯示模型的停用公告、`command` 唯讀顯示，原本因為後端沒有路由而標為「未做」（10.10）。這個切片補上後端（SEC-06、SEC-R11）與畫面。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」；後端的決定記在 SEC 規格的待決問題。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| `GET /api/providers`（`read`）：內建與設定檔中的 provider、種類、來源、能不能測試、模型的停用公告 | 完成 | `internal/providers`、`internal/api/providers.go` |
| `POST /api/providers/{id}/test`（`admin`）：帶認證、不產生費用的請求；409 `needs_action`、502 `upstream_failed`；`command` 只檢查指令 | 完成 | `internal/providers`、`internal/llm/registry.go`、`internal/source/{groq,supadata}` |
| 「Provider 與測試連線」面板：唯讀清單、測試結果（延遲或訊息＋建議動作）、停用公告、`command` 的說明 | 完成 | `src/pages/settings/ServicesSection.tsx` |
| 模型停用公告的資料 | 機制已有；目前沒有資料：2026-11-25 查證，程式內建的唯一模型 `whisper-large-v3-turbo` 不在 Groq 的官方停用清單，LLM 的模型都是使用者輸入的（見 SEC 待決問題） | `internal/providers.Deprecations` |

1. **兩個清單**：API key 的清單（7 個服務商，照抄後端白名單）與 provider 目錄是不同的東西：目錄的 id 可以是設定檔中的任意名稱（例如 `whisperx`），而 `mistral`、`openai-compatible` 的 key 沒有對應的 provider 可以測試。所以 provider 目錄是獨立的面板，排在 API key 之後、Supadata 之前；原本的「命令類型的 provider」面板併進來，說明放在面板最後。
2. **列的內容**：id 原樣顯示（不翻譯），下面一行是~~「種類 · type · 來源」~~「種類：LLM；類型：anthropic；來源：內建」（**更正（2026-12-01，owner 決定）**：依 [design-language.md §8](design-language.md#8-取捨紀錄對照常見套版樣式的修正)，中繼資料不用「A · B · C」串接，改成有名稱的欄位；其他列的同類改動見 10.34）；`command` 多一行「只能在設定檔中定義，這裡唯讀顯示」；停用公告每個模型一行（實線左框，和「尚未提供」的虛線區分）；`testable: false` 的按鈕停用並說明原因。目錄沒有任何新增、修改、刪除的按鈕。
3. **測試連線的按鈕**：可見文字是「測試連線」，可存取名稱是「測試連線：<id>」（含可見文字，WCAG 2.5.3）；請求帶 `?kind=`，同一個 id 有兩種 provider 時不會測錯。成功顯示「連線成功（N ms）。」（`role="status"`），`command` 顯示「找到指令且可以執行；沒有實際執行。」；不用後端的 `message`，三種語言才一致。
4. **失敗的顯示**：用 `ErrorCallout`。`upstream_failed` 改用後端的訊息（含 provider 與狀態碼），因為前端字典的 `errors.upstream_failed` 是講 yt-dlp 的；`needs_action` 的 `actions` 是後端的文字，接在訊息後面（「建議動作：設定 API key。」），沿用 Prompt 庫試跑的做法；不做成按鈕，因為「設定 API key」就在同一頁上方。
5. **還沒有改用的地方**：處理方案與試跑面板的 provider 欄位仍是文字輸入加內建 `datalist`（10.8 第 8 點）；改用目錄要決定是否列出設定檔的 LLM provider 與怎麼處理不在目錄中的舊值，留給之後的切片。


### 10.26 影音詳情與媒體庫列的規格缺口（2026-11-25）

一次唯讀稽核找出 pages.md §3、§4 寫了、程式沒有、而且沒有延後註記的項目，這個切片補齊。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 匯出的「ASS（選擇樣式）」（pages.md §4 的匯出選單，OUT-R6） | 完成（沒有改後端） | `src/pages/item/OutputsPanel.tsx` |
| 章節：時間帶的章節線、hover 顯示章節名稱、播放器下的章節清單、時間帶上的 `Shift + ←／→`；拖曳選取範圍後「複製這段字幕」（pages.md §4、design-language.md §6.1） | 完成（沒有改後端） | `src/pages/item/{Chapters.tsx,ItemPage.tsx}`、`web/shared/src/StatusBand.tsx` |
| 媒體庫列狀態欄的補充說明（pages.md §3 的「轉錄 4/5 段」「Groq」） | 完成（後端加 `stages[].progress`、`provider`，LIB-R24） | `internal/pipeline/query.go`、`internal/api/items.go`、`src/pages/library/LibraryRow.tsx` |
| 紀錄分頁：每個產出的版本，字幕與筆記可以比較兩個版本（pages.md §4「紀錄」、LIB-R11 的「可比較」） | 完成（後端加 `GET /api/items/:id/artifacts`、`GET /api/artifacts/:id/content`，LIB-R25） | `internal/api/artifacts.go`、`internal/pipeline/versions.go`、`src/pages/item/Versions.tsx` |

1. **ASS 的樣式選擇**：輸出分頁的 ASS 下載按鈕旁多一個「ASS 樣式」下拉選單，選項是 `GET /api/ass-styles` 的樣式名稱（`style=` 傳的是名稱，`AssStyles.Get` 以名稱查），預設 `default`；按鈕文字是「ASS（<樣式>）」，連結帶 `&style=<名稱>`。樣式清單和設定頁共用快取、不重試；讀不到（403、501、其他錯誤）或是空的時退回原本的「ASS（預設樣式）」連結，不擋下載。選過的樣式之後不在清單中時回到 `default`，不送出會 422 的名稱。其他格式的連結不帶 `style`。
2. **章節**：用 `GET /api/items/{id}` 的 `chapters`（CHAP-R7；UI-2 當時的延後理由「API 沒有章節」已經不成立）。時間帶的底軌畫 1px `--chapter` 直線（第一章在 0 秒不畫），自己畫的 `track` 在還沒有說話密度時照樣保留點狀基線（說話密度見 10.30 第 1 點）；線是裝飾（底軌在 `aria-hidden` 內），可及的版本是播放器下的「章節」清單：每章一個按鈕（可存取名稱「跳到章節「<標題>」（<時間>）」），點擊跳播，目前所在的章節加 `aria-current` 與左側色條（不只靠顏色）；清單最高 40vh、超過時捲動。hover 時間帶依序顯示時間碼、章節名稱、字幕句（`StatusBand` 新增選用的 `chapterAt`）。章節標題是不可信的文字，只用文字節點渲染；不知道章節的語言（平台章節是原文、LLM 章節可能是目標語言），所以不設 `lang`。**API 的 `Chapter` 沒有層級**，design-language.md §6.1 的「`###` 小節只畫下半段」做不到，每章都畫整條線。沒有章節時不顯示清單、不畫線。
3. **`Shift + ←／→`**：design-language.md §6.1 同時把 `Shift + ←／→` 寫成「跳到上一個或下一個章節」與「`Shift + 方向鍵`：選取範圍」，彼此矛盾。取保守的一邊：時間帶有焦點時 `Shift + ←／→` 跳章節（和 `[`／`]` 同一個規則：離目前章節開頭超過 2 秒時先回到開頭），範圍選取只用指標拖曳。`StatusBand` 新增選用的 `onShiftStep`，沒有傳時 `Shift + 方向鍵` 和原本一樣移動 5 秒（Hub 不受影響）。
4. **拖曳選取與「複製這段字幕」**：pages.md §4 的拖曳選取屬於影音詳情；兩個動作中「複製這段字幕」只需要已經讀到的字幕，可以獨立做，「重新校正這段」要 LLM chunk 的時間範圍（`rerun` 的 `chunks` 是 chunk 編號，API 沒有範圍），當時不做、也不顯示停用的按鈕（之後已做，見 10.30 第 4 點）。`StatusBand` 新增選用的 `onSelectRange`／`selection`：在底軌上按下後水平移動超過 4px 才算選取（以內仍是點擊、會跳播），用 pointer capture，放開後吞掉同一次的 click，播放頭不動；選取的範圍以 Cue 色 18% 的區塊畫在底軌上。時間帶下方出現動作列「已選取 01:00–01:40」「複製這段字幕（N 句）」「取消選取」（動作列在 slider 之外，slider 的子元素都是裝飾）。複製的是**目前顯示模式的字幕**中和 `[from, to)` 有重疊的句子（OUT-R3 的語意），每句一行、不含時間碼（和 `txt` 下載相同）；範圍內沒有字幕時按鈕停用並寫「這段沒有字幕」。剪貼簿不能用（不是安全來源、權限被拒）時 toast「無法複製：瀏覽器不允許存取剪貼簿。」。鍵盤使用者沒有對應的範圍選取（見第 3 點）；字幕分頁的文字可以直接選取複製。
5. **媒體庫列的補充說明**：`GET /api/items/{id}` 的 `stages[]` 在步驟 `running` 時多 `progress{done, total}`（那個 stage run 的任務完成數，沿用總覽 `now.progress` 的 `StageRunTaskProgress`，`total` 為 0 時省略）與 `provider`（設定快照的 `stages.<stage>.provider`，沒有時省略），規則是 LIB-R24。**放在詳情而不是 `ListedItem`**（brief 原本寫 `ListedItem`）：列的步驟狀態本來就讀詳情，SSE 只讓那一列的詳情失效，列表依 LIB-R9 不重抓，放在列表會停在載入時的值。狀態欄在徽章下寫「4/5 個任務，API 處理，groq」，只列有值的部分（沒有 progress 時照舊只有執行方式）；用「任務」而不是 mockup 的「段」，因為數字是任務數，LLM 步驟含規劃任務（例如一個 chunk 的校正規劃完成後是 1/2）。provider 是設定檔中的 id，原樣顯示。任務完成不發 SSE，所以只有媒體庫列在「有 running 步驟而且有 progress」時每 60 秒重新讀取詳情（`useItemDetail(id, { pollProgress: true })`，和總覽的間隔相同）；總覽、佇列等其他用 `useItemDetail` 的地方不輪詢，虛擬捲動只掛載可視範圍內的列。
6. **產出的版本與比較**：後端缺的是「列出版本」與「讀取指定版本」（`GET /api/items/{id}/cues` 只有 `variant`、`lang`，選的是目前那一份）。讀取沿用 pages.md §4 原本就寫的 `GET /api/artifacts/:id/content?format=`（之前只寫在 UI 規格、沒有實作），列出用 `GET /api/items/:id/artifacts`（可用 `kind`、`variant` 篩選），規則是 LIB-R25（細節與理由見 LIB 規格的待決問題）。紀錄分頁在執行紀錄下面多一個「產出的版本」：依（種類、變體、語言）分組，每組列出各版本的時間、「目前」、執行方式、provider、model、prompt；**只有字幕與筆記可以比較**（其他種類只列版本，後端也只提供這兩種的內容）。每組有「比較前」「比較後」兩個選單（預設是上一版與目前），按「比較」才讀取兩個版本的內容（版本不會變，快取不過期，不跟著 SSE 失效；版本列表則和執行紀錄一起在 `stage.status` 與重新連上時失效，匯入字幕後也失效）。字幕的比較沿用字幕分頁「差異」的做法：依時間重疊分組、每組逐字比對（`web/shared` 的 `diffChars` 與 `DiffText`），只列出有變動的組與時間碼，不把整份字幕接成一串（會超過 LCS 的 400 萬格上限而退化成整段刪除加新增）；筆記先逐行比對（每個不同的行對應一個 Unicode 私用區字元，沿用 `diffChars`），連續的刪除與新增行合成一處再逐字比對。最多列出 200 處，超過時寫「只列出前 200 處」。兩邊選同一個版本時「比較」停用。

### 10.27 pages.md 第 1～6 節的前端缺口（2026-11-25）

一次唯讀稽核找出 pages.md 第 1～6 節寫了、程式沒有、也沒有規格層延後註記的前端功能，這個切片補齊。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 影音詳情的「字幕來源」顯示人話名稱（pages.md §4） | 完成 | `src/pages/item/sourceLabel.ts`、`ItemPage.tsx`、`BetterSource.tsx` |
| 點時間帶打開影音詳情並定位到點擊的時間（總覽的「現在」、媒體庫的列；pages.md §1、§3，design-language.md §6.1） | 完成 | `web/shared/src/StatusBand.tsx`（精簡版的 `onSeek`）、`src/pages/library/LibraryRow.tsx`、`src/pages/overview/OverviewPage.tsx` |
| 媒體庫的「更多篩選」加「只看有筆記的影音」（pages.md §3、plan.md 第 14 節） | 完成（對應既有的 `status=note:done`，沒有改後端） | `src/pages/library/{FilterBar.tsx,filters.ts}` |
| 佇列頁頂的「Agent 一次最多領取 N 個」與「調整」連結（pages.md §6 的線框） | 完成（只顯示，調整在設定 › Agent） | `src/pages/queue/QueuePage.tsx` |
| 把檔案拖進視窗：打開「新增」抽屜並帶入檔案（pages.md §2；ENTRY 的「檔案請用『新增』的拖放」）；媒體庫空狀態的文案還原成 §4.3 的「把影片檔拖進來」 | 完成 | `src/add/{AddContext.tsx,AddDrawer.tsx}`、locale 的 `library.empty` |
| 「新增」抽屜的「調整這次的設定」：目標語言、字幕來源的順序與開關、這次不做的步驟（pages.md §2、ING-R7、ING-07） | 完成（沒有改後端：`overrides` 早就在 API 上） | `src/add/{RunOverrides.tsx,AddDrawer.tsx}` |
| 「新增」抽屜的網址一行一個：逐行辨識與預估、逐個新增，toast 合計（pages.md §2） | 完成（前端迴圈，沒有改後端） | `src/add/{MultiAdd.tsx,AddDrawer.tsx}` |
| 「新增」抽屜：已經處理過的影音在辨識後就標示「已在媒體庫中」，提供「打開」與「重新處理」（pages.md §2） | 完成（沒有改後端） | `src/add/{AlreadyInLibrary.tsx,AddDrawer.tsx,MultiAdd.tsx}` |
| 媒體庫的列顯示頻道名稱（沒有名稱時退回頻道 ID）；分組的組名旁顯示「N 部」（pages.md §3） | 完成 | `src/pages/library/{LibraryRow.tsx,groups.ts}`、`src/pages/LibraryPage.tsx` |

1. **字幕來源的名稱**：依 [steps.md 第 3 節](../specs/steps.md#3-字幕來源-id) 的來源 ID 加三語字典 `item.source.<ID>`（例如 `youtube-manual` 是「YouTube 人工字幕」）；ASR 的 ID 由設定檔自訂，字典沒有的 ID 原樣顯示。「有更好的字幕來源」的說明也改用同一個名稱。
2. **列上的頻道名稱與組的數量**：頻道名稱只在列表 API 有（`ListedItem.channel_name`），詳情沒有，所以列從列表的資料取名稱、沒有名稱時顯示頻道 ID；點擊仍依頻道 ID 篩選，名稱與 ID 不同時 ID 放在 `title`。**更正（2026-12-01）**：`GET /api/items/{id}`（與回傳 ItemDetail 的重跑、取消等）也有 `channel_name`；影音詳情的「頻道」顯示名稱並連到依頻道篩選的媒體庫，列優先用詳情的名稱（較新），其次才是列表的名稱。API 沒有每組的總數，組名旁的數量是**已載入的列**中這組的數量：這組是已載入的最後一組、而且還有下一頁時寫「至少 N 部」，讀到下一組或最後一頁時變成確定的數量（不為了數量另外查詢；依 LIB-R9 不重排列表，所以數量也只隨使用者載入的頁改變）。
3. **精簡版時間帶的點擊**：design-language.md §6.1 寫精簡版是 `role="img"`，所以帶子本身不加互動，另外疊一個透明的按鈕（名稱是「在時間帶上點一個位置，打開『…』並定位到那個時間」）。點擊位置的比例乘上影音長度，取整數秒後打開 `/items/<id>?t=<秒>`（詳情頁已支援 `t`）。用鍵盤按下時沒有位置，打開詳情並從 0 秒開始；鍵盤使用者要定位到某個時間，用詳情頁完整版時間帶的方向鍵。媒體庫的按鈕跟著列表的 roving focus（只有目前的列可以 Tab 到）；沒有長度（例如直播中）時沒有按鈕，點帶子就和點列的其他地方一樣打開詳情。精簡版沒有 hover 的時間碼與字幕句（列只有步驟狀態，沒有讀字幕）；按鈕蓋住了每條帶子原本的 `title`，所以按鈕的 `title` 是整條的摘要（和 `role="img"` 的名稱相同）。
4. **「有筆記」用既有的步驟狀態篩選**：LIB-R1 沒有 `has_note` 參數，「有筆記」等於筆記步驟最新一次是 `done`，所以「更多篩選」的勾選框只是 `status=note:done` 的捷徑，不加 API 參數（和「筆記：完成」是同一個條件，已套用的條件也顯示成「筆記：完成」）。打開時拿掉筆記步驟的其他狀態條件（例如 `note:failed`）：同一個步驟的多個值是 OR，留著的話結果會變多而不是變少；只有筆記步驟恰好是「完成」一個條件時才顯示為勾選。筆記被關閉（`executor: off`）或還沒做到筆記的影音都算「沒有筆記」；Gemini 直接生成的筆記（GEM-R2，略過的是 transcript 到 frames，筆記步驟照樣是 `done`）與從 bundle 匯入的筆記（匯入時把筆記步驟記成 `done`）都算「有筆記」。**已知限制**：筆記做好之後又從筆記步驟重新處理、這次失敗或還在處理時，舊的筆記還在，但步驟的最新狀態不是 `done`，這段期間不會出現在「有筆記」中（篩選看的是步驟最新一次的狀態，LIB-R1）。
5. **佇列頁的 Agent 領取上限只顯示、不在原地調整**：線框畫的是可以直接選的 `▾`，但 `max_claims` 在設定的 `agent` 分區（AGT-R3），那個分區的 `PUT` 是整段取代、而且需要 `admin`；在佇列頁改一個欄位就要先讀整段再寫回，和設定頁同時編輯時會互相覆蓋。所以頁頂只顯示「Agent 一次最多領取 N 個」（讀 `GET /api/settings/agent`，已合併內建預設）與連到設定 › Agent 的「調整」；讀不到（權限不足、501、其他錯誤）時整句不顯示，不重試。和設定頁共用同一個 query key，在設定頁儲存之後回到佇列頁就是新的值。
6. **把檔案拖進視窗**：`AddProvider` 在 document 上聽 `dragover` 與 `drop`，只有 `dataTransfer.types` 含 `Files` 時才接手（`preventDefault`，不讓瀏覽器直接打開檔案）；拖文字或連結（例如拖進輸入框）、事件已經被處理過（`defaultPrevented`）、或放在 `input[type=file]` 上時照瀏覽器原本的行為。放下後打開「新增」抽屜並帶入檔案（`open(url, notice, file)`），之後和「選擇本機檔案」相同，不自動開始處理。上傳 API 一次只收一個檔案（10.5 第 6 點），拖進多個檔案時只帶入第一個，抽屜上方寫「一次只能上傳一個檔案。拖進來的 N 個檔案只帶入了第一個：…。」。抽屜已經打開時再拖進檔案，抽屜會換成新的表單（和其他開啟方式一樣每次都是新的表單）。前端不檢查檔案類型，交給上傳時的 `unsupported_media`（已有「選擇其他檔案」）。拖曳中沒有另外的覆蓋層提示。媒體庫空狀態的文案在 UI-1 被改成「選擇本機的影片檔」，現在拖放做好了，三語都還原成 §4.3 的「把影片檔拖進來」；抽屜的說明也加上「或把檔案拖進視窗」。
7. **「調整這次的設定」**：預設收合（展開按鈕帶 `aria-expanded`，有調整時寫「調整這次的設定（已調整）」），展開時才讀 `GET /api/settings/language` 與 `stages`。內容只送有改的部分，放在 `POST /api/items` 與 `POST /api/estimate` 的 `overrides`（單次執行層，PRF-R2）；本機檔案放在 multipart 的 `overrides` 欄位（`file` 之前）。沒有改任何東西時請求不帶 `overrides`，和原本相同。
   - **目標語言**：文字輸入，逗號、頓號或空白分隔，送 `language.targets`（list 整個取代）。留空就沿用；說明寫出目前生效的值（處理方案這一層，沒有就是全域設定）。不在前端檢查語言標籤，交給伺服器的 422，訊息顯示在欄位旁（路徑可能帶或不帶 `overrides.` 前綴，兩種都認）。
   - **字幕來源**：線框是「人工字幕 › 自動字幕 › Supadata › Groq 語音轉錄」，但平台字幕的優先順序（`caption_priority`，依語言與種類的規則清單）不適合在新增時調整，所以這裡只調整平台字幕之後的 `language.fallback`：每個來源可以往前、往後移與取消勾選（全部取消就是只用平台字幕）。起始的清單是「處理方案這一層 → 全域設定（已合併內建預設）」；**讀不到全域設定、處理方案也沒有寫時不提供調整**：list 是整個取代，用猜的起始值（例如內建的 `supadata, groq`）會把 owner 移除的來源加回來、多花錢。改回原本的順序並全部勾選時不送。換處理方案時丟掉已經調整過的清單、改用新方案的起始清單（否則會把新方案移除的來源整份送回去）。頻道覆寫（PRF-R8）在 metadata 之後才知道，起始清單不含它；單次覆寫的順序在頻道之後，所以有調整時以這裡為準。
   - **步驟**：校正、翻譯、關鍵畫面、筆記（線框的四個）。**只能關，不能開**：取消勾選送 `stages.<步驟>.executor: off`；處理方案（或全域設定）關閉的步驟顯示為停用、旁邊寫「處理方案沒有開啟」，因為打開 `api` 執行要指定 provider 與 model（PRF-R5），不適合在這裡選。讀不到全域設定時，沒有寫在處理方案的步驟一律當成開啟（勾選只代表沿用），說明會寫明。
8. **網址一行一個**：輸入框改成 textarea（標籤仍是「網址」，說明加上「一行一個」）。空行、前後空白與重複的行略過；只有一行時完全沿用原本的單一網址流程（預覽、分P、集數、預估、已在媒體庫中），兩行以上改成逐行的清單：
   - **每行各自辨識**（`POST /api/resolve`，和單一網址共用快取），停止輸入 400ms 後才送。不能新增的行就地標示、不擋其他行：不是 http／https 網址、辨識失敗（依 code 的文案）、頻道（「請一次貼一個網址，再建立訂閱」）、Podcast feed（要勾選集數，「請一次貼一個網址」）。Bilibili 沒有指定分P 時新增全部分P、播放清單整份新增（和單一網址的預設相同）；需要 cookie 的行標示「需要 cookie」。
   - **上限 20 行**：每行各要辨識與預估，超過時列出多了幾行、不能送出，請使用者分次新增。
   - **預估一次一行**：估算可能呼叫 yt-dlp（10.24 第 3 點），所以前一行估完（成功或失敗）才送下一行，不同時送出；同樣的內容 60 秒內不重送。每行顯示自己的金額或「無法預估」，下面合計（只算已知金額；有未知時寫「至少」，全部未知時寫「無法預估花費。」）。估算失敗不擋送出。
   - **送出**：依序逐行 `POST /api/items`（同一個處理方案與「這次的設定」），一行失敗不影響其他行。toast 合計「已開始處理 N 部」「N 部已在媒體庫中」「N 個網址沒有新增」（有的才列，以「，」連接），有新建立的影音時附「查看」（一部打開它、多部到媒體庫）。全部成功就關閉抽屜；有失敗時留在抽屜，成功的行從輸入框移除，失敗的行就地寫出原因（例如在垃圾桶中），沒有送出的行（無效、頻道、feed）也留著。多行時不提供「從垃圾桶還原」等修正按鈕（還原會關閉抽屜，剩下的行就不見了），只寫原因；剩一行時回到單一網址的畫面再處理。
9. **辨識後就標示「已在媒體庫中」**：原本要等按下「開始處理」、`POST /api/items` 回 `already_in_library` 才知道。現在用預估（`POST /api/estimate`）的 `items[].already_in_library`（不含垃圾桶中的影音），辨識後就在抽屜下方列出「已在媒體庫中（N 部）。開始處理不會重複新增；要重新產生，請用「重新處理」。」，每部有「打開」與「重新處理…」；多行時合計每一行的，該行也標示「已在媒體庫中」。「開始處理」照樣可以按（ING-R2，不會重複新增）。
   - **ref 換成 ID**：預估只有 `ref`（Podcast 的 feed 代號在新增時才決定，但 `already_in_library` 為 true 時 feed 已經新增過，`ref` 就是實際的代號）。`GET /api/items/{id}` 接受 ref、rerun 只接受 ID，所以按下按鈕時才用 ref 讀一次詳情（不預先為每部讀），「打開」導到 `/items/<ID>`，「重新處理」拿詳情的 ID 與步驟。讀取失敗時在清單下方顯示原因。
   - **「重新處理」用影音詳情的同一個對話框**（`RerunDialog`，lazy 載入，不增加初始 JS）：起點、做到哪裡、處理方案、單次覆寫與確認都照詳情頁；沒有預估（rerun 沒有 `dry_run`，10.24 第 2 點）。完成後抽屜留著（toast 是「已排入重新處理，從…開始」）。這個區塊放在抽屜的 `<form>` 之外：對話框雖然 portal 到 `body`，React 的 `submit` 事件會沿元件樹冒泡，放在 form 裡面時送出重新處理會順便觸發「開始處理」。
   - 預估失敗（例如 429）或沒有預估時，照舊在送出之後由 `POST /api/items` 的結果顯示「已在媒體庫中（N 部），沒有重複新增。」，現在也多了「重新處理…」；垃圾桶中的影音照舊是「在垃圾桶中」（打開詳情，可以從那裡還原）。
10. **bundle 預算**：「新增」抽屜在主 chunk（任何頁面都能打開），這次的多行、單次覆寫與「已在媒體庫中」讓初始 JS 由 277.2KB 增加到 284.1KB（gzip，預算 300KB）；「重新處理」的對話框從抽屜 lazy 載入，不算在內。沒有把抽屜改成 lazy（第一次打開會多一次載入，`N` 與貼上網址的回應會變慢）；之後預算吃緊時，抽屜是最先可以拆出去的部分。

### 10.28 pages.md 第 7～14 節的缺口（2026-11-25）

一次唯讀稽核找出 pages.md 第 7～14 節（Prompt 庫、處理方案、字幕樣式、設定、登入）寫了、程式沒有、也沒有規格層延後註記的項目，加上 NFR-OBS-3，這個切片補齊。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 處理方案的「關鍵畫面」與「筆記」步驟（pages.md §8 的第 5、6 步），流程列跟著加 | 完成（沒有改後端） | `src/pages/profiles/{ProfileEditorPage.tsx,profileModel.ts}` |
| 修改被訂閱使用的處理方案前，列出受影響的訂閱（§8） | 完成（沒有改後端） | `ProfileEditorPage.tsx` |
| 輸出的「檔案被改過時」（`on_user_change`，§12、OUT-R12、VAULT-R6） | 完成（沒有改後端） | `ProfileEditorPage.tsx` |
| 字幕來源的後備（`language.fallback`，§8 的「Supadata › Groq」） | 完成（沒有改後端） | `ProfileEditorPage.tsx` |
| 設定 › 系統：程式版本、schema 版本、每個工具的版本（NFR-OBS-3）；磁碟用量 | 完成（後端新增 OPS-R22） | `internal/app/{system.go,toolversions.go}`、`internal/api/system.go`、`src/pages/settings/SystemSection.tsx` |
| 登入頁背景的淡化時間帶（§13） | 完成 | `src/pages/{LoginPage,LoginRibbon}.tsx`、`src/styles/base.css` |
| 內建字幕樣式的縮圖並排比較（§9） | 完成（沒有改後端） | `src/pages/styles/BuiltinCompare.tsx` |
| 外觀的「介面密度」（§12） | 完成（design-language.md §5.5） | `src/theme/{density.ts,useDensity.ts}`、`src/styles/density.css`、`AppearanceSection.tsx` |
| Prompt 試跑前的「預估 $0.004」（§7 的線框） | 不實作：能力規格只有試跑後的花費（見 10.9 第 4 點） | — |
| 處理方案與字幕樣式的頁面改成 lazy route | 完成（初始 JS 由 288KB 回到約 280KB） | `src/router.tsx` |

1. **關鍵畫面與筆記的欄位只在步驟寫進處理方案後顯示**：沿用 segment 的 `on_manual` 的做法。筆記的預設 executor 是 `api`（`defaultStageConfig`），schema 在沒寫 executor 時用預設檢查完整性（PRF-R5），所以「沿用全域設定」時只寫 `stages.note.template` 會被要求 provider 與 model；把執行方式改回「沿用全域設定」時整段 `stages.<步驟>` 一起刪掉（含模板、張數）。
   - **關鍵畫面**：執行方式是「依規則選圖」（`rules`）、API 處理、不執行；不列「交給 Agent」（schema 回 422，FRM F6）。`rules` 沒有 provider、model、prompt。欄位是「每分鐘最多幾張」（`per_minute`，大於 0、最多 60）與「整部最多幾張」（`max_frames`，1～100）；線框的「依片長的建議範圍 ✓」是 FRM-R4 一律套用的規則，不是開關，所以只寫成說明。`scene_threshold`、`min_interval_s`、`dedupe_*`、`hint_words` 不在線框中，表單不顯示、原樣保留。寫出來的步驟沒填 executor 時，流程列依步驟的預設判斷（關鍵畫面是不執行）。
   - **筆記**：模板是 `GET /api/note-templates` 的下拉（和筆記模板頁共用 query；選的是 id，也就是跟隨最新版本；固定版本 `<id>@N` 或清單中沒有的值原樣列為一個選項），另外有「筆記的寫法」（`engine`：一般流程、Gemini 直接生成）、筆記語言（`lang`）、給模型的字幕（`include_translation`）。`map_reduce_after`、`gemini.max_duration` 不顯示、原樣保留。provider 的建議清單只有筆記多列 `gemini`（GEM 規格 G 段的後續）。
2. **受影響的訂閱**：按「儲存變更」時先讀 `GET /api/subscriptions`（不用快取），`profile` 等於這個處理方案、或 `profile` 是 null（預設處理方案）而這個處理方案是預設時算受影響；有的話跳出確認框列出訂閱名稱（沒有名稱時用網址），按「仍要儲存」才繼續（之後照常走版本衝突的檢查）。讀不到訂閱（權限不足、501、其他錯誤）時不擋儲存，因為這只是提示。只看訂閱本身的處理方案，不看訂閱的 `overrides`。
3. **`on_user_change`**：每個輸出一個「檔案被改過時」的下拉：預設（不寫，等於另存一份）、另存一份、不寫入並標示「需要你處理」。三種目標都有這個欄位（`TARGET_FIELDS`），換目標時保留。
4. **`language.fallback` 的三種狀態**：list 是整個取代，而且空陣列有意義（只用平台字幕），逗號欄位分不出「沿用」與「不用後備」，所以先選「沿用全域設定」「不改用其他來源」「自訂順序」，選自訂才出現逗號欄位；自訂的文字是空的時不寫（等於沿用）。不在前端檢查來源 ID，交給伺服器。
5. **工具版本（OPS-R22）**：見 OPS 待決問題 O27。前端在工具表加「版本」欄（不知道時寫「不知道」），「資料與儲存」加 notesteme 版本與資料庫 schema 版本。原本的「版本號：後端還沒有提供」刪掉。
6. **磁碟用量**：系統分區讀總覽的 `GET /api/overview`（和總覽頁共用 query key 與讀法，抽成 `src/pages/overview/overviewQuery.ts`），顯示「資料佔用 X，可用空間 Y（統計於 …）」；還沒統計時「還在統計中」，讀不到時只在那一行寫原因，不影響分區的其他內容。總覽需要 `read`，`/api/system` 需要 owner，兩者分開讀。
7. **登入頁的時間帶**：一部 10 分鐘的示意影音（字幕、分段完成，校正做到一半，翻譯未開始），不用「處理中」的狀態（有動畫）；包在 `aria-hidden` 的容器、沒有 `onSeek`（沒有可以聚焦的元素）、`pointer-events: none`、不透明度 0.35，放在卡片後方（卡片是不透明的 Sheet，文字對比不受影響）。不呼叫任何 API；`StatusBand` 不在初始 bundle，所以時間帶 lazy 載入（載入前只是沒有背景）。
8. **縮圖並排比較**：每張縮圖都是一次 ffmpeg，後端同時只做 2 個預覽，所以**不自動挑影音**（打開頁面不花任何渲染），選了影音才開始；縮圖進入視窗（`IntersectionObserver`，瀏覽器沒有時視為都在視窗內）才排進佇列，一次只送一個請求，前一張完成才送下一張；換影音時取消進行中的請求、釋放圖片。用預覽 API 的預設畫面時間（不另外選時間）。媒體庫沒有影音時顯示空狀態、不顯示選擇器。失敗的那張寫「預覽尚未可用：原因」，不擋下一張。
9. **介面密度**：design-language.md 原本沒有定義，和 pages.md §12 矛盾。取最保守的做法：兩檔（舒適＝現狀、緊湊），緊湊只縮小列表的列與表格儲存格的上下留白，不改字級、`--space-*` token 與按鈕（定義在 design-language.md §5.5）。和主題同一個機制（localStorage、`<html data-density>`、啟動時在 `main.tsx` 套用），不存到伺服器。測試檢查 `density.css` 只有 `padding-block` 宣告。
10. **bundle**：處理方案編輯器變大後初始 JS 到 288KB（預算 300KB），所以 `/profiles`、`/profiles/$id`、`/styles`、`/styles/$id` 改成 lazy route（和其他「調整」頁一樣），初始 JS 回到約 280KB。

### 10.29 儲存檢視（2026-11-25）

pages.md §3 寫 M4 有儲存檢視（線框的「存成檢視」、`GET/POST /api/views`），LIB 與 SRCH 規格卻寫不在範圍內，沒有任何故事接手。依 /goal 補上 LIB-10、LIB-R26～R28（決定記在 LIB 規格的待決問題，待 owner 追認）。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 「已套用」那一列的「存成檢視」：對話框輸入名稱（最多 60 字元），名稱重複（409 `view_exists`）或到上限（409 `view_limit`）的錯誤顯示在對話框裡，成功時 toast | 完成 | `src/pages/library/SavedViews.tsx`、`FilterBar.tsx` 的 `appliedActions` |
| 已存的檢視：篩選列下方的一排 chip，點名稱套用，× 刪除（先確認）；套用中的檢視加粗、加深框線，並以 `aria-pressed` 標出 | 完成 | `src/pages/library/SavedViews.tsx`、`src/styles/library.css` |

1. **存網址參數**：檢視的 `query` 就是媒體庫網址的篩選條件（`FILTER_KEYS`）加上分組 `group`；「列｜格」不存。套用時把網址參數整組換成檢視的內容（不是合併），只保留目前的顯示方式；舊的檢視再經 `validateLibrarySearch` 驗證一次，現在不認得的值會被丟掉。
2. **只有套用中有篩選時才能存**：照線框，「存成檢視」放在「已套用」那一列；只改分組、沒有篩選時不顯示（API 允許只有分組的檢視，UI 沒有入口）。
3. **沒有已存的檢視時整排不顯示**；讀取失敗時顯示錯誤與「重試」，不影響列表。

驗證：這個切片新增 `savedViews.test.tsx` 的 5 個測試（存成檢視的對話框與套用後的頁面都有 axe）與三語各 17 個 key（`library.views.*`、`errors.view_exists`、`errors.view_limit`）；併入 master 時 vitest、i18n 與初始 JS 都在預算內（推送前的數字見提交時的 CI）。

### 10.30 時間帶的說話密度、畫面刻度、處理範圍與「重新校正這段」（2026-11-25）

pages.md §4 與 design-language.md §6.1 的時間帶圖層中，10.26 之後還沒做的部分。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 說話密度：底軌上的平滑面積輪廓，文字版本放在時間帶的 `aria-describedby` | 完成（沒有改後端） | `src/pages/item/density.tsx`、`ItemPage.tsx`、`web/shared/src/StatusBand.tsx`（`describedBy`） |
| 畫面刻度：選中的畫面是底軌上方的三角、候選是底軌下方的細刻度；hover 顯示時間與「畫面 N：圖說」，點擊跳播 | 完成（沒有改後端） | `ItemPage.tsx`、`web/shared/src/StatusBand.tsx`（`marks`） |
| 處理範圍：LLM 步驟還沒完成時，步驟帶依各 chunk 的時間範圍畫出完成、處理中、未開始、失敗，底軌淡淡標出處理中與失敗的範圍；標籤是「校正 9/16」「校正：失敗：第 7 段」，每段的時間寫在文字版本 | 完成（後端加 `GET /api/items/{id}/chunks`，LIB-R29） | `internal/api/chunks.go`、`internal/pipeline/chunkspans.go`、`src/pages/item/chunks.ts`、`ItemPage.tsx` |
| 拖曳選取後「重新校正這段」：伺服器把時間範圍換成校正的 chunk 編號，打開重新處理對話框並預填段落 | 完成（LIB-R29 的 `from`、`to`；rerun 不變） | `src/pages/item/{chunks.ts,Chapters.tsx,RerunDialog.tsx,ItemPage.tsx}` |

1. **說話密度**：用 `GET /api/items/{id}/cues` 的原始字幕（`source`；沒有時用 `normalized`）在前端計算，不新增後端。**固定用原始字幕、不跟著字幕分頁的顯示模式**：切換原始、校正、譯文時輪廓不會跳動；譯文的字數和原文不同，用它算出來的「說話速度」沒有意義。整段影音切成 240 個區間，每句的字數（不含空白的 code point）平均分到它的時間範圍，區間的值是「字數／秒，依重疊時間加權」（§6.1），再做 1-2-1 平滑；高度依最大值正規化（最高 85%）。原始字幕還沒有時（轉錄未完成）照舊只畫點狀基線；ASR 沒有逐段的進度，所以不畫「轉錄到一半」的輪廓。輪廓是裝飾（底軌在 `aria-hidden` 內），**文字版本是相對的描述**：「最密集的是 MM:SS–MM:SS」（長度約為全長 1/20 的視窗）與「最長的沉默是 MM:SS–MM:SS」（沒有字幕的時間，至少 5 秒；沒有時不寫），放在 visually-hidden 的段落，以 `StatusBand` 新增的選用 `describedBy` 接到 slider 的 `aria-describedby`。不寫「每秒 N 字」這類絕對數字：字數依語言而不同，沒有可比的意義。`ChapterTrack` 多一個 `baseline`，有輪廓時不畫基線。
2. **畫面刻度**：用 `GET /api/items/{id}/frames`（FRM-R10），和畫面分頁共用同一份快取（`items.frames(id)`，frames、note、publish 完成時失效）；frames 步驟 `done` 才讀，404 `no_frames` 當成沒有畫面。`StatusBand` 新增選用的 `marks`（`{at, selected, label}`）：選中的畫面畫 §6.1 的「底軌上方 6px Cue 三角加 1px Ink 邊」，候選畫面畫「底軌下方 1px Pewter 刻度」，兩者形狀不同（三角與直線），不只靠顏色。**刻度不是按鈕**：它們在 `role="slider"` 裡面（slider 的子元素必須是裝飾，放可聚焦的元素會違反 axe 的 nested-interactive），而且一部影音可能有幾十張選中的畫面，每張一個 tab stop 會讓鍵盤使用者要按很多次才到播放器。改成指標在選中畫面的 6px 內（`MARK_SNAP_PX`）時，hover 對齊到那張畫面、顯示它的時間碼與「畫面 N：圖說」（圖說是不可信的文字，只用文字節點，不設 `lang`），點擊跳到那張畫面的時間；離得遠時照原本的點擊位置。候選畫面不對齊（數量多、彼此很近）。可及的版本是畫面分頁（逐張列出、點擊跳播），時間帶的 `aria-describedby` 另外寫「時間帶上方的三角是選中的 N 張畫面，下方的細刻度是其他 M 張候選；「畫面」分頁可以逐張查看並跳到該時間。」。frames 步驟沒有完成（例如只有音訊的內容，§6.1 的特殊情況）時不讀取、不畫。
3. **處理範圍（chunk 的時間範圍）**：`llm_chunks` 只有句號，API 沒有時間，所以後端補 `GET /api/items/{id}/chunks`（LIB-R29，規則與理由見 LIB 規格的待決問題）：最近一次切分（和 rerun 的 `chunks` 對照同一次）的每個 chunk 的 `status`、`start`、`end`（不含開頭的重疊句）與 `current`。前端只在**步驟還沒完成**（running、failed、blocked 等）**而且切分屬於這次執行**（`current`）時，把 chunk 畫成步驟帶的 `segments`（`StatusBand` 原有的選用 props，沒有改 `web/shared`）：`done` 與 `fallback`（驗證失敗後退回原文，LLM-R5）都畫成安靜的「完成」，`running` 是處理中（底軌另外淡淡標出，§6.1 的「處理範圍」圖層，`StatusBand` 原本就依 running／failed 的 segments 畫），`failed` 是失敗，`pending` 是未開始。步驟已完成時照舊整條一個狀態（不畫 chunk 之間的縫，也不把退回的 chunk 標成例外：§6.1 要已完成的帶子保持安靜；退回的段落在步驟面板與來源紀錄看得到）。任何一個 chunk 沒有時間（輸入字幕已清除）時不畫，避免沒畫到的時間看起來像沒有內容；translate 有多個目標語言時同一段時間有多個 chunk，一條帶子畫不下，也不畫。標籤照 §6.1 的狀態表：有失敗的 chunk 時「校正：失敗：第 7 段」，處理中「校正 9/16」（完成數含退回的 chunk），其他情況沿用原本的「校正：處理中」等文字。**文字版本**：每個有 chunk 的步驟一句「校正：第 1–8 段完成（00:00–07:47），第 9 段處理中（07:47–08:45），第 10–16 段未開始（08:45–15:00）。」，和說話密度、畫面的說明放在同一個 `aria-describedby` 段落。chunk 任務完成不發 SSE（同 10.26 第 5 點），所以有 LLM 步驟 `running` 時每 15 秒重新讀取（詳情頁是正在看的頁面，比媒體庫列的 60 秒短；只有一個請求），`stage.status` 與重新連上時失效（`items.chunks(id)`）；沒有任何 LLM 步驟開始過時不讀。處理中的 chunk 沿用 `StatusBand` 既有的「顯影」動畫（§6.1 的「目前的 chunk 用 Ink 顯示『顯影』動畫」；`prefers-reduced-motion: reduce` 時是靜態斜線紋），所以只有處理中的那段會動，不再是整條。
4. **「重新校正這段」**：拖曳選取後的動作列在「複製這段字幕」前面多一個「重新校正這段」，**只在 correct 的 `executor` 是 `api`、而且校正切分過（有時間範圍的 chunk）時顯示**：rerun 的 `chunks` 只在 api 有作用（其他執行方式會整段重跑），沒有切分時換算不出編號；不顯示停用的按鈕。按下後用 `GET /api/items/{id}/chunks?stage=correct&from=&to=`（秒，到毫秒）由伺服器換成編號（重疊規則 `end > from` 且 `start < to` 只寫在後端），再打開既有的重新處理對話框（`RerunDialog` 新增選用的 `chunks`，預填「2–3」這種格式，起點是校正；在對話框把起點改成別的步驟時，沒改過的預填段落會清空，因為編號是校正的切分，換到 segment 或 translate 意義不同，伺服器只檢查編號存不存在），之後的確認、做到哪裡、處理方案、單次覆寫與錯誤顯示都照原本的流程；有指定段落時預估照舊是「無法預估」（10.24 第 2 點）。範圍內沒有 chunk（例如只選到沉默）時 toast「這段沒有已切分的校正段落。」，不打開對話框。rerun 本身沒有改（不新增時間範圍的參數），422 的 `chunks[i]` 訊息照舊顯示在對話框裡。鍵盤使用者沒有範圍選取（10.26 第 3 點），可以直接在重新處理對話框輸入段落編號，編號可以從時間帶的文字版本讀到。

驗證：`ribbon.test.tsx` 的 15 個測試（說話密度的計算、畫面刻度、chunk 的步驟帶與文字版本、「重新校正這段」的流程，頁面與對話框都有 axe）；後端 `chunkspans_test.go` 與 `features/LLM-execution.feature` 的兩個 `@M2` 場景（「The time range of each chunk of the latest split is listed」「A selected time range is turned into the chunks to rerun」）。

### 10.31 設計語言與 NFR-SEC-2 的落差：閱讀字型、閱讀區版面、圖示、收合導覽、Markdown 連結（2026-11-25）

一次唯讀稽核找到 design-language.md §4、§5 與 NFR-SEC-2 中程式偏離規格的五處。逐項重新驗證後都確實偏離，全部修正。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 狀態 | 位置 |
| --- | --- | --- |
| 閱讀字型（§4.1）：Source Serif 4 ＋ Noto Serif TC／SC 以 Fontsource 自架。原本只寫了字型名稱，而且全域的 `* { font-family }` 規則讓 `.note-view` 底下的段落仍是 Barlow | 完成 | `src/notes/{readingFonts.ts,fonts/}`、`src/notes/NoteMarkdown.tsx`、`scripts/fontsource-slim.ts`、`scripts/check-bundle.mjs` |
| 閱讀區版面（§4.3、§5.2）：16px；中文行高 1.8、最寬 38em；其他語言行高 1.6、最寬 66ch。原本是 72ch／1.7 | 完成 | `src/styles/m4.css`（`.note-view`） |
| 圖示（§5.4）：Phosphor Icons Regular，封裝成 `Icon`；導覽、`StatusBadge`、`ErrorCallout`、篩選與檢視 chip 的 × 都改用它 | 完成：沒有剩下的 inline SVG 圖示（時間帶的說話密度 `density.tsx` 是 §6.1 的圖形，不是圖示；底部分頁列照 §8 只有文字） | `src/components/{Icon.tsx,icons.ts,StatusBadge.tsx,ErrorCallout.tsx}`、`src/shell/navIcons.ts`、`scripts/phosphor-regular.ts` |
| 768–1279px 的收合導覽（§8、design-language.md §5.1）：64px 窄側欄只顯示圖示；1280px 以上維持展開，767px 以下維持底部分頁列 | 完成 | `src/shell/{AppShell.tsx,media.ts}`、`src/styles/base.css` |
| Markdown 連結（NFR-SEC-2）：只允許 `http`、`https` 與站內路徑。原本放行 `mailto:`，站內路徑因為 `new URL()` 沒有 base 而被丟掉 | 完成 | `web/shared/src/notes/markdown.ts`（`safeHref`；Client 與 Hub 共用同一份） |
| 字型與圖示的授權聲明（OFL 1.1、MIT） | 完成：`/third-party-notices.txt`（內嵌進 binary），原文取自各套件的 `LICENSE`，Barlow 也一併補上 | `public/third-party-notices.txt`、`scripts/gen-notices.mjs`、`src/notices.test.ts` |

1. **閱讀字型的載入方式**：
   - 字重只用 §4.3 的 400 與 600（標題、粗體與表頭用 600）。拉丁字母另外有斜體；中文沒有斜體，由瀏覽器合成。
   - 中文只用 Fontsource 的 unicode-range 切片（`400.css`、`600.css`，各約 100 片），不用整包的 `chinese-traditional-*.css`（一個字重就 1.3MB）。
   - CJK 字型裡的 latin、latin-ext、cyrillic、vietnamese 切片永遠用不到，因為字型堆疊前面的 Source Serif 4 會先處理這些字。打包前由 Vite 外掛去掉。
   - **字型一律只用 woff2**：支援 es2022 的瀏覽器都支援 woff2，所以 woff 備援也去掉，包含原本的 Barlow。
   - 中文字型的 `@font-face` 宣告本身就很大（unicode-range 清單：TC 74KB gzip、SC 67KB gzip），所以不放進初始 CSS。宣告依筆記的 `lang` 動態載入，沒有 `lang` 時用 `<html lang>`：
     - 拉丁字母一律載入。
     - 繁中載入 TC。`zh`、`zh-Hant`、`zh-TW`、`zh-HK` 等沒有標明简体的中文，都預設為繁中。
     - 简中載入 SC，對應 `zh-Hans`、`zh-CN`、`zh-SG`、`zh-MY`。
     - 日文與韓文不載入中文字型（漢字字形不同），改用 `--cjk` 的系統字型。
   - 載入的只是宣告：瀏覽器要等閱讀區真的用到某個字，才下載那一片。
   - 字型 CSS 只從 Client 的 `src/notes/NoteMarkdown.tsx` 匯入，不放進 `web/shared`，因為 Hub 有自己的風格（§9）。
   - `font-display` 沿用 Fontsource 的 `swap`。
   - `check:bundle` 另外檢查三件事：初始 CSS 沒有閱讀字型的 `@font-face`、dist 只有 woff2、CSS 裡沒有 `data:` 字型（CSP `font-src 'self'` 不變）。
2. **閱讀字型的套用範圍**：§4.1 只列「筆記預覽、字幕閱讀模式」，所以只套用在 `.note-view`，也就是影音詳情的筆記與筆記模板的預覽。
   - 「字幕閱讀模式」目前不存在，留待那個功能自己決定。
   - 字幕句列表是操作用的列表（§6.2），摘要也不在 §4.1 的清單中，兩者都維持介面字型。
   - 字型堆疊依 §4.2 只改 `--family`，不直接寫 `font-family`。简中、日文、韓文的覆寫規則同時寫在 `.note-view:lang(…)` 與 `.note-view :lang(…)`，才能蓋過 `tokens.css` 在每個子元素上重設的 `:lang()`。
3. **行長**：§4.3 寫「中文最多 38 字（38em），英文最多 66 字元」，所以中文用 38em，其他語言用 66ch，判斷依據是 `:lang(zh)`。
4. **圖示的大小**：Phosphor 的每個圖示定義都帶 6 種字重，所以用 Vite 外掛只保留 regular。唯一的例外是 `CheckCircle` 另外保留 fill，因為 §6.4 規定「完成」用實心勾，這比 §5.4 的 Regular 更具體。
   - 圖示一律逐一從 `@phosphor-icons/react/dist/csr/<名稱>` 匯入，共用的放在 `src/components/icons.ts`，導覽的放在 `src/shell/navIcons.ts`。
   - 狀態圖示照 §6.4 的形狀對應：空心圓 `Circle`、半實心圓 `CircleHalf`、時鐘 `Clock`、Agent `Robot`、實心勾 `CheckCircle`（fill）、斜線圓 `Prohibit`、叉號 `X`、驚嘆號 `WarningCircle`、錢包 `Wallet`、問號 `Question`。
   - 與文字一起出現的圖示改為 §5.4 的 16px：`StatusBadge` 原本是 14px，chip 的 × 原本是 14px。
5. **窄側欄的細節**：
   - 頁面名稱留在 DOM 中，平常裁成 1px（不用 `display: none`，accessible name 不變）；hover 或鍵盤焦點時，在右側顯示成 Ink 底的 tooltip。沒有展開動畫，所以 `prefers-reduced-motion` 不需要另外處理。
   - 每個目標 44×40px。
   - 群組名稱（工作、調整、系統）同樣裁成 1px，螢幕閱讀器仍讀得到；畫面上改成群組之間的分隔線（§5.3：分隔線只用在分隔群組）。
   - 品牌字只顯示第一個字母，完整名稱留在連結的 accessible name。
   - 偏好設定（下拉選單）與登出放不下，收進一個圖示按鈕，打開對話框。按鈕名稱是「偏好設定與登出」，不叫「更多」：頁面上的「更多」選單同時可見，螢幕閱讀器會分不出來。
   - 底部與對話框兩組控制項由 `useMediaQuery`（`src/shell/media.ts`）只渲染其中一組，DOM 裡不會有隱藏的重複控制項。
   - 窄側欄沒有手動展開的開關，因為規格沒有要求。
6. **站內路徑**：
   - 允許的形式：以 `/` 開頭，但不是 `//`（protocol-relative 會連到別的網站），也不含反斜線。
   - 拒絕的字元：先拒絕任何控制字元、空白與 DEL，因為 URL 解析器會默默去掉 tab 與換行，`java\tscript:` 會變成 `javascript:`。
   - 絕對網址不帶 base 解析，只放行 `http:` 與 `https:`。
   - `#錨點`、`?query`、`./相對路徑` 一律拒絕，因為 NFR-SEC-2 沒有列。
   - `mailto:` 在網頁上只顯示連結文字。NOTE-R8 寫入 vault 的 Markdown 仍可保留 mailto：那是 Obsidian 的檔案，不經過這個 renderer。
   - 圖片原本就符合「只允許站內產出」：`![](…)` 一律只顯示替代文字，只有 `![[…frame_NNNN.jpg]]` 由 `resolveFrame` 對應到站內的畫面。這次補了測試當作證據。

實測（本機 `npm run build` 與 `check:bundle`）：

- **初始 JS（gzip）**：rebase 前從 283.2KB 增加到 287.0KB（+3.8KB，含 22 個圖示與窄側欄）；併入 master 最新的時間帶切片後是 287.4KB，預算 300KB。導覽圖示如果保留全部 6 種字重，初始 JS 會是 292.5KB，只留 regular 之後才降下來。
- **字型**：dist 共 414 個 woff2，合計 12.6MB（Barlow 4 個、Source Serif 4 共 8 個、Noto Serif TC／SC 的 400 與 600 共 402 片）。dist 從 1.8MB 增加到 14.6MB。
- **binary（NFR-RES-5，< 80MB）**：用 goreleaser 的旗標（`-trimpath -ldflags="-s -w"`）建置，linux/amd64 是 45.1MB，windows/amd64 是 45.7MB；CI 原本的最大值是 32.2MB。
- **Docker image（< 800MB）**：原本 322MB，預計增加同樣的約 13MB。

驗證：新增或修改的測試如下。

- `src/notes/markdown.test.tsx`：XSS 測試字串 39 個，並修改既有的「只允許 http、https、mailto」測試，因為 mailto 不在 NFR-SEC-2 的允許清單中。
- `src/notes/readingFonts.test.tsx`：語言對應、Fontsource CSS 瘦身、字型只從筆記載入。
- `src/styles/reading.test.ts`：讀 m4.css 斷言行高、行長與字重。
- `src/components/icon.test.tsx`：Icon 的屬性、10 種狀態的形狀各不相同（含 axe）、Regular 瘦身。
- `src/shell/navRail.test.tsx`：用 matchMedia 模擬三種寬度，加上 CSS 斷言（64px、目標大小、名稱只裁切不隱藏、沒有動畫），並跑 axe。
- `src/notices.test.ts`：授權聲明與套件一致。

Hub 的 typecheck、lint、測試與 build 也都通過。

### 10.32 真實瀏覽器的自動檢查（Playwright）（2026-11-25）

jsdom 不排版、不算對比、不跑動畫，所以 NFR-CMP-2、A11Y-1～3、I18N-3、RWD-1、PERF-10 原本有一部分只能人工驗收（`docs/manual-acceptance.md` 第 4～9 節），G1（10.31）也留下三件要在真實瀏覽器確認的事。這次把能自動化的部分改成 Playwright 的測試，在 Chromium、Firefox、WebKit 對真正建好的 `notesteme serve` 執行。下面的決定都是「（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）」。

| 項目 | 位置 | 涵蓋 |
| --- | --- | --- |
| 每頁的完整 axe | `e2e/a11y.spec.ts`、`e2e/support/{axe.ts,routes.ts}` | `src/test/a11yRoutes.ts` 的每一頁 × 三個引擎 × 375／768／1280px × 淺色／深色；包含 jsdom 關掉的 `color-contrast` 與 `target-size`；同時檢查沒有水平捲軸 |
| 鍵盤（NFR-A11Y-2） | `e2e/keyboard.spec.ts` | skip link、`G` 系列快捷鍵後焦點在 `<main>`、新增抽屜與 `?` 說明的焦點鎖定與歸還、媒體庫／佇列／設定／Prompt／影音詳情的焦點框（顏色依主題、不被父元素裁掉） |
| reduced-motion 與狀態（NFR-A11Y-3） | `e2e/motion.spec.ts` | `reduce` 時載入後與開抽屜時都沒有進行中的動畫（另有 `no-preference` 的對照組）；狀態標籤都有文字與圖示，不同狀態的圖示不同；時間帶有文字；附灰階截圖 |
| 介面語言（NFR-I18N-3） | `e2e/i18n.spec.ts` | 三種介面語言的 `<html lang>`、金額與日期等於同一個瀏覽器的 `Intl` 輸出、時間碼完全相同、字幕句與筆記帶自己的 `lang` |
| 375px 的三件事（NFR-RWD-1） | `e2e/rwd.spec.ts` | 底部分頁列、查看進度、在總覽處理「需要你處理」、從分頁列的「新增」貼網址到媒體庫出現新項目；全程沒有水平捲軸、目標 ≥ 24px |
| G1 的三件事 | `e2e/shell.spec.ts` | 窄側欄 tooltip 用 `elementFromPoint` 確認沒被蓋住（1000 與 768px）；1000×400、1280×400 的側欄不溢出、可捲到最後一項；繁中筆記只下載 Noto Serif TC 與拉丁字的 woff2，總量有上限 |
| LCP 與捲動（NFR-PERF-10） | `e2e/perf.spec.ts` | 冷載入 `/library` 3 次的 LCP 中位數 < 2 秒；捲到底的長工作與連續掉幀；真實 10,000 列（`@perf10k`）在 browser.yml 的 `perf` job |
| CI | `.github/workflows/browser.yml`、`scripts/e2e-summary.mjs` | 每晚、手動、push 到 master 且動到 `web/**`、`internal/webui/**`、`internal/benchdata/**` 時執行；不在 ci.yml、web.yml 的 PR 路徑裡。每個引擎一個 job，摘要表寫進 job summary，報告、axe 結果、perf JSON 與截圖集上傳成 artifact |

1. **工具與版本**：`@playwright/test` 1.65.0、`@axe-core/playwright` 4.14.0，版本寫死；`playwright-core` 用 `overrides` 固定成同一版。`npm run e2e` 單獨執行，不影響 `npm test` 與 bundle（e2e 不在 `src/` 底下，只進 typecheck 與 lint）。這取代 10.2 第 2 點的「不引入 Playwright」。
2. **受測對象與資料**：
   - 受測的是 `npm run build` 後 `go build` 的 binary（內嵌 dist）；global setup 先確認 `/` 載入的是真的 `/assets/*.js`，不是 placeholder。
   - 資料由 `internal/benchdata` 的 `genlib`（`lib-10k` 的 2%：200 部、10 個頻道，每 97 部有一部 segment 失敗，成為「需要你處理」）加上新的 `e2eseed`（筆記、摘要、章節、畫面、停用的訂閱與三筆項目、成本）產生。登入用固定的測試密碼。
   - 假的 `yt-dlp` 與 `ffmpeg` 放在 serve 的 `PATH` 最前面；SponsorBlock 指到 `127.0.0.1:9`。
3. **不連外部網路（NFR-TEST-1）**：
   - Chromium 與 WebKit 用 `context.route` 擋掉非 127.0.0.1 的請求。
   - Firefox 改用指向不存在的 loopback proxy（`127.0.0.1:9`，127.0.0.1 直連），因為 Playwright 在 Firefox 攔截請求時，axe 會讓內容程序崩潰（見第 12 點）。
   - 三個引擎都用 `request` 事件記錄嘗試連出的網址，附在報告裡。嵌入播放器與縮圖本來就會嘗試連出，不算失敗。
4. **axe 的判定**：
   - serious 與 critical 一律失敗，訊息寫出頁面、引擎、寬度、主題、selector 與 axe 的說明。
   - `color-contrast` 與 `target-size` 必須真的檢查到節點，`inapplicable` 也算失敗。
   - `incomplete`（axe 無法判定，例如文字疊在圖片上）不算失敗，但寫進 `e2e/.out/axe/results.jsonl` 與測試附件。
   - 不進 iframe：嵌入的 YouTube 播放器是跨來源，而且外部請求被擋。
   - 沒有任何排除規則，門檻也沒有放寬。唯一不檢查的格子是第 12 點的 Firefox 引擎限制。
5. **截圖集**：只在 Chromium 產生，每頁 × 3 種寬度 × 淺色／深色的整頁 JPEG（品質 70），上傳成 `e2e-screenshots` artifact（保留 30 天）。三個引擎都截會讓 artifact 太大。用途是 design-language §9 的里程碑對照，見 `docs/manual-acceptance.md` 1.3。
6. **NFR-I18N-3 的解讀**：「不隨語言改變」只指時間碼。日期與金額在三種語言本來就不同，所以斷言的是「等於同一個瀏覽器在該語言的 `Intl` 輸出」，而不是三種語言相同。
7. **NFR-PERF-10 的「不掉幀」**：沿用人工驗收清單第 9 節的寫法，改成可以量的三個條件，加上虛擬化：
   - 捲動期間沒有超過 50ms 的長工作。用 `longtask`，只有 Chromium 支援；其他引擎只用下一條。
   - 沒有連續 3 個以上超過 50ms 的 frame（約 3 個 60Hz frame）。
   - 捲到最後一列。
   - DOM 中的列數少於 100，也少於總數的一半。

   捲動速度是每個 frame 120px（約 2 列，一般滾輪連續捲動的速度）。另外記錄 frame 間隔的 p95 與超過 33.4ms 的比例。

   頁面持續掉幀時，另外量兩組數值寫進備註，供判讀：
   - `reduce` 時的同一頁。
   - 一份同樣列數與列高的靜態清單（基準，沒有 JS、沒有樣式）。

   **WebKit 的捲動未達標，原因還沒有隔離出來**（2026-11-25，依 /goal 由實作者暫定，待 owner 追認）。CI 的 WebKit 捲動 200 列：
   - 頁面：frame 間隔 p95 127～162ms，最長連續掉幀 44～117 個 frame。`reduce` 時也一樣（p95 102～180ms），所以不是動畫造成。
   - 靜態清單的基準：p95 20～27ms，連續掉幀 0。run 45574318360 的 65ms 是診斷 spec 與其他測試同時跑時的值，不算。
   - 同一台 runner 上，Chromium 與 Firefox 都是 p95 17～33ms，不掉幀。

   所以同一個引擎上靜態清單沒問題、媒體庫頁持續掉幀，是頁面在 WebKit 上的問題，不能歸為引擎限制。已經排除的：
   - 逐一隱藏列的各部分（時間帶、縮圖、狀態欄、標題、說明列），沒有明顯改善。
   - 拿掉陰影與濾鏡、背景圖，改用系統字型，也沒有明顯改善。
   - 列的內容全部隱藏時 p50 仍有 63ms，表示每次捲動的 React 重新渲染加上重繪是主要成本。
   - 虛擬列表不用 `flushSync`（`useFlushSync: false`），p95 仍是 147ms，沒有採用。

   CI 的 WebKit 是 Linux 版，沒有 GPU，和 macOS 的 Safari 不同，所以要等真實 Safari 驗證。處理方式：
   - 測試在 Linux 的 WebKit 掉幀時，以具名的 `test.fixme` 標出，不算通過。
   - 數值照樣記錄，摘要表顯示未通過。
   - 真實 Safari 的捲動是人工驗收（`docs/manual-acceptance.md` 第 9 節）。
   - 原因的隔離留給之後；可以從 WebKit 的 profile 著手，本機 WSL 缺 WebKit 的系統函式庫，跑不起來。

   引擎不支援 `largest-contentful-paint` 時，LCP 的測試同樣以具名的 `test.fixme` 標出，不算通過。
8. **10,000 列的資料**：`genlib -profile lib-10k -cues 4`。新增的 `-cues` 旗標只減少每部的字幕句數，媒體庫列表不讀字幕，所以不影響量測，但產生時間和磁碟大幅減少（本機 79 秒、335MB）。只在 `perf` job 跑（Chromium、1 個 worker，不和其他測試搶 CPU）。
9. **字型切片的上限**：繁中筆記一頁的 woff2 上限是 1,500,000 bytes。本機的 Chromium、Firefox 與 CI 的 WebKit 實測都一樣：21 個檔案、761,900 bytes（Barlow 4、Source Serif 4 共 4、Noto Serif TC 13 片）。上限約為實測的 2 倍，保留給字數更多、用到更多切片的筆記；超過代表切片或載入方式退化。
10. **瀏覽器的安裝**：`actions/cache` 依「Playwright 版本 × 引擎」快取 `~/.cache/ms-playwright`。cache miss 時 `npx playwright install --with-deps <引擎>`；cache hit 時只跑 `install-deps`，因為系統套件不在快取裡。
11. **本機**：記憶體有限，一次一個引擎，workers 預設 2。`NOTESTEME_E2E_DATA` 讓資料在多次執行間沿用。`rwd.spec.ts` 會新增影音並重新處理失敗的步驟，跑過之後資料就變了：再跑一次時 RWD 的兩個測試與失敗影音的步驟分頁會失敗，要先刪掉資料目錄。CI 每次都是新資料。
12. **Firefox 的引擎限制**（Playwright 的 Firefox 159、axe 4.14）：axe 執行中，內容程序會 SIGSEGV（signal 11，報告是 `Page crashed`），不是頁面的 JS 例外。
    - **攔截請求時更常發生**：Playwright 在 Firefox 攔截請求時，`/costs` 約四成機率崩潰；不攔截時 10 次 0 次。所以改用 proxy（第 3 點）。
    - **改用 proxy 之後仍會發生**：`/add` 幾乎每次都崩潰，其他頁面零星發生，本機 `/subscriptions/{id}` 約 1～2 成。
    - **和什麼無關**：本機二分過，和單一規則（只跑 `aria-conditional-attr` 會崩，排除它也會崩）、axe 的注入方式、legacy 模式、先用 `getByRole` 或 CSS 等待都無關。同一頁只做大量 `getComputedStyle`、`elementsFromPoint` 則不會崩潰。
    - **處理方式**：只針對 `Page crashed`，在新分頁做同樣的載入與檢查，最多 3 次，每次記在測試的 annotation（`firefox-content-crash`）。連續 3 次都崩潰才以具名的 `test.fixme` 標出，這一頁仍由 Chromium 與 WebKit 以完整規則檢查。其他錯誤照常失敗，也不加排除規則。
    - `waitReady` 用 CSS 加文字比對等 h1 或對話框，等的是和 `getByRole` 同一個元素；其他測試照常用 `getByRole`。

找到並修正的缺陷（每一項都由上面的測試防止回歸）：

| 缺陷 | 找到的檢查 | 修正 |
| --- | --- | --- |
| 窄側欄的 tooltip 被主內容蓋住；很矮的視窗裡側欄被裁掉、捲不到最後一項 | `shell.spec.ts` | 側欄 `overflow-y: auto` 與 `z-index`；tooltip 改成 `position: fixed`，由 `AppShell` 依項目位置設定 `--tip-x`、`--tip-y`（否則會被側欄的捲動裁掉） |
| 章節按鈕的 `aria-label` 和可見文字不一致（WCAG 2.5.3，`label-content-name-mismatch`） | axe | 拿掉 `aria-label`，改用視覺隱藏的「跳到章節」前綴加上可見的章節名與時間碼 |
| 頁面底色（Opal）上的 Signal、Fault 文字對比不到 4.5:1；Prompt 編輯器的變數標示、停用步驟的 `opacity` 造成對比不足 | axe（`color-contrast`） | `--color-signal` 改為 `#1c756b`、`--color-fault` 改為 `#bc3f2c`（Sheet 與 Opal 上都 ≥ 4.5:1，design-language §3.1、§3.3 同步更新）；變數改用主要文字色加底線標示；停用步驟改用虛線外框，不降透明度。`contrast.test.ts` 補上 Opal 與 Booth 的組合 |
| 核取方塊與單選的列小於 24px（WCAG 2.5.8） | axe（`target-size`） | `label.check-row` 最小高度 24px，輸入框 16px |
| 設定頁的寬表格與長指令在 375／768px 會水平捲動，但無法用鍵盤捲動（`scrollable-region-focusable`） | axe | `TableScroll`（`src/pages/settings/shared.tsx`）讓捲動區可聚焦，並以區塊標題命名；Agent 與摘要的 `<pre>` 同樣處理 |
| 成本與訂閱頁的寬資料表在 Firefox 375px 會水平捲動，但捲動區無法用鍵盤聚焦（`scrollable-region-focusable`） | axe（Firefox） | `TableScroll` 移到共用元件（`src/components/TableScroll.tsx`），成本、計價表、訂閱與訂閱項目的表格都改用它，以表格標題命名。回歸測試在 `src/pages/costs/costs.test.tsx` |
| 上一列的 `TableScroll` 以表格標題命名，和所在 `<section>` 同名，成為重複的 region landmark（`landmark-unique`，moderate） | axe（三個引擎） | 捲動區的名稱加上「（可捲動的表格）」，三種語言都有（`common.tableScroll`）；`costs.test.tsx` 斷言 region 名稱不重複 |
| 步驟分頁的步驟名稱是 h3，前面沒有 h2，標題從 h1 跳到 h3（`heading-order`，moderate） | axe（三個引擎） | 步驟清單前加視覺隱藏的 h2；`ItemPage.test.tsx` 斷言標題層級不跳級 |
| 章節的焦點框被列表的 `overflow` 裁掉 | `keyboard.spec.ts` | 列表加內距、拿掉 `outline-offset: -2px` 的覆寫 |
| 成本頁在 375px 出現水平捲軸：表頭裡視覺隱藏的文字是 `position: absolute`，跳出 `overflow-x` 的包裝 | `a11y.spec.ts` 的水平捲軸檢查 | `.data-table-wrap`、`.settings-table-wrap` 加 `position: relative` |
| 捲動 10,000 列有長工作（最長 421ms、237 個；連續 5 個 frame 超過 50ms）：每次捲動都重新渲染所有可視的列，而且 `formatDate` 每次呼叫都新建 `Intl.DateTimeFormat`（profile 中占 1.9 秒） | `perf.spec.ts`（`@perf10k`） | `src/i18n/index.ts` 依語言與選項快取 `Intl` 格式器；`LibraryRow` 改為 `memo`，傳給它的函式改成穩定的。修正後本機：長工作 0 個、frame 間隔 p95 16.8ms。回歸測試：`src/i18n/i18n.test.ts`、`src/pages/library/rowMemo.test.tsx` |

仍然是人工的（`docs/manual-acceptance.md`）：

- 真實的 iOS Safari、Android Chrome 與各瀏覽器的「最新兩個主要版本」（CI 只有 Playwright 內建的版本）。
- 螢幕閱讀器的朗讀。
- 色覺模擬與灰階下的觀感（測試只斷言形狀與文字，並附灰階截圖）。
- 字形的觀感：简中內容是否用簡體字形。
- 實際播放 YouTube。
- 影音詳情的字幕句列表（約 3,000 句）的捲動。

CI 實測：第一次全綠的是 scratch 分支的 run [45580704096](https://github.com/cxyfer/notesteme/actions/runs/45580704096)，2026-11-25，ubuntu-latest。之前的 run 依序找到了上面的缺陷與引擎限制。

- **耗時**：整個 run 10 分 24 秒。各 job 平行：
  - build 1 分 8 秒；
  - e2e：Chromium 4 分 54 秒、Firefox 4 分 29 秒、WebKit 5 分 57 秒；
  - perf 9 分 11 秒，其中產生 10,000 部的資料約 1～2 分鐘。
- **axe**：44 頁 × 3 種寬度 × 淺色／深色，每個引擎 264 次，三個引擎共 792 次。
  - serious 與 critical 都是 0；修正 `landmark-unique` 與 `heading-order` 之後，其他等級也是 0。
  - incomplete：Chromium 與 WebKit 各 66 項，其中 `color-contrast` 42、`label-content-name-mismatch` 12、`aria-hidden-focus` 6、`aria-valid-attr-value` 6。Firefox 126 項，另外多了 `frame-tested` 42（嵌入播放器的 iframe 被擋）以及較多的 `color-contrast`。
  - `color-contrast` 與 `target-size` 在 264 次中都有檢查到節點。
- **Firefox 的崩潰重跑**：`/add` 375px 淺色崩潰 2 次，第 3 次通過；`/subscriptions/{id}` 768px 淺色崩潰 1 次。沒有任何格子變成 fixme。
- **測試數**：Chromium 162 通過、Firefox 162 通過、WebKit 161 通過加 1 個 fixme（第 7 點的捲動）。
- **LCP**（`/library` 冷載入 3 次的中位數，門檻 2 秒）：

  | 引擎與情況 | 中位數 | 樣本 |
  | --- | --- | --- |
  | Chromium，perf job | 420ms | 408、420、444ms |
  | Chromium，e2e job（3 個 worker 同時跑） | 1032ms | 960、1032、1252ms |
  | Chromium，10,000 列 | 420ms | 412、420、424ms |
  | Firefox | 392ms | 354、392、527ms |
  | WebKit | 1328ms | 1250、1328、1577ms |

  LCP 元素都是第一列的標題。三個引擎都支援 `largest-contentful-paint`，沒有 fixme。
- **捲動**：
  - Chromium，perf job，199 列：p95 16.7ms，長工作 0 個，最長連續掉幀 0 個 frame。
  - Chromium，10,000 列：18,247 個 frame，p95 16.8ms，超過 33ms 的 0.1%，最長 67ms，長工作 0 個，最長連續掉幀 1 個 frame，DOM 最多 23 列。
  - Firefox，199 列：p95 17.3ms，最長連續掉幀 0 個 frame。
  - WebKit，199 列：p95 127ms，最長連續掉幀 44 個 frame，**未通過**；靜態清單的基準是 p95 20ms、不掉幀。依第 7 點以具名的 fixme 標出，原因未隔離。
- **本機**（WSL2，開發機，不是 `ref-wsl`），修正前後的 10,000 列：
  - 修正前：長工作 237 個，最長 421ms；連續掉幀 5 個 frame；p95 33.4ms。
  - 修正後：長工作 0 個；p95 16.8ms；最長連續掉幀 1 個 frame。
  - LCP 320ms。

### 10.33 UI 稽核後續（2026-12-01）

一次 UI 稽核在本機預覽與手機寬度下找到的問題，逐項確認後修正。下面的決定 owner 已於 2026-12-01 追認（含佇列量條與手機篩選收合兩項 pages.md 規格變更）。

1. **影音詳情的頻道**：原本顯示內部頻道 ID。`GET /api/items/{id}`（與重跑、取消等回傳 ItemDetail 的路由）加上 `channel_name`（規則同列表：沒有頻道或沒有名稱時省略）；詳情的「頻道」顯示名稱並連到 `/library?channel=<ID>`，名稱與 ID 不同時 ID 放在 `title`。媒體庫的列優先用詳情的名稱（較新），其次是列表的名稱，見 10.27 第 2 點的更正。
2. **時間帶的刻度重疊**：390px 的手機上 37:41 的影片出現「35:0037:41」（最後一個刻度和結尾標籤疊在一起；結尾附近的碰撞和寬度無關，例如 10:05 的 10:00 在桌面也會疊）。完整版改用 `layoutTicks`：量刻度列寬與結尾標籤寬，步距放寬到標籤之間至少 8px（`--space-2`），中間的刻度離 0 或結尾的標籤太近時省略；0 與結尾一律顯示，連這兩個都放不下時只留結尾。量不到寬度（第一次排版前、jsdom）時維持舊的刻度。對齊改用 `--start`／`--mid`／`--end` 類別，不再用 `:first-child`。Client 與 Hub 共用（`web/shared`），見 design-language.md §6.1。
3. **總覽「需要你處理」**：每項原本疊出三、四層「需要你處理」（區塊標題、說明框的類別行、原因）。改成說明框的第一行是影音標題（`ErrorCallout` 新增選用的 `title`，預設行為不變），第二行是「步驟：原因。訊息」，原因本身是「需要你處理」時省略；超出預算不再顯示錯的「稍後會自動重試」。
4. **原因代碼不顯示原文**：總覽、媒體庫的列與影音詳情的步驟共用 `reasonLabel`：已知的錯誤類別與 `awaiting_user` 用字典，認不得的代碼（舊資料、假資料）顯示該狀態的文字（例如「失敗」）。`benchdata` 的假資料改用正式的 `retryable` 與「重試多次仍然失敗。」（原本是不存在的 `transient` 與「benchdata: 模擬失敗」）；已經產生的資料目錄要重建才會更新。
5. **中文與英數之間的空格**：字典的慣例是中英之間加半形空格，但緊貼中文的 placeholder 收到英數值時會黏在一起（「暫停LLM」「依Provider的花費」「把Supadata往前移」）。i18n 加上 `spacestart`／`spaceend` 兩個 formatter（`{{cls, spacestart}}`：值以英數開頭時才在前面補空格），只用在 zh-Hant、zh-Hans 中值可能是英數的 11 個 key；中文值與值的內文不受影響。之後新增這類 placeholder 時要記得標。
6. **佇列的名額**：12×12 的空心方格看起來像缺字的 □。改成固定 160px 的分段量條：使用中是實心滿高（`--state-done`），空位是半高的 `--slot-idle`（原本用 `--density-fill`，深色只有約 1.5:1，太淡；改成在 Sheet／Panel 上至少 3:1），超過 8 段時是連續的比例條；數字仍在旁邊的文字。這是 pages.md §6 的規格變更。
7. **搜尋表單的按鈕對齊**：按鈕的上緣原本用 `font-14 × 1.5` 估計標籤高度，實際行高是 1.6／1.4，按鈕與輸入框的高度也不同。改用 `1lh` 算上緣，輸入框與按鈕都寫明 `block-size: calc(1lh + 12px + 2px)`。WebKit 沒有在本機實測。
8. **視窗高度單位**：`.app`、`.login` 的最小高度改用 `100svh`，sticky 側欄與對話框（Client、Hub）改用 `100dvh`，前一行保留 `100vh` 給舊瀏覽器；已經用 dvh 的三處也補上 `100vh` 的 fallback。
9. **導覽底部的登出**：靠左，和上面「主題」「語言」的標籤對齊（`.button` 預設置中），點擊範圍仍是整列寬。
10. **登入頁的自動聚焦**：只在主要指標是滑鼠或觸控板（`(hover: hover) and (pointer: fine)`）時自動聚焦密碼欄，觸控裝置不會一進頁面就彈出鍵盤。
11. **theme-color**：Client 與 Hub 的 `index.html` 加上淺色／深色兩個 `theme-color`，值是各自 tokens 的 Opal／Booth（`--surface-app`）；手動選主題時 `applyTheme` 改寫它們的 `media`。manifest 的 `theme_color` 維持 Ink（icon 底色，owner 2026-12-01 決定）。
12. **手機的篩選列**：依 design-language.md §8.1，767px 以下篩選列收成一個「篩選（N）」按鈕（N 不含標題搜尋），搜尋欄與已套用的條件仍顯示。窄螢幕上媒體庫的其他堆疊（搜尋提示、儲存的檢視、選取列、長度放到標題下方）不在這次範圍。

真實瀏覽器的檢查在 `web/client/e2e/layout.spec.ts`：搜尋表單的按鈕對齊（1280／375px）、詳情的頻道連結、導覽底部的登出靠左、375px 的時間刻度間距至少 8px、窄螢幕的篩選按鈕真的會收合。本機跑過 Chromium 與 Firefox；WebKit 在本機缺系統函式庫無法啟動，第一次執行會在 browser.yml。

### 10.34 中繼資料不用「A · B · C」串接；頁首動作靠右（2026-12-01）

一次稽核找到兩類與設計文件不一致的地方。owner 在 2026-12-01 決定兩條原則：中繼資料依 design-language.md §8，頁首動作放在標題列右側。逐處的寫法、範圍（訂閱詳情、字幕搜尋、Hub 影片頁也一併修改；Hub 的 `kindLabel` 等沒有修改）與佇列頁首的調整原本由實作者暫定。2026-12-01，owner 委託 advisor 驗證，結果：

- 中繼資料的改寫：通過。
- 範圍擴充與例外清單：通過。`web/client`、`web/hub`、`web/shared` 的非測試原始碼中，除第 1 點「沒有改的」所列例外，沒有「 · 」串接（`usePageTitle` 參數中的「id · 頁面」「分區 · 設定」屬於分頁標題）。
- 有改動的六頁的頁首動作：通過。1280、768、375px 的繁體中文介面中，按鈕與標題同一行並靠右；320px 的繁體中文介面中，佇列換到標題下面一行，仍靠右。英文介面 375px 與 320px 的佇列，兩個項目放不下一行時，`.page__actions` 佔滿整行，裡面換行後靠左（它沒有 `justify-content`）。
- 影音詳情與 Prompt 編輯頁：沒有涵蓋，見第 3 點。

1. **中繼資料**：依 [design-language.md §8](design-language.md#8-取捨紀錄對照常見套版樣式的修正)，項目的中繼資料改成有名稱的欄位（「標籤：值」，同一行多個欄位用「；」分開）或自然語句；名稱列放識別名稱，停用時寫成「id（已停用）」；其他事實各自一行。分隔符號與標籤都在字典中；只有值要做成連結或 `<code>` 時，才在 JSX 中把元素接在字典的標籤（如「來源：」「對象：」）或整句（如頻道標題的「（{{key}}）」）後面。改動的地方：
   - 設定 › 服務與金鑰的 provider 列：「LLM · anthropic · 內建」→「種類：LLM；類型：anthropic；來源：內建」（10.25 第 2 點已更正）。
   - 通知端點列：「phone · ntfy · 已停用」→ 名稱「phone（已停用）」，下面一行「類型：ntfy」。ntfy、Discord 這類具體實作與 provider 列的 anthropic 同一層，所以通知端點表單的欄位名稱 `settings.notify.kindLabel` 也從「種類」改成「類型」；「種類」只留給 LLM／ASR 這類類別。
   - 最近的通知的狀態欄：「已放棄 · 嘗試 6 次 · HTTP 500」→「已放棄，嘗試 6 次：HTTP 500」（另有只有次數、只有錯誤的句型）。
   - 彙整列：「morning · 每天 08:00（Asia/Taipei）」與「只有訂閱帶進來的影音 · 送到 ops」→ 名稱「morning」，排程、範圍、「送到 ops」各一行。
   - 系統告警：「從…起，已持續… · `/data`」→ 時間一行、「對象：`/data`」一行。
   - 術語候選（頻道詞彙表）與術語審核：「時間 · 來源影音 · 已接受為…」→「提出於 <時間>」「來源：<影音>」（頻道詞彙表只有「來源影音」連結）與決定結果各一行；審核的頻道標題「頻道 · youtube:UC…」→「頻道（youtube:UC…）」。
   - 訂閱詳情的「平台」：「YouTube · 頻道」→ 拆成「平台」與「種類」兩個欄位。
   - 字幕搜尋結果：「en · 校正」→「校正（en）」。
   - Hub 影片頁標題下：「youtube:abc123 · 頻道名稱」→「影片 ID」「頻道」兩個欄位（`facts`），與 Client 分享對話框的「影片 ID」、Hub 的「頻道 ID」「版本 ID」用語一致。

   **沒有改的**：分頁標題（`usePageTitle` 的「頁 · Notesteme」是標題慣例，不是項目的中繼資料）；Hub 的版本名稱 `kindLabel`（「字幕 · 校正 · en」，當作標題、連結與頁面標題使用）與 Client 分享到 Hub 對話框中對應的版本名稱，這些是一個東西的名字，不是並列的事實，要改需另外決定；筆記 Markdown 的章節標題「## 標題 · [時間](連結)」是輸出格式（NOTE 規格），不是 UI。
2. **頁首動作**：頁面層級的動作放在標題列右側的 `.page__actions`（沒有涵蓋的頁面見第 3 點），窄螢幕放不下時換行（[pages.md](pages.md) 開頭的規則）。處理方案、Prompt 庫、字幕樣式、筆記模板、垃圾桶原本把按鈕緊接在 h1 後面，改成包在 `.page__actions` 中；佇列原本靠「Agent 同時認領上限」那段文字的 `margin-left: auto` 推到右邊，讀不到這個設定時「暫停佇列」就緊接在 h1 後面，現在兩者一起放進 `.page__actions`。佇列「失敗的任務」的 h2 列是區塊標題，不是頁首，不在這條規則內；媒體庫標題旁的總數不是動作。測試：`src/test/pageHead.ts` 的 `expectHeaderAction`，在六頁的既有測試中各檢查一次。
3. **沒有涵蓋**（程式沒有改）：
   - 影音詳情用 `.item__head`／`.item__actions`，不是 `.page__actions`。標題與按鈕放不下同一行時，按鈕換到標題下面並靠左（`.item__head` 會換行，`.item__actions` 沒有 `margin-left: auto`）；標題較長時，1280px 與 768px 都會這樣。換行後是否改成靠右：**待 owner 決定**。
   - Prompt 編輯頁的 `.page__actions` 放在 `.version-bar`（版本列）右側，與 [pages.md](pages.md) §7 的線框一致，不在標題列。

### 10.35 登入頁的 Liquid Glass（Client 與 Hub）（2026-12-01）

owner 於 2026-12-01 選定 Liquid Glass 方向，並核准登入頁的 mockup。範圍只有 Client 與 Hub 的登入頁；規則記在 design-language.md §5.6，頁面規格在 pages.md §13、§14。

**owner 的決定（已確認）**

1. 背景用產品自己的時間帶，不用抽象的色塊。
2. 圓角照 mockup：玻璃卡片 36px，支援 `corner-shape: squircle` 時 56px；欄位與按鈕是膠囊形（999px）。
3. 卡片邊緣有跟著指標的柔光；觸控（coarse 指標）與 `prefers-reduced-motion` 時不畫。
4. 範圍只有 Client 與 Hub 的登入頁。之後其他固定的外框分批改；捲動的列表列一律不用玻璃（PERF-10）。

**實作**

- **共用元件**：`web/shared/src/LoginBackdrop.tsx` 把 mockup 的 `drawRibbon()` 改寫成 React＋SVG。
  - 資料固定，用固定種子的亂數，不呼叫 API。
  - 純裝飾：`aria-hidden`、不能聚焦、不接收指標事件。
  - viewBox 等於 ResizeObserver 量到的像素大小，所以文字與三角形不會被拉伸。
  - Client 與 Hub 都以檔案路徑 lazy 載入。這個 chunk 讀取失敗時不畫背景，登入頁照常顯示（原本整頁換成路由的「Something went wrong!」）；登入頁本身的 chunk 與其他 lazy route 的處理不變。
- **其他共用檔案**：
  - `login-glass.css`：版面、玻璃、欄位、膠囊按鈕、各種退路。
  - `loginGlow.ts`：柔光的座標直接寫進 CSS 變數，不經過 React state。
- **取代舊元件**：Client 舊的 `LoginRibbon`（淡化的 `StatusBand`）已移除。
- **Client 的初始 JS**：登入頁新增的程式讓初始 JS 從 288.9 KB 增加到 290.5 KB，所以登入頁改成 lazy route（同總覽、媒體庫）。改完後是 288.6 KB／300 KB，「顯示密碼」的圖示也跟著登入頁的 chunk 載入。Hub 的初始 JS 是 164.0 KB（原本 163.1 KB）。
- **與 mockup 不同的地方**：
  - **玻璃的填色比 mockup 厚**：淺色 0.62 → 0.78，深色 0.64 → 0.84。`backdrop-filter` 拿掉了 `brightness()`（深色會把背後的亮色再提亮）。原因：mockup 的對比是算在模糊後的波形上，這次要求以實際背景中最壞的顏色計算。
    - 最壞的顏色：淺色是 Ink 的步驟帶；深色是 Paper 的步驟帶與 Cue 的播放頭。
    - 計算方式：不算模糊。`saturate(1.6)` 在 sRGB 與 linearRGB 各算一次，取較差的值。深色的指標柔光用一般疊色估上限。
    - 在 mockup 的填色下，Pewter／Fault 只有約 2.4:1，Pewter Dim／Fault Lit 只有約 1.5～1.8:1。
  - **玻璃上的文字色另外加深**：次要文字與錯誤文字改用 `--on-glass-secondary`、`--on-glass-failed`（淺色更深，深色更亮）。
  - **欄位邊框**：用 Pewter／Pewter Dim 的實線（≥ 3:1），不用 mockup 的 14% 淡邊。
  - **焦點框**：欄位的焦點框改用 outline 畫（mockup 是 box-shadow），強制色彩模式下也看得到。
  - **停用的主要按鈕**（鎖定倒數、送出中）：mockup 是半透明的 Ink 底加 Sheet 字。這裡改成玻璃欄位的底色、`--glass-edge` 邊框、`--on-glass-secondary` 字，倒數秒數的對比 ≥ 4.5:1；不用全站 `.button:disabled` 的半透明。
  - **「顯示密碼」按下後焦點留在切換鈕上**：mockup 會把焦點移回密碼欄。留在切換鈕上，螢幕閱讀器才會讀出 `aria-pressed` 的新狀態。
  - **訊息列用 `role="alert"`**：mockup 是 `aria-live="polite"`。送出後的錯誤立即朗讀；每次失敗重新掛載，同樣的訊息再出現時也會再讀一次。
- **對比**：`src/styles/contrast.test.ts` 從 CSS 讀出實際的值計算，算法在 `web/shared/src/glassContrast.ts`。下表是最低值。

| 組合（門檻） | Client 淺色 | Client 深色 | Hub 淺色 | Hub 深色 |
|---|---|---|---|---|
| 主要文字於玻璃（4.5） | 9.05 | 6.56 | 8.44 | 6.61 |
| `--on-glass-secondary` 於玻璃（4.5） | 5.18 | 5.10 | 5.61 | 5.12 |
| `--on-glass-failed` 於玻璃（4.5） | 4.79 | 4.89 | 5.07 | 4.96 |
| 主要文字於欄位／玻璃按鈕（4.5） | 12.23 | 10.41 | 11.28 | 10.48 |
| `--on-glass-secondary` 於欄位（倒數按鈕、顯示密碼）（4.5） | 7.00 | 8.10 | 7.50 | 8.11 |
| `--glass-edge` 於玻璃（3） | 3.53 | 3.09 | 4.05 | 3.19 |
| 焦點框於玻璃（3） | 9.05 | 5.13 | 8.44 | 3.74 |

  不透明的退路（Sheet／Panel）上全部 ≥ 5.4。

- **偏好設定**：
  - `prefers-reduced-transparency` 或不支援 `backdrop-filter`：改用不透明的 Sheet／Panel。
  - `prefers-reduced-motion`：不畫柔光，轉場立即完成。
  - 強制色彩：拿掉背景與光影。
  - `corner-shape` 放在 `@supports` 裡；backdrop-filter 有 `-webkit-` 前綴。
  - 手機版的 `34dvh` 前一行有 `34vh` 的 fallback（Client 與 Hub 的 `src/styles/viewport.test.ts` 一併掃 `web/shared/src`，任何數值的 dvh／svh 前面都要有同屬性的 vh）。
  - 不載入外部字型，時間軸的數字用 app 已有的 Barlow Semi Condensed 600。
- **Hub**：內容與行為不變，都放進玻璃卡片：登入方式列表、讀取中、錯誤、空狀態、「你已經以 … 登入」、不依 email 合併的說明、下架申請的連結。時間帶畫在頂端列與頁尾之間的內容區。
  - `.login` 不是整個視窗，而且共用的 `login-glass.css` 有 `overflow: hidden`：Hub 改成 `overflow: visible`（`.main .login`，因為 `hub.css` 較晚載入），卡片的落影（往下約 68px）不會在盒子底緣被切成一條硬邊。桌面上下各留 72px，手機只加下方的 72px，播放頭在卡片外露出一段後停在 `.login` 的邊緣。
  - 手機與否以視窗寬度判斷（`matchMedia('(max-width: 520px)')`，與 CSS 的 `@media` 相同）：Hub 的 `.main` 有左右留白、桌面有傳統捲軸時，容器寬度比視窗窄，不再出現「背景用手機配置、卡片用桌面配置」。
  - 手機配置的時間帶中線讀 `.login` 實際算出的 `padding-top`（`34dvh`），所以 Client 與 Hub 的卡片上緣都對齊時間帶中線；視窗 `resize`（含網址列伸縮改變 dvh）時重新量。
- **訊息列**：事先保留兩行高度（48px）。en、zh-Hans 的鎖定訊息與網路錯誤會折成兩行，只保留一行時卡片會在訊息出現時長高。代價是欄位與按鈕之間比 mockup 多 24px 的空白。
  - 320px 時卡片仍會跳動：en 的網路錯誤、伺服器回的「尚未設定登入密碼」（zh 與 en 都是）會折成三行，卡片長高 24px（Chromium 與 Firefox 實測；360px 以上都在兩行內）。保留高度維持 48px，不為最窄的寬度讓所有寬度多 24px 空白。
- **鎖定訊息帶秒數**：「連續失敗太多次，登入暫停 N 秒。」N 是鎖定當下的 `retry_after_s`，之後不變，所以 `role="alert"` 只朗讀一次。停用的按鈕不在 Tab 順序裡，只把秒數放在按鈕上時，鍵盤與螢幕閱讀器使用者聽不到要等多久。英文分單複數（`login.lockedNotice_one`／`_other`）：1 秒是「1 second」。
- **窄螢幕**（2026-12-01 修正）：`.login` 是沒有 `grid-template-columns` 的 grid，欄寬取內容的 min-content（密碼欄的固有寬度），OIDC 按鈕又不折行（`white-space: nowrap`）。卡片因此比視窗寬，右側被 `overflow: hidden` 切掉：Chromium 在 320～360px 且啟用 OIDC 時、Firefox 在 320～340px（沒有 OIDC 也會），主機名稱長的時候 390px 也會。
  - 修正（`login-glass.css`，只在 `.login` 底下）：`grid-template-columns: minmax(0, 1fr)`；外框按鈕折行，沒有斷點的主機名稱也斷開（`overflow-wrap: anywhere`）。主機名稱不用省略號截斷：使用者要看得到自己要登入哪裡。
  - 驗證：Chromium 與 Firefox，320／360／375／390px × zh-Hant／zh-Hans／en × 沒有 OIDC、accounts.google.com、login.microsoftonline.com、sso.auth.mycompany-internal.example.com。卡片都在視窗內、左右留白相同，「顯示密碼」完整，沒有水平捲軸，按鈕文字都在按鈕內。單行的按鈕仍是 48px；1280px 的卡片仍是 392px。Hub 的登入頁沒有這個問題，修正前後的截圖逐像素相同。
  - e2e：`web/client/e2e/layout.spec.ts` 的 320px（以 `page.route` 模擬 `/api/auth/methods` 啟用 OIDC，主機 login.microsoftonline.com），本機 Chromium 與 Firefox 通過。

**owner 委託 advisor 驗證（2026-12-01）：mockup 有，但這次沒有明確要求的行為變更**

以下五項與 design-language.md §5.6 由 owner 委託 advisor 驗證，實質上都通過。這是 advisor 的驗證結果，不代表 owner 已經同意。

1. **錯誤改成欄位下方的訊息列**：不再用錯誤說明框（`ErrorCallout`）。訊息列事先保留兩行高度；320px 時少數訊息折成三行，卡片長高 24px（見上面的「訊息列」）。
   - 密碼錯誤時，密碼欄標 `aria-invalid`，以 `aria-describedby` 連到訊息列。
   - 網路錯誤與 5xx 也顯示在這裡，內容是一般的錯誤說明。
2. **「顯示密碼」切換鈕**：只在登入頁，在本地實作，`TextField` 的預設不變。名稱固定，狀態用 `aria-pressed` 表示。
3. **隱藏的帳號欄**：`autocomplete="username"`，固定值 `notesteme`，讓密碼管理器能存下並自動填入。
4. **鎖定倒數改到按鈕上**：停用的按鈕顯示「N 秒後可再試」。
   - 訊息改成「連續失敗太多次，登入暫停 N 秒。」（`login.lockedNotice`）：N 是鎖定當下的秒數、之後不變，只宣告一次，不每秒朗讀。
   - 原本的 `login.locked`（「請在 N 秒後再試」，跟著倒數更新）仍給設定頁的修改密碼用。
5. **登入頁改成 lazy route**：為了守住初始 JS 的預算。第一次打開登入頁會多讀一個小 chunk。
   - chunk 讀取失敗時的處理與其他 lazy route 相同：自動重新載入一次，仍失敗就顯示路由預設的英文錯誤畫面。

**驗證結果（owner 委託 advisor，2026-12-01）**

- 通過：訊息列、「顯示密碼」切換鈕、隱藏的帳號欄、按鈕上的倒數、lazy 的登入頁、design-language.md §5.6。
- Chromium 模擬，Client 與 Hub 都通過：強制色彩、觸控、`prefers-reduced-transparency`、`prefers-reduced-motion`。
- 瀏覽器 e2e：`layout.spec.ts` 的 320px 登入頁在本機 Chromium、Firefox 通過（見上面的「窄螢幕」）。
- 還沒有測：Firefox、WebKit 與 Safari 的 `corner-shape`、`backdrop-filter` 呈現（本機 Firefox 截圖中玻璃後面的時間帶沒有模糊，原因未確認）、真正的 Windows 高對比、螢幕閱讀器、密碼管理器的儲存與自動填入。
