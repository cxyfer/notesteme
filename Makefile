SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c

GO ?= go
GOLANGCI_LINT_VERSION := v2.16.0
SQLC_VERSION := v1.31.1
TOOLS_BIN := $(CURDIR)/.tmp/bin
GOLANGCI_LINT := $(TOOLS_BIN)/golangci-lint
GO_TEST_P ?= 2

.PHONY: help check-fast check fmt-check vet lint-go arch deadcode \
        web-install lint-web test-web test-unit test-race test-prop \
        test-bdd spec-check sqlc-check gen-api mutate-diff mutate formal

help: ## 列出可用的開發與驗證目標
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

$(GOLANGCI_LINT):
	@mkdir -p "$(TOOLS_BIN)"
	GOBIN="$(TOOLS_BIN)" $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

fmt-check: ## 檢查 Go 程式碼格式（gofmt）
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "以下檔案需要 gofmt："; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet: ## 執行 go vet 與 go.mod 整潔檢查
	$(GO) vet ./...
	$(GO) vet -tags faultinject ./internal/faultpoint ./features/fault
	$(GO) mod tidy -diff
	cd tools && $(GO) mod tidy -diff

lint-go: $(GOLANGCI_LINT) ## 執行 golangci-lint（若有 .golangci.yml）
	@if [ -f .golangci.yml ]; then \
		"$(GOLANGCI_LINT)" run ./...; \
	else \
		echo "尚未設定 .golangci.yml，略過 golangci-lint"; \
	fi

arch: ## 執行架構與 import 邊界測試
	@if [ -d internal/archtest ]; then \
		$(GO) test -count=1 ./internal/archtest ./internal/logctx ./internal/faultpoint; \
	else \
		$(GO) test -count=1 ./internal/logctx ./internal/faultpoint; \
	fi

deadcode: ## 檢查未可達的 Go 正式函式（deadcode）
	@if [ -x scripts/ci/deadcode.sh ]; then \
		scripts/ci/deadcode.sh; \
	else \
		$(GO) tool -modfile=tools/go.mod deadcode -test=false ./cmd/notesteme ./cmd/notesteme-hub; \
	fi

web-install: ## 安裝前後端 npm 依賴（web/client 與 web/hub）
	cd web/client && npm ci --no-audit
	cd web/hub && npm ci --no-audit

lint-web: ## 執行前端 typecheck、ESLint、Prettier 與 knip（若已設定）
	cd web/client && npm run typecheck && npm run lint && npm run format:check
	cd web/hub && npm run typecheck && npm run lint && npm run format:check
	@if [ -f web/client/knip.json ]; then cd web/client && npm run check:deadcode; fi
	@if [ -f web/hub/knip.json ]; then cd web/hub && npm run check:deadcode; fi

test-web: ## 執行前端單元測試、i18n 與 bundle 檢查
	cd web/client && npm test && npm run check:api
	cd web/hub && npm test && npm run check:api

test-unit: ## 執行 Go 單元測試（不開 -race，不含 features 場景）
	$(GO) test -count=1 -p $(GO_TEST_P) $$(go list ./... | grep -v '^github.com/cxyfer/notesteme/features$$')

test-race: ## 執行 Go 全套 -race 測試（-p 2，低記憶體模式）
	$(GO) test -count=1 -race -timeout 25m -p $(GO_TEST_P) $$(go list ./... | grep -v '^github.com/cxyfer/notesteme/features$$')

test-prop: ## 執行屬性與狀態機測試（Go rapid + Web fast-check）
	$(GO) test -count=1 -run 'TestProp|TestModel|TestDiff' ./internal/...
	@if [ -d web/client/node_modules ]; then cd web/client && npx vitest run .prop.test.; fi

test-bdd: ## 執行 Godog 驗收場景（預設 tag 與 @M3,@M4,@M5）
	$(GO) test -count=1 ./features
	$(GO) test -count=1 ./features -run TestFeatures -godog.tags='@M3,@M4,@M5'

spec-check: ## 檢查規格步驟、追溯與 Gherkin 語法
	python3 -I scripts/spec/check_steps.py .
	python3 -I scripts/spec/check_trace.py .
	@if command -v uv >/dev/null 2>&1; then \
		uv run --with gherkin-official python3 -I scripts/spec/parse_all.py features; \
	fi

sqlc-check: ## 檢查 sqlc 產物差異與 vet
	cd internal/store && $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) diff
	cd internal/hub/hubstore/sqlite && $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) diff && $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) vet
	cd internal/hub/hubstore/postgres && $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) diff && $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) vet

gen-api: ## 重新產生 Client 與 Hub 的 OpenAPI 快照與 TypeScript schema.d.ts
	$(GO) run ./internal/api/cmd/openapi -o internal/api/openapi.json
	$(GO) run ./internal/hub/hubapi/cmd/openapi -o internal/hub/hubapi/openapi.json
	cd web/client && npm run gen:api
	cd web/hub && npm run gen:api

mutate-diff: ## 對目前 git diff 執行 Go 變異測試（gremlins）
	$(GO) tool -modfile=tools/go.mod gremlins unleash --diff origin/master ./...

mutate: ## 對關鍵核心套件執行完整變異測試
	@if [ -x scripts/ci/mutate.sh ]; then \
		scripts/ci/mutate.sh; \
	else \
		echo "尚未設定 scripts/ci/mutate.sh"; \
	fi

formal: ## 執行形式化模型（Quint）與 Z3 契約檢查
	@if [ -x scripts/ci/formal.sh ]; then \
		scripts/ci/formal.sh; \
	else \
		echo "尚未設定 scripts/ci/formal.sh"; \
	fi

check-fast: fmt-check vet lint-go arch spec-check ## 日常快速靜態驗證（Go + Spec，若有 node_modules 另跑前端）
	@if [ -d web/client/node_modules ] && [ -d web/hub/node_modules ]; then \
		$(MAKE) lint-web; \
	else \
		echo "提示：未偵測到 web node_modules，略過 lint-web（執行 make web-install 可啟用）"; \
	fi

check: check-fast deadcode test-race test-bdd formal ## 完整交付前驗證
