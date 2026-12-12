#!/usr/bin/env bash
# NFR-TEST-3：核心與安全關鍵 package 的涵蓋率不得低於門檻（棘輪守護）。
# 可透過 COVERAGE_THRESHOLD 覆寫預設門檻（80%）。
set -euo pipefail

DEFAULT_THRESHOLD="${COVERAGE_THRESHOLD:-80}"

# 格式："<package>[:<threshold>]"；未指定門檻時使用 DEFAULT_THRESHOLD。
SPECS=(
  "./internal/subtitle"
  "./internal/pipeline"
  "./internal/queue"
  "./internal/netguard"
  "./internal/profile"
  "./internal/auth"
  "./internal/pathguard"
  "./internal/cost"
  "./internal/bundle"
  "./internal/bundleops"
  "./internal/estimate"
  "./internal/playground"
  "./internal/notes"
  "./internal/vault"
  "./internal/hub/hubauth:70"
  "./internal/hub/hubrepo:65"
)

fail=0
for spec in "${SPECS[@]}"; do
  pkg="${spec%%:*}"
  if [[ "$spec" == *:* ]]; then
    thr="${spec##*:}"
  else
    thr="$DEFAULT_THRESHOLD"
  fi
  out="$(go test -count=1 -cover "$pkg")" || { echo "$out"; echo "::error::$pkg 測試失敗"; exit 1; }
  echo "$out"
  pct="$(sed -n 's/.*coverage: \([0-9.]*\)% of statements.*/\1/p' <<<"$out" | head -n1)"
  if [ -z "$pct" ]; then
    echo "::error::$pkg 讀不到涵蓋率"
    fail=1
    continue
  fi
  if awk -v p="$pct" -v t="$thr" 'BEGIN { exit !(p < t) }'; then
    echo "::error::$pkg 涵蓋率 ${pct}% 低於 ${thr}%"
    fail=1
  else
    echo "OK  $pkg ${pct}% (>= ${thr}%)"
  fi
done
exit "$fail"
