#!/usr/bin/env bash
set -euo pipefail

MODEL_PATH="${MODEL_PATH:-}"
BACKEND_PORT="${BACKEND_PORT:-8001}"
GATEWAY_PORT="${GATEWAY_PORT:-8080}"
THREADS="${THREADS:-$(nproc)}"
CTX_SIZE="${CTX_SIZE:-2048}"
RPS_LIST="${RPS_LIST:-1 2 4}"
DURATION="${DURATION:-15s}"
WARMUP="${WARMUP:-3s}"
OUT_DIR="${OUT_DIR:-docs/benchmarks}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"

if ! command -v llama-server >/dev/null 2>&1; then
  echo "llama-server not found; skipping benchmark" >&2
  exit 1
fi

if [ -z "${MODEL_PATH}" ] || [ ! -f "${MODEL_PATH}" ]; then
  echo "MODEL_PATH must point to an existing GGUF model file" >&2
  exit 1
fi

if [ ! -x bin/loadgen ] || [ ! -x bin/gateway ]; then
  make build
fi

mkdir -p "${OUT_DIR}"

llama-server \
  --model "${MODEL_PATH}" \
  --host 127.0.0.1 \
  --port "${BACKEND_PORT}" \
  --threads "${THREADS}" \
  --ctx-size "${CTX_SIZE}" &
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

for _ in $(seq 1 60); do
  if curl -sf "http://127.0.0.1:${GATEWAY_PORT}/readyz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

for rps in ${RPS_LIST}; do
  ./bin/loadgen \
    -url "http://127.0.0.1:${BACKEND_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" \
    -target-process llama-server-direct \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${OUT_DIR}" -name "llamacpp-direct-${rps}rps-${TS}"

  ./bin/loadgen \
    -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" \
    -target-process gateway \
    -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${OUT_DIR}" -name "llamacpp-gateway-${rps}rps-${TS}"
done
