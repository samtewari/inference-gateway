#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-4}"
RPS="${RPS:-40}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
FAST_PORT="${FAST_PORT:-19040}"
SLOW_PORT="${SLOW_PORT:-19041}"
GATEWAY_PORT="${GATEWAY_PORT:-18040}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/routing-${TS}}"

mkdir -p "${OUT_DIR}"
make build
export HOST_LABEL

./bin/fakebackend -addr "127.0.0.1:${FAST_PORT}" -ttft 10ms -inter-token 5ms -tokens 8 -model fake-model &
FB1=$!
./bin/fakebackend -addr "127.0.0.1:${SLOW_PORT}" -ttft 80ms -inter-token 20ms -tokens 8 -model fake-model &
FB2=$!
cleanup() {
  kill "${FB1}" "${FB2}" >/dev/null 2>&1 || true
  wait "${FB1}" "${FB2}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for policy in lor_ewma round_robin; do
  cfg="${OUT_DIR}/gateway-${policy}.yaml"
  cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
routing:
  policy: ${policy}
backends:
  - name: fast
    url: http://127.0.0.1:${FAST_PORT}
    health_path: /health
  - name: slow
    url: http://127.0.0.1:${SLOW_PORT}
    health_path: /health
validation:
  strict: false
EOF
  cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"
  ./bin/gateway -config "${cfg}" &
  GW_PID=$!
  for _ in $(seq 1 50); do
    curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1 && break
    sleep 0.1
  done
  ./bin/loadgen \
    -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -rps "${RPS}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "${SEED}" \
    -output-tokens 8 -config-hash "${cfg_hash}" \
    -target-process gateway -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
    -backend-addrs "127.0.0.1:${FAST_PORT},127.0.0.1:${SLOW_PORT}" \
    -out-dir "${OUT_DIR}" -name "routing-${policy}"
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${OUT_DIR}/metrics-${policy}.txt" || true
  kill "${GW_PID}" >/dev/null 2>&1 || true
  wait "${GW_PID}" >/dev/null 2>&1 || true
done
