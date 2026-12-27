#!/usr/bin/env bash
set -euo pipefail

OUT_DIR="${OUT_DIR:-docs/benchmarks/micro-$(date -u +%Y%m%dT%H%M%SZ)}"
COUNT="${COUNT:-10}"
COMPARE_BASE="${1:-}"

mkdir -p "${OUT_DIR}"
OUT_FILE="${OUT_DIR}/bench.txt"
go test -run='^$' -bench=. -benchmem -count="${COUNT}" ./internal/wire ./internal/queue ./internal/router ./internal/server | tee "${OUT_FILE}"

if [ -n "${COMPARE_BASE}" ]; then
  if ! command -v benchstat >/dev/null 2>&1; then
    echo "benchstat not found; install with: go install golang.org/x/perf/cmd/benchstat@latest" >&2
    exit 1
  fi
  benchstat "${COMPARE_BASE}" "${OUT_FILE}" | tee "${OUT_DIR}/benchstat.txt"
fi
