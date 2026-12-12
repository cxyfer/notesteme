#!/usr/bin/env bash
# 檢查 Go 正式程式碼中從主要入口（notesteme、notesteme-hub 與兩個 openapi 產生器）不可達的函式（Layer 2）。
# 採單向棘輪（ratchet）：只有列在 scripts/ci/deadcode-allowlist.txt 的測試／harness／build-tag 專用函式可放行；
# 新增未可達函式會失敗；已刪除或已接線的過期白名單項目也會失敗，強制白名單只減不增。
set -euo pipefail

ALLOWLIST="scripts/ci/deadcode-allowlist.txt"
ENTRIES=(
  ./cmd/notesteme
  ./cmd/notesteme-hub
  ./internal/api/cmd/openapi
  ./internal/hub/hubapi/cmd/openapi
)

actual="$(mktemp)"
expected="$(mktemp)"
trap 'rm -f "$actual" "$expected"' EXIT

go tool -modfile=tools/go.mod deadcode -test=false "${ENTRIES[@]}" \
  | sed -E 's/:[0-9]+:[0-9]+: unreachable func: / /' \
  | sort -u > "$actual"

grep -v -E '^[[:space:]]*(#|$)' "$ALLOWLIST" | sort -u > "$expected"

unexpected="$(comm -23 "$actual" "$expected")"
stale="$(comm -13 "$actual" "$expected")"

status=0
if [ -n "$unexpected" ]; then
  echo "::error::偵測到未核准的不可達函式（deadcode）："
  echo "$unexpected"
  status=1
fi
if [ -n "$stale" ]; then
  echo "::error::scripts/ci/deadcode-allowlist.txt 有過期項目（函式已刪除或已可達），請移除："
  echo "$stale"
  status=1
fi
if [ "$status" -eq 0 ]; then
  echo "OK  deadcode（0 新增死碼，白名單 $(wc -l < "$expected") 項均有效）"
fi
exit "$status"
