#!/usr/bin/env bash
set -euo pipefail

IFACE="${1:-lo}"
PORT="${2:-9091}"
DURATION="${3:-15}"
OUT_DIR="docs/captures"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_FILE="${OUT_DIR}/wire-${PORT}-${TS}.pcap"

if ! command -v tcpdump >/dev/null 2>&1; then
  echo "tcpdump is required but not installed" >&2
  exit 1
fi

mkdir -p "${OUT_DIR}"
echo "Capturing TCP port ${PORT} on ${IFACE} for ${DURATION}s -> ${OUT_FILE}"
exec tcpdump -i "${IFACE}" -G "${DURATION}" -W 1 -w "${OUT_FILE}" "tcp port ${PORT}"
