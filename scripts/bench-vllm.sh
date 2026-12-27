#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-gpu-host}"
SEED="${SEED:-1}"
MODEL="${MODEL:-}"
BACKEND_PORT="${BACKEND_PORT:-8000}"
GATEWAY_PORT="${GATEWAY_PORT:-8080}"
MAX_TOKENS="${MAX_TOKENS:-128}"
PROMPT_FILE="${PROMPT_FILE:-}"
RPS_LIST="${RPS_LIST:-2 5 10 20}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/vllm-${TS}}"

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

STAGE_DIR="$(mktemp -d)"
BACKEND_PID=""
GW_PID=""
cleanup() {
  for pid in "${GW_PID}" "${BACKEND_PID}"; do
    if [ -n "${pid}" ]; then
      kill "${pid}" >/dev/null 2>&1 || true
      wait "${pid}" >/dev/null 2>&1 || true
    fi
  done
  rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

nvidia-smi > "${STAGE_DIR}/nvidia-smi.txt"
nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader > "${STAGE_DIR}/gpu-model.txt"

CFG="${STAGE_DIR}/gateway.yaml"
cat > "${CFG}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: vllm-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
validation:
  strict: false
EOF
CFG_HASH="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${CFG}")"

vllm serve "${MODEL}" --host 127.0.0.1 --port "${BACKEND_PORT}" --dtype auto > "${STAGE_DIR}/vllm.log" 2>&1 &
BACKEND_PID=$!
./bin/gateway -config "${CFG}" > "${STAGE_DIR}/gateway.log" 2>&1 &
GW_PID=$!

ready=0
for _ in $(seq 1 180); do
  if curl -sf "http://127.0.0.1:${BACKEND_PORT}/health" >/dev/null 2>&1 \
    && curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done

if [ "${ready}" -ne 1 ]; then
  echo "vllm or gateway failed to become ready; no results written" >&2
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
    -url "http://127.0.0.1:${BACKEND_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -seed "${SEED}" \
    -model "${MODEL}" -max-tokens "${MAX_TOKENS}" "${PROMPT_ARGS[@]}" \
    -config-hash "${CFG_HASH}" \
    -target-process vllm-direct \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${STAGE_DIR}" -name "vllm-direct-${rps}rps"

  ./bin/loadgen \
    -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -rps "${rps}" -warmup "${WARMUP}" -duration "${DURATION}" -seed "${SEED}" \
    -model "${MODEL}" -max-tokens "${MAX_TOKENS}" "${PROMPT_ARGS[@]}" \
    -config-hash "${CFG_HASH}" \
    -target-process gateway \
    -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
    -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
    -out-dir "${STAGE_DIR}" -name "vllm-gateway-${rps}rps"
done

curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${STAGE_DIR}/metrics.txt"
mkdir -p "$(dirname "${OUT_DIR}")"
mv "${STAGE_DIR}" "${OUT_DIR}"
trap - EXIT
for pid in "${GW_PID}" "${BACKEND_PID}"; do
  kill "${pid}" >/dev/null 2>&1 || true
  wait "${pid}" >/dev/null 2>&1 || true
done
echo "results written to ${OUT_DIR}"
