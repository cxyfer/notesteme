# Notesteme

[![CI](https://github.com/cxyfer/notesteme/actions/workflows/ci.yml/badge.svg)](https://github.com/cxyfer/notesteme/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/cxyfer/notesteme)](https://github.com/cxyfer/notesteme/releases)

[English](README.md) | **繁體中文**

Notesteme 是自行架設的服務，把影音（YouTube、Bilibili、Podcast、本機檔案）與獨立字幕檔轉成潤飾字幕與筆記。流程分成兩段：

- **確定性 workflow**：下載、取得字幕、轉錄、輸出。不需要 Agent，可以排程、重試、續跑。
- **LLM 步驟**：斷句、校正、翻譯、校對潤飾、選圖、寫筆記。可以用內建 API 執行，也可以透過 MCP 交給 Agent（含 `segment`、`correct`、`translate` 與 `proofread` 任務）。

完整的目標、範圍與里程碑見 [`docs/plan.md`](docs/plan.md)。

> [!NOTE]
> **目前是 v0.2.2，屬於初期版本**：M1～M5 的後端、Client Web UI 與 Hub（含字幕翻譯、校對潤飾、`sub:` 獨立字幕工作流與 DB 管理的 API provider，schema 40）已實作，自動化驗收場景在 CI 上執行；需要真實平台、真實 LLM 與 ASR 服務、實機的人工驗收尚未完成，API 與設定在 1.0 之前可能改變。進度與已知限制見 [`docs/handoff.md`](docs/handoff.md)。

## 功能

- **匯入**：YouTube、Bilibili、Podcast RSS、本機影音（上傳或 inbox 資料夾）與獨立字幕檔（`.srt`、`.vtt`、`.ass`、`.ssa`，`sub:...` 項目），並支援事後補掛影音（`attach-media`）與時間軸對齊（位移或 `ffmpeg silencedetect`）。平台字幕軌依你設定的語言順序挑選；沒有合適的時，依序嘗試 fallback 來源（Supadata、ASR），它們的結果要通過品質檢查（語言、純音樂、涵蓋率、重複句）才會採用。平台字幕軌不做品質檢查；付費來源的結果因涵蓋率或重複句被拒、又沒有其他來源可用時，仍會採用。失敗時會給出分類過的原因與修正方式。
- **字幕與 ASR**：取得平台字幕，沒有時透過內建 Groq、OpenAI `whisper-1`，設定檔或 DB 管理的 Mistral Voxtral 與自訂 `openai-compatible` provider，或設定檔定義的本機 `command` provider 進行 ASR 轉錄（支援依來源區分的模型範圍與 `/models` 動態查詢）。輸出 SRT、雙語 SRT、VTT、ASS（雙語、可設樣式）、TXT 與 cues JSON，也可以把在外部編輯過的字幕匯入成新版本。時間戳取自來源，不由 LLM 產生。
- **LLM 處理**：斷句、校正、句群翻譯（選配單次呼叫 `reflect` 反思翻譯）、雙語對照校對（`proofread`）與中文繁簡轉換（OpenCC）；prompt 可切換（Playground 試跑與比較支援 `segment`、`correct`、`translate` 與 `proofread`），支援 DB 管理的 API provider 與依步驟分別設定模型、Batch API（含 `proofread`）與 prompt caching。
- **筆記**：自動章節、SponsorBlock 標記、關鍵畫面擷取與選圖、筆記模板，可輸出到 vault（檔案系統或 git）並觸發 hook。
- **訂閱與維運**：頻道、播放清單與合集的訂閱與排程，OPML 與 Google Takeout 匯入，摘要與每日／每週彙整通知，成本估算與預算，Batch API，字幕全文搜尋，每日備份與還原。
- **Web UI**：媒體庫、影音詳情（含 `proofread-diff` 初譯／校對差異檢視、`reflection` 反思說明與獨立字幕補掛媒體對話框）、任務佇列、Prompt 庫、處理方案、字幕樣式（含合成畫布與彈窗樣式預覽）、筆記模板、訂閱、成本與設定（提供 DB 管理 API provider 與依範圍篩選的模型選擇器）。支援繁體中文、簡體中文與英文，有淺色與深色主題，內嵌在 binary 裡。
- **CLI 與 MCP**：CLI 涵蓋 Web UI 的大部分功能。MCP 是給 Agent 用的較窄子集：新增影音、查詢影音與字幕、匯入編輯過的字幕、關鍵畫面、筆記、搜尋、列出與建立訂閱、繼續暫停的影音，以及領取、延長、提交與釋放 LLM 任務（`segment`、`correct`、`translate`、`proofread`、`chapters`、`note`、`note_map`、`summary`）；不能修改或刪除訂閱，也不能管理設定。MCP 提供 stdio（`notesteme mcp`）與 Streamable HTTP（`/mcp`，bearer token）兩種方式。
- **Hub**：獨立的 `notesteme-hub` 服務，用來分享校對後的字幕與筆記，並保留完整的來源紀錄（模型、prompt 版本、語言）。提供 OAuth 登入、權限、投票與檢舉、下架申請與自己的 MCP，使用 Postgres 與 S3 相容儲存。Client 不需要 Hub 也能完整運作。
- **部署**：`linux/amd64` 與 `linux/arm64` 的 Docker image，並附 Client（local 與 VPS profile）與 Hub 的 Compose 檔。

| 平台 | 探索新內容 | 字幕 | 媒體 |
|---|---|---|---|
| YouTube | RSS、Supadata、`yt-dlp --flat-playlist` | 人工字幕、自動字幕、Supadata、ASR | yt-dlp |
| Bilibili | `yt-dlp`、選配 RSSHub | CC 字幕；AI 字幕需登入 cookie；ASR | yt-dlp |
| Podcast RSS | RSS | `<podcast:transcript>`、ASR | 直接 HTTP 下載 |
| 本機檔案 | inbox 資料夾、上傳 | 外掛字幕檔、內嵌字幕軌、ASR | 本機 |
| 獨立字幕檔（`sub:...`） | inbox 資料夾、上傳、本機路徑 | `.srt`、`.vtt`、`.ass`、`.ssa` | 可事後補掛影音並對齊時間軸 |

## CLI

同一個 binary 提供 server 與 CLI；`ingest`、`items` 等子命令依資料目錄的鎖自動選模式：沒有 server 持有資料目錄時由 CLI 自己執行（獨立模式），否則經由 server 的本機 socket；也可用 `--server`、`--token` 連到遠端 server。

```bash
notesteme serve                          # 啟動 server
notesteme ingest <url|ref|path> --wait   # 新增影音並等到完成
notesteme items ls                       # 列出影音
notesteme export <item> --format srt --out out.srt
notesteme doctor                         # 檢查 yt-dlp、ffmpeg 等外部工具與設定
notesteme --help                         # 完整子命令與旗標
```

| 子命令 | 說明 |
|---|---|
| `serve` | 啟動 server |
| `ingest` | 新增影音（`--profile`、`--until`、`--wait`、`--timeout`） |
| `items` | `ls`、`show`、`rerun [--from <stage>]`（省略 `--from` 自動從第一個 `pending` 步驟續跑）、`attach-media`（`--offset-ms`、`--align-silence`）、`continue`、`rm`（`--purge`、`--delete-outputs`）、`restore` |
| `trash` | `ls`、`empty` |
| `export` | 輸出字幕：`srt`、`bilingual-srt`、`vtt`、`txt`、`ass`、`cues-json`，或匯出 `bundle`（`--lang`、`--variant`、`--style`、`--out`） |
| `import` | 匯入外部編輯過的字幕為 `edited` 版本，或匯入 bundle |
| `frames`、`note` | 讀取關鍵畫面與產生的筆記 |
| `search` | 字幕全文搜尋 |
| `subs` | 訂閱：`ls`、`add`、`show`、`preview`、`check`、`rm`、`import` |
| `notifiers` | `ls`、`test` |
| `hub` | `share` 到 Hub、`import` Hub 的版本、`status` |
| `config` | 以 YAML `export`、`import` 由 DB 管理的設定 |
| `tokens` | `create`、`ls`、`revoke`、`rotate`，管理 API token |
| `secrets`、`password` | `secrets rotate-key`、`reset`；`password set` |
| `mcp` | 在 stdio 上執行 MCP server |
| `tools` | `update` yt-dlp |
| `backup`、`restore` | DB 快照與還原 |
| `doctor`、`deploy-check` | 檢查外部工具、設定與 VPS 部署 |

結束碼：`0` 成功、`1` 執行錯誤、`2` 參數錯誤、`3` 需要使用者處理、`4` 等待中。

## 快速開始（Docker）

Image 發布在 GHCR，支援 `linux/amd64` 與 `linux/arm64`，內含 ffmpeg（含 libass）、yt-dlp 與 Deno。

### Docker Compose

```bash
cd deploy/docker
cp .env.example .env
# 編輯 .env：填入 NOTESTEME_MASTER_KEY（可用 openssl rand -base64 32 產生）與 NOTESTEME_PASSWORD
docker compose up -d
curl -fsS http://127.0.0.1:8080/readyz
```

要從原始碼建置 image，改用 `docker compose up -d --build`。

### docker run

```bash
docker run -d --name notesteme \
  -e NOTESTEME_MASTER_KEY="$(openssl rand -base64 32)" \
  -e NOTESTEME_PASSWORD='change-me' \
  -v notesteme-data:/data \
  -p 127.0.0.1:8080:8080 \
  ghcr.io/cxyfer/notesteme:latest
```

> [!IMPORTANT]
> 請另外保存 `NOTESTEME_MASTER_KEY`。它用來加密 DB 中的資料金鑰，不在備份內；之後每次啟動都必須提供同一把。

### Image 與 tag

| Image | 內容 |
|---|---|
| `ghcr.io/cxyfer/notesteme` | Client（上面的 server 與 CLI） |
| `ghcr.io/cxyfer/notesteme-hub` | Hub，部署方式見 [docs/hub-deployment.md](docs/hub-deployment.md) |

| Tag | 指向 |
|---|---|
| `X.Y.Z` | `vX.Y.Z` 或 `vX.Y.Z-rc.N` tag（完整版本號） |
| `latest` | 已發布的最高正式版；`-rc.N` 與較舊版本的 tag 不會移動它 |
| `X.Y` | 該 minor 系列中已發布的最高正式版 |

> [!NOTE]
> image 只在推送 `v*` tag 時建置，合併到 `master` 不會產生 image。

### 原生 binary

[GitHub Releases](https://github.com/cxyfer/notesteme/releases) 附有 `notesteme`（Linux amd64／arm64、Windows amd64、macOS arm64）與 `notesteme-hub`（Linux amd64／arm64）的壓縮檔及 `checksums.txt`。`notesteme` 執行 pipeline 需要自行安裝 `yt-dlp`、`ffmpeg`、`deno`。

### 自行建置 image

```bash
docker build -f deploy/docker/Dockerfile -t notesteme .
deploy/docker/smoke-test.sh notesteme   # 冒煙測試
```

Hub（`notesteme-hub`，Postgres＋S3 相容儲存）的部署是另一份 compose（`deploy/docker/compose.hub.yaml`，`hub` profile），步驟、備份與還原見 [docs/hub-deployment.md](docs/hub-deployment.md)。

可用的 build arg：

| Build arg | 預設 | 說明 |
|---|---|---|
| `VERSION` | `dev` | `notesteme --version` 顯示的版本 |
| `GO_VERSION` | `1.26.11` | 建置用的 Go 版本（與 go.mod 的 `toolchain` 一致） |
| `DENO_VERSION` | `2.9.8` | Deno 版本 |
| `YTDLP_VERSION` | 空（最新版） | 固定 yt-dlp 版本，例如 `2026.10.26` |

## 設定

設定的優先順序：**環境變數 > 設定檔 > 內建預設值**（[ADR-0013](docs/adr/0013-config-sources-and-secrets.md)）。

### 環境變數

| 變數 | 預設（原生 binary） | Image 內的值 | 說明 |
|---|---|---|---|
| `NOTESTEME_MASTER_KEY` | 無，**必填** | — | 加密資料金鑰的 master key。32 bytes 的 base64 直接作為金鑰，其他字串以 argon2id 推導 |
| `NOTESTEME_PASSWORD` | 無 | — | 登入密碼。只在 DB 還沒有密碼時（第一次啟動）寫入，之後會被忽略 |
| `NOTESTEME_LISTEN` | `127.0.0.1:8080` | `0.0.0.0:8080` | HTTP 監聽位址 |
| `NOTESTEME_DATA` | `/data` | `/data` | 資料目錄（DB、鎖檔、暫存），權限固定為 `0700` |
| `NOTESTEME_CONFIG` | `/config/notesteme.yaml` | `/config/notesteme.yaml` | 設定檔路徑；檔案不存在時視為沒有設定檔 |
| `NOTESTEME_YTDLP` | 無 | — | 指定 yt-dlp 的路徑 |
| `NOTESTEME_FFMPEG` | 無 | — | 指定 ffmpeg 的路徑 |

外部工具的尋找順序：設定檔 `tools` → 環境變數 → `PATH`。

### 設定檔

設定檔只放基礎設定；處理方案、prompt 等由 DB 管理的設定寫在設定檔時會拒絕啟動。

```yaml
listen: 0.0.0.0:8080
data: /data
# 連線來自這些位址時，登入鎖定改看 X-Forwarded-For。
# 環境變數 NOTESTEME_TRUSTED_PROXIES（逗號分隔）會與這裡取聯集；compose 預設信任 vps profile 的 caddy。
trusted_proxies:
  - 172.18.0.0/16
tools:
  yt-dlp: /opt/yt-dlp/bin/yt-dlp
  ffmpeg: /usr/bin/ffmpeg
```

### Volume

| 路徑 | 內容 |
|---|---|
| `/data` | DB、產出、媒體快取、暫存 |
| `/config` | 設定檔（選用，可唯讀掛載） |

容器以 UID／GID `10001` 執行；bind mount 主機目錄時，請讓該使用者可以寫入 `/data`。

`/data` 要放在 Linux 檔案系統上（SQLite 的 WAL 與檔案鎖，ADR-0007）：具名 volume（上面的 `notesteme-data`）沒有問題；在 WSL 上不要把 `/data` bind mount 到 Windows 磁碟（例如 `/mnt/d/...`），跨檔案系統的效能差，檔案鎖的語意也不同。

## HTTP 端點

| 端點 | 說明 |
|---|---|
| `GET /healthz` | 程序存活 |
| `GET /readyz` | DB 可寫、yt-dlp 與 ffmpeg 可執行；Docker `HEALTHCHECK` 使用這個端點 |
| `POST /api/auth/login` | 以密碼登入，取得 session cookie |
| `GET /api/openapi.json`、`GET /api/openapi.yaml` | OpenAPI 3.1 文件（需要登入） |
| `/mcp` | Streamable HTTP 的 MCP（bearer token） |

除了登入之外，`/api` 與 `/mcp` 底下的端點都需要登入；以 session 發出的非 GET 請求還要帶 CSRF token。

## 開發

需求：Go 1.25 以上（go.mod 的 `toolchain` 是 go1.26.11，`GOTOOLCHAIN=auto` 時自動下載；發布物以它建置）。執行 pipeline 需要 `yt-dlp`、`ffmpeg`、`deno`；測試會使用假工具，不需要安裝。

```bash
# 內嵌 Web UI（需要 Node，版本見 web/client/.nvmrc）；略過時 binary 只有佔位頁面
npm --prefix web/client ci && npm --prefix web/client run build
go build -o notesteme ./cmd/notesteme

# 本機啟動（預設只綁 127.0.0.1:8080）
NOTESTEME_DATA=/tmp/notesteme/data \
NOTESTEME_CONFIG=/tmp/notesteme/notesteme.yaml \
NOTESTEME_MASTER_KEY="$(openssl rand -base64 32)" \
NOTESTEME_PASSWORD=dev \
  ./notesteme serve
```

### 測試

```bash
go test -race ./...                       # 單元測試、驗收場景與規格檢查
go test ./features -godog.tags=@AUTH-R1   # 只跑特定 tag 的驗收場景
```

- 驗收場景是 [`features/`](features/) 下的 Gherkin 檔，由 [godog](https://github.com/cucumber/godog) 執行；預設只跑 `@M1,@M2`（`@M3`～`@M5` 以 `-godog.tags` 指定），並排除 `@manual`、`@pending-m0`、`@wip`、`@ui`。
- 規格與場景的寫法見 [`docs/specs/README.md`](docs/specs/README.md)，測試 harness 的設計見 [ADR-0015](docs/adr/0015-acceptance-test-harness.md)。
- 測試不會連到外部網路：繞過 `netguard` 的連線一律失敗。
- Web UI 在 `web/client` 與 `web/hub` 有各自的測試（Vitest），真實瀏覽器檢查在 `web/client/e2e`（Playwright，Chromium、Firefox、WebKit：axe、RWD、鍵盤、動態效果、效能）。

### 資料庫查詢

查詢以 [sqlc](https://sqlc.dev/) 產生（`internal/store/sqlcdb`），schema 直接讀 goose 的 migration。修改 `internal/store/queries/` 或 `internal/store/migrations/` 後：

```bash
cd internal/store && sqlc generate
```

## CI/CD

### CI

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) 在 PR 與 push 到 `master` 時執行，不推送 image：

1. **Go lint, sqlc, govulncheck & OpenAPI**：`gofmt`、`go mod tidy -diff`、`go vet`、`golangci-lint`、架構邊界測試（`internal/archtest`）、`deadcode` 棘輪、`govulncheck`（掃描程式實際呼叫到的已知弱點）、`oasdiff breaking`（OpenAPI 相容性），以及 `sqlc diff`／`sqlc vet` 確認產生的程式碼沒有過期。
2. **Go test (race)**：`go test -race`，依頂層測試名稱拆成 4 個 job 平行執行（[`scripts/ci/go-test-shard.sh`](scripts/ci/go-test-shard.sh)）。測試 binary 中新的 SQLite 資料庫從已套用 migration 的範本複製（`internal/store/template.go`，`NOTESTEME_STORE_NO_TEMPLATE=1` 可關閉）。
3. **Coverage gate**：[`scripts/ci/coverage.sh`](scripts/ci/coverage.sh) 檢查 16 個核心與安全關鍵套件的語句涵蓋率棘輪。
4. **goreleaser build**：以 [`.goreleaser.yaml`](.goreleaser.yaml) 做 snapshot 建置（linux amd64／arm64、windows amd64、darwin arm64），並對 linux/amd64 產物做 `--version` 冒煙測試；不發布。

其餘 job（驗收場景、故障注入、Hub backend、Docker 與 compose 啟動測試、arm64 image 等）見 workflow 檔案。這些 image 只在 runner 上建置與啟動，不推送。

有四個 job 不是每次都跑：

- **`-race` 的驗收場景**：PR 上不跑（PR 上以不開 `-race` 的方式跑同一批場景），在 push 到 `master`、手動觸發與發布時執行。它的回歸在合併後那次 CI 才會發現，所以合併後要確認 `master` 的 CI 通過。
- **建置 image 的三個 job**（Docker image 與 Hub stack、Client compose、arm64 image）：只在發布（`v*` tag）與手動觸發時執行，PR 與 push 到 `master` 都不跑。改到 `deploy/docker/` 或前端建置流程時沒有任何自動的 image 建置驗證，請先在本機跑 [`deploy/docker/smoke-test.sh`](deploy/docker/smoke-test.sh)，或手動觸發一次 CI（`gh workflow run ci.yml --ref <分支>`）。

只動到 `docs/`（`docs/specs/` 除外）、`README.md`、`README.zh-TW.md`、`RELEASING.md` 的變更不觸發 CI。

其他 workflow：`web.yml`（Web UI，依路徑過濾）、`formal.yml`（Quint、Z3 與 Go 模型一致／不變量檢查）、`browser.yml`（真實瀏覽器 e2e），以及排程執行的 `bench.yml`（效能基準）、`fault.yml`（故障注入）、`fuzz.yml` 與 `mutation.yml`。

### Fuzz

[`.github/workflows/fuzz.yml`](.github/workflows/fuzz.yml) 每天（UTC）執行一次，也可手動觸發；由 [`scripts/ci/fuzz.sh`](scripts/ci/fuzz.sh) 把總預算（預設 10 分鐘）平均分給所有 `Fuzz*` 目標，失敗時上傳新產生的失敗輸入。本機可用 `FUZZ_TIME=15s scripts/ci/fuzz.sh` 快速跑一輪。

### 發布

[`.github/workflows/release.yml`](.github/workflows/release.yml) 只在推送 `v*` tag 時執行：跑完整 CI、建置並以 digest 推送 Client 與 Hub 的多架構 image、對推上去的 digest 做冒煙測試、用 goreleaser 建置原生 binary，全部通過後才套用版本 tag，最後建立附上壓縮檔的 GitHub Release 草稿。步驟、規則與失敗處理見 [RELEASING.md](RELEASING.md)。

## 文件

| 文件 | 內容 |
|---|---|
| [`docs/plan.md`](docs/plan.md) | 計畫：目標、範圍、架構、里程碑 |
| [`docs/handoff.md`](docs/handoff.md) | 進度、已知限制與仍需人工處理的項目 |
| [`docs/adr/`](docs/adr/README.md) | 架構決策紀錄 |
| [`docs/specs/`](docs/specs/README.md) | 能力規格、故事地圖、步驟詞彙、非功能需求 |
| [`docs/ui/`](docs/ui/README.md) | UI 規格與設計語言 |
| [`docs/hub-deployment.md`](docs/hub-deployment.md) | Hub 的部署、備份與還原 |
| [`docs/manual-acceptance.md`](docs/manual-acceptance.md) | 只有人能做的驗收清單 |
| [`RELEASING.md`](RELEASING.md) | 發布約定與步驟 |

## 專案結構

```
cmd/notesteme/     程式入口
internal/          各模組（api、app、auth、pipeline、queue、store、source、subtitle、hub 等）
features/          Gherkin 驗收場景與 step definitions
web/               Client 與 Hub 的 Web UI（內嵌進 binary）
deploy/docker/     Dockerfile、compose、冒煙測試
docs/              計畫、ADR、規格、UI
```

## License

[MIT](LICENSE)。隨附的第三方元件各依其授權：OpenCC 字典（[Apache-2.0](internal/zhconv/opencc/LICENSE)），Web UI 的字型與圖示（SIL OFL 1.1、MIT，執行中的服務在 `/third-party-notices.txt` 提供全文）。
