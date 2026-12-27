#!/usr/bin/env bash
set -euo pipefail

# Host sizing note: the target development host has 16 threads and about 7.4 GB of RAM.
# Use a 4-bit quantized model of roughly 3B parameters or smaller so two llama-server
# instances fit comfortably in memory alongside the gateway and load generator.

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-1}"
LLAMA_SERVER_BIN="${LLAMA_SERVER_BIN:-}"
MODEL_PATH="${MODEL_PATH:-}"
BACKEND_PORT_1="${BACKEND_PORT_1:-8001}"
BACKEND_PORT_2="${BACKEND_PORT_2:-8002}"
GATEWAY_PORT="${GATEWAY_PORT:-8080}"
THREADS="${THREADS:-4}"
PARALLEL="${PARALLEL:-2}"
CTX_SIZE="${CTX_SIZE:-2048}"
MAX_TOKENS="${MAX_TOKENS:-64}"
PROMPT_FILE="${PROMPT_FILE:-}"
RPS_LIST="${RPS_LIST:-0.25 0.5 1 2}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/llamacpp-${TS}}"

if [ -z "${LLAMA_SERVER_BIN}" ]; then
  if command -v llama-server >/dev/null 2>&1; then
    LLAMA_SERVER_BIN="$(command -v llama-server)"
  else
    echo "LLAMA_SERVER_BIN is unset and llama-server is not in PATH; skipping benchmark" >&2
    exit 1
  fi
fi

if [ ! -x "${LLAMA_SERVER_BIN}" ]; then
  echo "LLAMA_SERVER_BIN is not executable: ${LLAMA_SERVER_BIN}" >&2
  exit 1
fi

if [ -z "${MODEL_PATH}" ] || [ ! -f "${MODEL_PATH}" ]; then
  echo "MODEL_PATH must point to an existing GGUF model file (~3B 4-bit recommended for 7.4 GB RAM / 16 threads)" >&2
  exit 1
fi

if [ ! -x bin/loadgen ] || [ ! -x bin/gateway ]; then
  make build
fi

STAGE_DIR="$(mktemp -d)"
P1=""
P2=""
GW=""
cleanup() {
  for pid in "${GW}" "${P1}" "${P2}"; do
    if [ -n "${pid}" ]; then
      kill "${pid}" >/dev/null 2>&1 || true
      wait "${pid}" >/dev/null 2>&1 || true
    fi
  done
  rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

CFG="${STAGE_DIR}/gateway.yaml"
cat > "${CFG}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: llama-1
    url: http://127.0.0.1:${BACKEND_PORT_1}
    health_path: /health
  - name: llama-2
    url: http://127.0.0.1:${BACKEND_PORT_2}
    health_path: /health
routing:
  policy: lor_ewma
validation:
  strict: false
EOF
CFG_HASH="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${CFG}")"

"${LLAMA_SERVER_BIN}" \
  --model "${MODEL_PATH}" \
  --host 127.0.0.1 \
  --port "${BACKEND_PORT_1}" \
  --threads "${THREADS}" \
  --parallel "${PARALLEL}" \
  --ctx-size "${CTX_SIZE}" > "${STAGE_DIR}/llama-1.log" 2>&1 &
P1=$!

"${LLAMA_SERVER_BIN}" \
  --model "${MODEL_PATH}" \
  --host 127.0.0.1 \
  --port "${BACKEND_PORT_2}" \
  --threads "${THREADS}" \
  --parallel "${PARALLEL}" \
  --ctx-size "${CTX_SIZE}" > "${STAGE_DIR}/llama-2.log" 2>&1 &
P2=$!

./bin/gateway -config "${CFG}" > "${STAGE_DIR}/gateway.log" 2>&1 &
GW=$!

ready=0
for _ in $(seq 1 120); do
  if curl -sf "http://127.0.0.1:${BACKEND_PORT_1}/health" >/dev/null 2>&1 \
    && curl -sf "http://127.0.0.1:${BACKEND_PORT_2}/health" >/dev/null 2>&1 \
    && curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done

if [ "${ready}" -ne 1 ]; then
  echo "backends or gateway failed to become ready; no results written" >&2
  exit 1
fi

PROMPT_ARGS=()
if [ -n "${PROMPT_FILE}" ]; then
  if [ ! -f "${PROMPT_FILE}" ]; then
    echo "PROMPT_FILE not found: ${PROMPT_FILE}" >&2
    exit 1
  fi
  PROMPT_ARGS=(-prompt-file "${PROMPT_FILE}")
fi

export HOST_LABEL
for rps in ${RPS_LIST}; do
  ./bin/loadgen \
    -url "http://127.0.0.1:${BACKEND_PORT_1}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -seed "${SEED}" \
    -max-tokens "${MAX_TOKENS}" "${PROMPT_ARGS[@]}" \
    -config-hash "${CFG_HASH}" \
    -target-process llama-server-direct \
    -backend-addrs "127.0.0.1:${BACKEND_PORT_1}" \
    -out-dir "${STAGE_DIR}" -name "llamacpp-direct-${rps}rps"

  ./bin/loadgen \
    -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -seed "${SEED}" \
    -max-tokens "${MAX_TOKENS}" "${PROMPT_ARGS[@]}" \
    -config-hash "${CFG_HASH}" \
    -target-process gateway \
    -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
    -backend-addrs "127.0.0.1:${BACKEND_PORT_1},127.0.0.1:${BACKEND_PORT_2}" \
    -out-dir "${STAGE_DIR}" -name "llamacpp-gateway-${rps}rps"
done

curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${STAGE_DIR}/metrics.txt"
grep -E 'inference_gateway_backend_requests_total|inference_gateway_backend_latency_seconds' "${STAGE_DIR}/metrics.txt" > "${STAGE_DIR}/backend-share.txt" || true

mkdir -p "$(dirname "${OUT_DIR}")"
mv "${STAGE_DIR}" "${OUT_DIR}"
trap - EXIT
for pid in "${GW}" "${P1}" "${P2}"; do
  kill "${pid}" >/dev/null 2>&1 || true
  wait "${pid}" >/dev/null 2>&1 || true
done
echo "results written to ${OUT_DIR}"
