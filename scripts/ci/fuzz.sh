#!/usr/bin/env bash
# NFR-SEC-6：分層且可分片執行所有 func Fuzz*，不得 panic。
# 環境變數：
#   FUZZ_TIER           tier1（高風險不可信輸入解析器）| tier2（其餘目標）| all（預設）
#   FUZZ_SHARD          選填，格式為 "<index>/<total>"（1-based，例如 1/3），供 CI matrix 平行分片
#   FUZZ_TOTAL_SECONDS  本次分片的總預算（預設 600 秒），均分給篩選後的目標（每目標至少 5s）
#   FUZZ_TIME           每個目標的 -fuzztime（例如 30s）；設定後覆寫均分
set -euo pipefail

TIER="${FUZZ_TIER:-all}"
SHARD="${FUZZ_SHARD:-}"
TOTAL="${FUZZ_TOTAL_SECONDS:-600}"

# Tier 1：直接接觸不可信外部輸入（字幕、LLM、RSS、媒體、bundle、驗證／防護）的套件。
is_tier1() {
  case "$1" in
    ./internal/bundle|./internal/bundleops|./internal/oidc|./internal/idtoken|./internal/notes|./internal/llm|\
    ./internal/subtitle|./internal/pipeline|./internal/subscription|./internal/podcast|\
    ./internal/media|./internal/frames|./internal/auth|./internal/netguard|./internal/pathguard)
      return 0 ;;
    *)
      return 1 ;;
  esac
}

# 收集 "<package 目錄>\t<目標名稱>"。
mapfile -t all_targets < <(
  grep -rEH --include='*_test.go' '^func Fuzz[A-Za-z0-9_]+\(' . |
    sed -E 's#^(.*)/[^/:]+:func (Fuzz[A-Za-z0-9_]+)\(.*#\1\t\2#' | sort -u
)
if [ "${#all_targets[@]}" -eq 0 ]; then
  echo "::error::找不到任何 Fuzz 目標"
  exit 1
fi

filtered=()
for t in "${all_targets[@]}"; do
  dir="${t%%$'\t'*}"
  case "$TIER" in
    all)   filtered+=("$t") ;;
    tier1) if is_tier1 "$dir"; then filtered+=("$t"); fi ;;
    tier2) if ! is_tier1 "$dir"; then filtered+=("$t"); fi ;;
    *)
      echo "::error::不支援的 FUZZ_TIER=$TIER（限 tier1、tier2、all）"
      exit 1 ;;
  esac
done

targets=()
if [ -n "$SHARD" ]; then
  shard_idx="${SHARD%/*}"
  shard_tot="${SHARD#*/}"
  if ! [[ "$shard_idx" =~ ^[0-9]+$ && "$shard_tot" =~ ^[0-9]+$ ]] || [ "$shard_idx" -lt 1 ] || [ "$shard_idx" -gt "$shard_tot" ]; then
    echo "::error::無效的 FUZZ_SHARD=$SHARD（格式須為 1/N..N/N）"
    exit 1
  fi
  for i in "${!filtered[@]}"; do
    if [ $(( i % shard_tot )) -eq $(( shard_idx - 1 )) ]; then
      targets+=("${filtered[$i]}")
    fi
  done
else
  targets=("${filtered[@]}")
fi

n="${#targets[@]}"
if [ "$n" -eq 0 ]; then
  echo "本次分片（tier=$TIER, shard=${SHARD:-all}）無目標，略過。"
  exit 0
fi

if [ -n "${FUZZ_TIME:-}" ]; then
  per="$FUZZ_TIME"
else
  sec=$(( TOTAL / n ))
  if [ "$sec" -lt 5 ]; then
    sec=5
  fi
  per="${sec}s"
fi
echo "tier=$TIER shard=${SHARD:-all}：共 $n 個 fuzz 目標，每個 $per"

fail=0
for t in "${targets[@]}"; do
  dir="${t%%$'\t'*}"
  name="${t##*$'\t'}"
  echo "=== $dir $name"
  # 每個目標獨立執行；失敗時繼續跑完其他目標，最後一起回報。
  if ! go test "$dir" -run='^$' -fuzz="^${name}\$" -fuzztime="$per"; then
    echo "::error::$dir $name 失敗"
    fail=1
  fi
done
exit "$fail"
