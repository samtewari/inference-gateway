#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-3}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-3s}"
BACKEND_PORT="${BACKEND_PORT:-19030}"
GATEWAY_PORT="${GATEWAY_PORT:-18030}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/priority-${TS}}"

mkdir -p "${OUT_DIR}"
make build
export HOST_LABEL

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
queue:
  max_in_flight: 2
  max_depth: 64
  wait_timeout: 10s
  retry_after: 1s
validation:
  strict: false
EOF
cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 40ms -inter-token 15ms -tokens 8 -model fake-model &
FB_PID=$!
./bin/gateway -config "${cfg}" &
GW_PID=$!
cleanup() {
  kill "${GW_PID}" "${FB_PID}" >/dev/null 2>&1 || true
  wait "${GW_PID}" "${FB_PID}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done

./bin/loadgen -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
  -rps 10 -duration "${DURATION}" -warmup "${WARMUP}" -seed "${SEED}" \
  -priority 10 -output-tokens 8 -config-hash "${cfg_hash}" \
  -target-process gateway -gateway-addr "127.0.0.1:${GATEWAY_PORT}" -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
  -out-dir "${OUT_DIR}" -name "priority-high" &
P1=$!
./bin/loadgen -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
  -rps 10 -duration "${DURATION}" -warmup "${WARMUP}" -seed "$(( SEED + 1 ))" \
  -priority 0 -output-tokens 8 -config-hash "${cfg_hash}" \
  -target-process gateway -gateway-addr "127.0.0.1:${GATEWAY_PORT}" -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
  -out-dir "${OUT_DIR}" -name "priority-low" &
P2=$!

wait "${P1}" "${P2}"
curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${OUT_DIR}/metrics.txt" || true
