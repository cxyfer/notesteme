#!/usr/bin/env bash
# Layer 4 形式化驗證入口：Quint 協定模型檢驗 + Z3 SMT 權限／設定證明 + Go 模型一致與執行期不變量測試。
set -euo pipefail

QUINT_VERSION="${QUINT_VERSION:-0.35.0}"
QUINT_BACKEND="${QUINT_BACKEND:-typescript}"
QUINT_TEST_SAMPLES="${QUINT_TEST_SAMPLES:-200}"
QUINT_SAMPLES="${QUINT_SAMPLES:-2000}"
QUINT_STEPS="${QUINT_STEPS:-25}"

echo "=== [1/4] Quint 協定模型型別檢查、單元軌跡與不變量模擬（formal/pipeline_protocol.qnt, backend=${QUINT_BACKEND}）"
npx --yes "@informalsystems/quint@${QUINT_VERSION}" typecheck formal/pipeline_protocol.qnt
npx --yes "@informalsystems/quint@${QUINT_VERSION}" test \
  --backend="${QUINT_BACKEND}" \
  --max-samples="${QUINT_TEST_SAMPLES}" \
  formal/pipeline_protocol.qnt
npx --yes "@informalsystems/quint@${QUINT_VERSION}" run \
  --backend="${QUINT_BACKEND}" \
  --invariant=invAll \
  --max-samples="${QUINT_SAMPLES}" \
  --max-steps="${QUINT_STEPS}" \
  formal/pipeline_protocol.qnt

echo "=== [2/4] Z3 SMT 存取控制定理證明（formal/auth_policy.py）"
if command -v uv >/dev/null 2>&1; then
  uv run --with z3-solver python3 formal/auth_policy.py
else
  python3 formal/auth_policy.py
fi

echo "=== [3/4] Z3 SMT 處理方案約束與 Go 單一真相來源對齊檢查（formal/profile_schema.py）"
if command -v uv >/dev/null 2>&1; then
  uv run --with z3-solver python3 formal/profile_schema.py
else
  python3 formal/profile_schema.py
fi

echo "=== [4/4] Go 模型軌跡一致測試與 -tags=invariant_panic 契約測試"
go test -count=1 -tags=invariant_panic ./internal/invariant
go test -count=1 -tags=invariant_panic -run 'TestFormalConformance' ./internal/pipeline
go test -count=1 -tags=invariant_panic -run 'TestLockOrder|TestPeriodicCancel' ./internal/worker
go test -count=1 -tags=invariant_panic -run 'TestModel|TestStageState' ./internal/store ./internal/queue ./internal/cost

echo "OK  formal verification（Quint + Z3 + Go conformance/invariants 全數通過）"
