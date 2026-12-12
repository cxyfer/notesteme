# Notesteme

[![CI](https://github.com/cxyfer/notesteme/actions/workflows/ci.yml/badge.svg)](https://github.com/cxyfer/notesteme/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/cxyfer/notesteme)](https://github.com/cxyfer/notesteme/releases)

**English** | [繁體中文](README.zh-TW.md)

Notesteme is a self-hosted service that turns audio and video (YouTube, Bilibili, podcasts, local files) and standalone subtitle files into refined subtitles and notes. It splits the work in two:

- **Deterministic workflow**: download, fetch subtitles, transcribe, export. No agent required; it can be scheduled, retried and resumed.
- **LLM steps**: segmentation, correction, translation, proofreading, key-frame selection and note writing. They run through the built-in API client, or are handed to an agent over MCP (including `segment`, `correct`, `translate` and `proofread` tasks).

The goals, scope and milestones are in [`docs/plan.md`](docs/plan.md) (in Chinese).

> [!NOTE]
> **Status: v0.2.2, early work.** The backend, the Client Web UI and the Hub for milestones M1–M5 (including subtitle translation, proofreading, standalone subtitle workflows and DB-managed API providers up through schema 40) are implemented, and the automated acceptance scenarios run in CI. Manual acceptance against real platforms, real LLM and ASR services and physical devices has not been done yet. The API and configuration may change before 1.0. Progress and known limitations are in [`docs/handoff.md`](docs/handoff.md) (in Chinese).

## Features

- **Ingest**: YouTube, Bilibili, podcast RSS, local media (upload or an inbox folder) and standalone subtitle files (`.srt`, `.vtt`, `.ass`, `.ssa` as `sub:...` items), with post-hoc media attachment (`attach-media`) and timeline alignment (offset or `ffmpeg silencedetect`). Platform subtitle tracks are picked by your language order. When none fits, fallback sources (Supadata, ASR) are tried in order, and their results go through a quality check (language, music-only, coverage, repeated lines) before they are accepted. Platform tracks are not quality-checked, and a paid result that fails coverage or repetition is still kept when no other source gives a usable one. Failures carry a classified reason and a suggested fix.
- **Subtitles & ASR**: platform subtitles, or ASR via built-in Groq / OpenAI `whisper-1`, config- or DB-managed Mistral Voxtral and custom `openai-compatible` providers, or config-defined local `command` providers (with scoped model lists and live `/models` discovery). Export SRT, bilingual SRT, VTT, ASS (bilingual, with styles), TXT and cues JSON, and import subtitles you edited elsewhere as a new version. Timestamps come from the source, not from an LLM.
- **LLM processing**: segmentation, correction, sentence-group translation (with optional single-call `reflect`), bilingual proofreading (`proofread`), and Chinese script conversion (OpenCC), with switchable prompts (plus Playground testing for `segment`, `correct`, `translate` and `proofread`), DB-managed API providers, per-step model settings, Batch API support (`proofread` included) and prompt caching.
- **Notes**: automatic chapters, SponsorBlock marks, key-frame extraction and selection, note templates, output to a vault (filesystem or git) and hooks.
- **Subscriptions and operations**: channels, playlists and collections with scheduling, OPML and Google Takeout import, summary and digest notifications, cost estimates and budgets, the Batch API, full-text subtitle search, daily backups and restore.
- **Web UI**: library, item detail (with `proofread-diff` comparison, `reflection` annotations and standalone subtitle media attachment), queue, prompts, profiles, subtitle styles (with synthetic-canvas and modal style previews), note templates, subscriptions, costs and settings (with DB-managed API providers and scoped model selectors). Traditional Chinese, Simplified Chinese and English, light and dark themes, embedded in the binary.
- **CLI and MCP**: the CLI covers most of what the Web UI does. MCP is a narrower subset aimed at agents: ingest, query items and transcripts, import edited subtitles, frames, notes, search, list and create subscriptions, continue paused items, and claim, extend, submit and release LLM tasks (`segment`, `correct`, `translate`, `proofread`, `chapters`, `note`, `note_map`, `summary`). It cannot edit or delete subscriptions or manage settings. MCP runs over stdio (`notesteme mcp`) and Streamable HTTP (`/mcp`, bearer token).
- **Hub**: a separate `notesteme-hub` service for sharing proofread subtitles and notes with full provenance (models, prompt versions, languages). OAuth sign-in, permissions, votes and reports, takedown requests and its own MCP, on Postgres and S3-compatible storage. The Client works without it.
- **Deployment**: Docker images for `linux/amd64` and `linux/arm64`, with Compose files for the Client (local and VPS profiles) and the Hub.

| Platform | Discovery | Subtitles | Media |
|---|---|---|---|
| YouTube | RSS, Supadata, `yt-dlp --flat-playlist` | Manual and automatic subtitles, Supadata, ASR | yt-dlp |
| Bilibili | `yt-dlp`, optional RSSHub | CC subtitles; AI subtitles need a login cookie; ASR | yt-dlp |
| Podcast RSS | RSS | `<podcast:transcript>`, ASR | Direct HTTP download |
| Local files | Inbox folder, upload | Sidecar subtitles, embedded tracks, ASR | Local |
| Standalone subtitles (`sub:...`) | Inbox folder, upload, local path | `.srt`, `.vtt`, `.ass`, `.ssa` | Optional post-hoc attachment & retime |

## CLI

One binary provides both the server and the CLI. Subcommands such as `ingest` and `items` pick a mode from the data directory lock: when no server holds the data directory the CLI runs standalone, otherwise it goes through the server's local socket. You can also point it at a remote server with `--server` and `--token`.

```bash
notesteme serve                          # start the server
notesteme ingest <url|ref|path> --wait   # add an item and wait until it finishes
notesteme items ls                       # list items
notesteme export <item> --format srt --out out.srt
notesteme doctor                         # check yt-dlp, ffmpeg and the configuration
notesteme --help                         # all subcommands and flags
```

| Subcommand | Description |
|---|---|
| `serve` | Start the server |
| `ingest` | Add an item (`--profile`, `--until`, `--wait`, `--timeout`) |
| `items` | `ls`, `show`, `rerun [--from <stage>]` (auto-resumes first `pending` stage when omitted), `attach-media` (`--offset-ms`, `--align-silence`), `continue`, `rm` (`--purge`, `--delete-outputs`), `restore` |
| `trash` | `ls`, `empty` |
| `export` | Export subtitles as `srt`, `bilingual-srt`, `vtt`, `txt`, `ass` or `cues-json`, or an item as a `bundle` (`--lang`, `--variant`, `--style`, `--out`) |
| `import` | Import an edited subtitle as an `edited` version, or a bundle |
| `frames`, `note` | Read key frames and the generated note |
| `search` | Full-text subtitle search |
| `subs` | Subscriptions: `ls`, `add`, `show`, `preview`, `check`, `rm`, `import` |
| `notifiers` | `ls`, `test` |
| `hub` | `share` to the Hub, `import` a Hub version, `status` |
| `config` | `export` and `import` the DB-managed settings as YAML |
| `tokens` | `create`, `ls`, `revoke`, `rotate` API tokens |
| `secrets`, `password` | `secrets rotate-key` and `reset`; `password set` |
| `mcp` | Run the MCP server on stdio |
| `tools` | `update` yt-dlp |
| `backup`, `restore` | DB snapshots and restore |
| `doctor`, `deploy-check` | Check external tools, configuration and a VPS deployment |

Exit codes: `0` success, `1` runtime error, `2` usage error, `3` needs user action, `4` waiting.

## Quick start (Docker)

Images are published to GHCR for `linux/amd64` and `linux/arm64`. They include ffmpeg (with libass), yt-dlp and Deno.

### Docker Compose

```bash
cd deploy/docker
cp .env.example .env
# Edit .env: set NOTESTEME_MASTER_KEY (for example from `openssl rand -base64 32`) and NOTESTEME_PASSWORD
docker compose up -d
curl -fsS http://127.0.0.1:8080/readyz
```

To build the image from source, use `docker compose up -d --build`.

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
> Keep `NOTESTEME_MASTER_KEY` somewhere safe. It encrypts the data keys stored in the DB and is not part of any backup; the same key must be supplied on every start.

### Images and tags

| Image | Contents |
|---|---|
| `ghcr.io/cxyfer/notesteme` | Client (the server and CLI above) |
| `ghcr.io/cxyfer/notesteme-hub` | Hub; deployment steps are in [docs/hub-deployment.md](docs/hub-deployment.md) (in Chinese) |

| Tag | Points to |
|---|---|
| `X.Y.Z` | The `vX.Y.Z` or `vX.Y.Z-rc.N` git tag (full version) |
| `latest` | The highest released stable version; `-rc.N` and older versions do not move it |
| `X.Y` | The highest released stable version of that minor series |

> [!NOTE]
> Images are only built when a `v*` tag is pushed. Merging to `master` produces none.

### Native binaries

[GitHub Releases](https://github.com/cxyfer/notesteme/releases) attach archives for `notesteme` (Linux amd64 and arm64, Windows amd64, macOS arm64) and `notesteme-hub` (Linux amd64 and arm64), plus `checksums.txt`. Running the pipeline with `notesteme` requires installing `yt-dlp`, `ffmpeg` and `deno` yourself.

### Building the image yourself

```bash
docker build -f deploy/docker/Dockerfile -t notesteme .
deploy/docker/smoke-test.sh notesteme   # smoke test
```

The Hub (`notesteme-hub`, Postgres plus S3-compatible storage) deploys from a separate Compose file (`deploy/docker/compose.hub.yaml`, the `hub` profile). Steps, backup and restore are in [docs/hub-deployment.md](docs/hub-deployment.md) (in Chinese).

Build args:

| Build arg | Default | Description |
|---|---|---|
| `VERSION` | `dev` | The version shown by `notesteme --version` |
| `GO_VERSION` | `1.26.12` | Go version used to build (matches the `toolchain` line in go.mod) |
| `DENO_VERSION` | `2.9.8` | Deno version |
| `YTDLP_VERSION` | empty (latest) | Pin the yt-dlp version, for example `2026.10.26` |

## Configuration

Precedence: **environment variables > config file > built-in defaults** ([ADR-0013](docs/adr/0013-config-sources-and-secrets.md)).

### Environment variables

| Variable | Default (native binary) | Value in the image | Description |
|---|---|---|---|
| `NOTESTEME_MASTER_KEY` | none, **required** | — | Master key for the data keys. A base64 string of 32 bytes is used as is; any other string is derived with argon2id |
| `NOTESTEME_PASSWORD` | none | — | Sign-in password. Only written when the DB has no password yet (first start) and ignored afterwards |
| `NOTESTEME_LISTEN` | `127.0.0.1:8080` | `0.0.0.0:8080` | HTTP listen address |
| `NOTESTEME_DATA` | `/data` | `/data` | Data directory (DB, lock file, scratch space); permissions are fixed at `0700` |
| `NOTESTEME_CONFIG` | `/config/notesteme.yaml` | `/config/notesteme.yaml` | Config file path; a missing file means no config file |
| `NOTESTEME_YTDLP` | none | — | Path to yt-dlp |
| `NOTESTEME_FFMPEG` | none | — | Path to ffmpeg |

External tools are located in this order: `tools` in the config file, then the environment variable, then `PATH`.

### Config file

The config file only holds base settings. Settings the DB manages (profiles, prompts and so on) make the server refuse to start when they appear in the file.

```yaml
listen: 0.0.0.0:8080
data: /data
# For connections from these addresses, sign-in lockout reads X-Forwarded-For.
# The NOTESTEME_TRUSTED_PROXIES environment variable (comma separated) is merged with this list;
# the Compose files trust the caddy service of the vps profile by default.
trusted_proxies:
  - 172.18.0.0/16
tools:
  yt-dlp: /opt/yt-dlp/bin/yt-dlp
  ffmpeg: /usr/bin/ffmpeg
```

### Volumes

| Path | Contents |
|---|---|
| `/data` | DB, outputs, media cache, scratch space |
| `/config` | Config file (optional, can be mounted read-only) |

The container runs as UID and GID `10001`. When you bind mount a host directory, make `/data` writable for that user.

Keep `/data` on a Linux file system (SQLite WAL and file locks, ADR-0007). A named volume such as `notesteme-data` above is fine. On WSL, do not bind mount `/data` from a Windows drive (for example `/mnt/d/...`): performance across file systems is poor and the locking semantics differ.

## HTTP endpoints

| Endpoint | Description |
|---|---|
| `GET /healthz` | The process is alive |
| `GET /readyz` | The DB is writable and yt-dlp and ffmpeg are executable; the Docker `HEALTHCHECK` uses it |
| `POST /api/auth/login` | Sign in with the password and get a session cookie |
| `GET /api/openapi.json`, `GET /api/openapi.yaml` | OpenAPI 3.1 document (requires sign-in) |
| `/mcp` | MCP over Streamable HTTP (bearer token) |

Everything under `/api` and `/mcp` except sign-in requires authentication, and non-GET requests made with a session also need a CSRF token.

## Development

Requires Go 1.25 or later (the `toolchain` in go.mod is go1.26.12 and is downloaded automatically with `GOTOOLCHAIN=auto`; releases are built with it). Running the pipeline needs `yt-dlp`, `ffmpeg` and `deno`; tests use fake tools and need none of them.

```bash
# Embed the Web UI (needs Node, see web/client/.nvmrc); without it the binary only has a placeholder page
npm --prefix web/client ci && npm --prefix web/client run build
go build -o notesteme ./cmd/notesteme

# Run locally (binds 127.0.0.1:8080 by default)
NOTESTEME_DATA=/tmp/notesteme/data \
NOTESTEME_CONFIG=/tmp/notesteme/notesteme.yaml \
NOTESTEME_MASTER_KEY="$(openssl rand -base64 32)" \
NOTESTEME_PASSWORD=dev \
  ./notesteme serve
```

### Tests

```bash
go test -race ./...                       # unit tests, acceptance scenarios and spec checks
go test ./features -godog.tags=@AUTH-R1   # only the scenarios with a given tag
```

- Acceptance scenarios are Gherkin files under [`features/`](features/) run by [godog](https://github.com/cucumber/godog). By default only `@M1,@M2` run (pass `-godog.tags` for `@M3` to `@M5`), and `@manual`, `@pending-m0`, `@wip` and `@ui` are excluded.
- How specs and scenarios are written is in [`docs/specs/README.md`](docs/specs/README.md); the harness design is in [ADR-0015](docs/adr/0015-acceptance-test-harness.md).
- Tests never reach the external network: any connection that bypasses `netguard` fails.
- The Web UI has its own tests under `web/client` and `web/hub` (Vitest), and real-browser checks in `web/client/e2e` (Playwright on Chromium, Firefox and WebKit: axe, responsive layout, keyboard, motion, performance).

### Database queries

Queries are generated with [sqlc](https://sqlc.dev/) (`internal/store/sqlcdb`) and the schema is read straight from the goose migrations. After changing `internal/store/queries/` or `internal/store/migrations/`:

```bash
cd internal/store && sqlc generate
```

## CI/CD

### CI

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs on pull requests and pushes to `master`, and never pushes an image:

1. **Go lint, sqlc, govulncheck & OpenAPI**: `gofmt`, `go mod tidy -diff`, `go vet`, `golangci-lint`, architecture boundary tests (`internal/archtest`), `deadcode` ratchet, `govulncheck` (known vulnerabilities in code that is actually called), `oasdiff breaking` (OpenAPI compatibility), and `sqlc diff` and `sqlc vet` to make sure generated code is current.
2. **Go test (race)**: `go test -race`, split by top-level test name into 4 parallel jobs ([`scripts/ci/go-test-shard.sh`](scripts/ci/go-test-shard.sh)). New SQLite databases in a test binary are copied from a template with the migrations already applied (`internal/store/template.go`; set `NOTESTEME_STORE_NO_TEMPLATE=1` to turn it off).
3. **Coverage gate**: [`scripts/ci/coverage.sh`](scripts/ci/coverage.sh) checks statement coverage ratchets across 16 core and security-critical packages.
4. **goreleaser build**: a snapshot build with [`.goreleaser.yaml`](.goreleaser.yaml) (linux amd64 and arm64, windows amd64, darwin arm64) and a `--version` smoke test of the linux/amd64 artifact; nothing is published.

The remaining jobs (acceptance scenarios, fault injection, the Hub backend, Docker and Compose start-up tests, the arm64 image and so on) are in the workflow file. Images are only built and started on the runner, never pushed.

Four jobs do not run every time:

- **Acceptance scenarios with `-race`**: not on pull requests (they run the same scenarios without `-race` there). They run on pushes to `master`, on manual triggers and on releases, so a regression only shows up in the CI run after the merge; confirm that `master` is green after merging.
- **The three image-building jobs** (Docker images and Hub stack, Client compose, arm64 image): only on releases (`v*` tags) and manual triggers. When you change `deploy/docker/` or the front-end build, nothing builds an image automatically, so run [`deploy/docker/smoke-test.sh`](deploy/docker/smoke-test.sh) locally or trigger CI once by hand (`gh workflow run ci.yml --ref <branch>`).

Changes that only touch `docs/` (except `docs/specs/`), `README.md`, `README.zh-TW.md` or `RELEASING.md` do not trigger CI.

Other workflows: `web.yml` (Web UI, path filtered), `formal.yml` (Quint, Z3 and Go conformance/invariants), `browser.yml` (real-browser e2e), and the scheduled `bench.yml` (performance benchmarks), `fault.yml` (fault injection), `fuzz.yml` and `mutation.yml`.

### Fuzz

[`.github/workflows/fuzz.yml`](.github/workflows/fuzz.yml) runs daily (UTC) and can be triggered by hand. [`scripts/ci/fuzz.sh`](scripts/ci/fuzz.sh) splits the total budget (10 minutes by default) evenly across all `Fuzz*` targets and uploads any new failing inputs. Locally, `FUZZ_TIME=15s scripts/ci/fuzz.sh` runs one quick round.

### Releases

[`.github/workflows/release.yml`](.github/workflows/release.yml) only runs when a `v*` tag is pushed. It runs the full CI, builds and pushes multi-arch Client and Hub images by digest, smoke-tests the pushed digests, builds native binaries with goreleaser, and only when everything passes applies the version tags and creates a draft GitHub Release with the archives. Steps, rules and failure handling are in [RELEASING.md](RELEASING.md) (in Chinese).

## Documentation

Project documents are written in Traditional Chinese.

| Document | Contents |
|---|---|
| [`docs/plan.md`](docs/plan.md) | Plan: goals, scope, architecture, milestones |
| [`docs/handoff.md`](docs/handoff.md) | Progress, known limitations and what still needs a human |
| [`docs/adr/`](docs/adr/README.md) | Architecture decision records |
| [`docs/specs/`](docs/specs/README.md) | Capability specs, story map, step vocabulary, non-functional requirements |
| [`docs/ui/`](docs/ui/README.md) | UI spec and design language |
| [`docs/hub-deployment.md`](docs/hub-deployment.md) | Hub deployment, backup and restore |
| [`docs/manual-acceptance.md`](docs/manual-acceptance.md) | Checklist for the acceptance only a person can do |
| [`RELEASING.md`](RELEASING.md) | Release conventions and steps |

## Project layout

```
cmd/notesteme/     Entry point
internal/          Modules (api, app, auth, pipeline, queue, store, source, subtitle, hub and more)
features/          Gherkin acceptance scenarios and step definitions
web/               Web UI for the Client and the Hub (embedded in the binaries)
deploy/docker/     Dockerfile, Compose files, smoke tests
docs/              Plan, ADRs, specs, UI
```

## License

[MIT](LICENSE). Bundled third-party components keep their own licenses: the OpenCC dictionaries ([Apache-2.0](internal/zhconv/opencc/LICENSE)), and the Web UI fonts and icons (SIL OFL 1.1 and MIT; a running service serves the full texts at `/third-party-notices.txt`).
