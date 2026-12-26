#!/usr/bin/env bash
set -euo pipefail

MODEL="${MODEL:-}"
BACKEND_PORT="${BACKEND_PORT:-8000}"
GATEWAY_PORT="${GATEWAY_PORT:-8080}"
RPS_LIST="${RPS_LIST:-2 5 10 20}"
DURATION="${DURATION:-15s}"
WARMUP="${WARMUP:-3s}"
OUT_DIR="${OUT_DIR:-docs/benchmarks}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"

if ! command -v vllm >/dev/null 2>&1; then
  echo "vllm not found; skipping benchmark" >&2
  exit 1
fi

if ! command -v nvidia-smi >/dev/null 2>&1 || ! nvidia-smi >/dev/null 2>&1; then
  echo "NVIDIA GPU not detected; skipping vLLM benchmark" >&2
  exit 1
fi

if [ -z "${MODEL}" ]; then
  echo "MODEL env var is required for vLLM benchmark" >&2
  exit 1
fi

if [ ! -x bin/loadgen ] || [ ! -x bin/gateway ]; then
  make build
fi

mkdir -p "${OUT_DIR}"

vllm serve "${MODEL}" --host 127.0.0.1 --port "${BACKEND_PORT}" --dtype auto &
BACKEND_PID=$!
GATEWAY_LISTEN_ADDR="127.0.0.1:${GATEWAY_PORT}" \
GATEWAY_BACKENDS="http://127.0.0.1:${BACKEND_PORT}" \
./bin/gateway &
GW_PID=$!

cleanup() {
  kill "${GW_PID}" "${BACKEND_PID}" >/dev/null 2>&1 || true
  wait "${GW_PID}" "${BACKEND_PID}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 120); do
  if curl -sf "http://127.0.0.1:${GATEWAY_PORT}/readyz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

for rps in ${RPS_LIST}; do
  ./bin/loadgen \
    -url "http://127.0.0.1:${BACKEND_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -model "${MODEL}" \
    -target-process vllm-direct \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${OUT_DIR}" -name "vllm-direct-${rps}rps-${TS}"

  ./bin/loadgen \
    -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -model "${MODEL}" \
    -target-process gateway \
    -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${OUT_DIR}" -name "vllm-gateway-${rps}rps-${TS}"
done
