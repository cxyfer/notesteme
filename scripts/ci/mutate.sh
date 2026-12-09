#!/usr/bin/env bash
# 對關鍵核心套件執行自動化 Go 變異測試（gremlins），衡量測試套件捕捉真實缺陷的能力。
# 環境變數：
#   MUTATE_PACKAGES   空白分隔的套件清單（預設為核心安全與演算法套件）
#   MUTATE_THRESHOLD  最低變異擊殺率百分比（預設 60，作為初版棘輪下限）
#   MUTATE_WORKERS    並行 worker 數（預設 2，避免低記憶體環境 OOM）
set -euo pipefail

THRESHOLD="${MUTATE_THRESHOLD:-60}"
WORKERS="${MUTATE_WORKERS:-2}"
if [ -n "${MUTATE_PACKAGES:-}" ]; then
  read -r -a PACKAGES <<<"$MUTATE_PACKAGES"
else
  PACKAGES=(
    ./internal/compat
    ./internal/pathguard
    ./internal/netguard
    ./internal/auth
    ./internal/cost
    ./internal/queue
    ./internal/subtitle
  )
fi

fail=0
for pkg in "${PACKAGES[@]}"; do
  echo "=== gremlins unleash $pkg (threshold=${THRESHOLD}%, workers=${WORKERS})"
  if ! go tool -modfile=tools/go.mod gremlins unleash \
      --workers="$WORKERS" \
      --threshold-efficacy="$THRESHOLD" \
      "$pkg"; then
    echo "::error::$pkg 變異測試未達門檻（${THRESHOLD}%）"
    fail=1
  fi
done
exit "$fail"
