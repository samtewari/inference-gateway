#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-2}"
CAPACITY_RPS="${CAPACITY_RPS:-20}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
BACKEND_PORT="${BACKEND_PORT:-19020}"
GATEWAY_PORT="${GATEWAY_PORT:-18020}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/admission-${TS}}"

mkdir -p "${OUT_DIR}"
make build
export HOST_LABEL

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 50ms -inter-token 20ms -tokens 10 -model fake-model &
FB_PID=$!
cleanup() {
  kill "${FB_PID}" >/dev/null 2>&1 || true
  wait "${FB_PID}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for mode in enabled disabled; do
  max_in_flight=4
  max_depth=8
  wait_timeout="500ms"
  if [ "${mode}" = "disabled" ]; then
    max_in_flight=10000
    max_depth=10000
    wait_timeout="30s"
  fi
  cfg="${OUT_DIR}/gateway-${mode}.yaml"
  cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
queue:
  max_in_flight: ${max_in_flight}
  max_depth: ${max_depth}
  wait_timeout: ${wait_timeout}
  retry_after: 1s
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
  for mult in 1 2 4; do
    rps=$(( CAPACITY_RPS * mult ))
    ./bin/loadgen \
      -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
      -rps "${rps}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "$(( SEED + mult ))" \
      -concurrency 512 -output-tokens 10 \
      -target-process gateway \
      -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
      -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
      -config-hash "${cfg_hash}" \
      -out-dir "${OUT_DIR}" -name "limiter-${mode}-${mult}x"
  done
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${OUT_DIR}/metrics-${mode}.txt" || true
  kill "${GW_PID}" >/dev/null 2>&1 || true
  wait "${GW_PID}" >/dev/null 2>&1 || true
done
