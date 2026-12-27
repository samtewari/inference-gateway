#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-5}"
RPS="${RPS:-20}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-3s}"
FB1_PORT="${FB1_PORT:-19050}"
FB2_PORT="${FB2_PORT:-19051}"
GATEWAY_PORT="${GATEWAY_PORT:-18050}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/failover-${TS}}"

mkdir -p "${OUT_DIR}"
make build
export HOST_LABEL

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: fb-1
    url: http://127.0.0.1:${FB1_PORT}
    health_path: /health
  - name: fb-2
    url: http://127.0.0.1:${FB2_PORT}
    health_path: /health
health:
  check_interval: 1s
  check_timeout: 500ms
  failure_threshold: 2
  open_duration: 5s
  max_ejection_percent: 50
retry:
  max_attempts: 2
  base_backoff: 20ms
  max_backoff: 100ms
validation:
  strict: false
EOF
cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"

./bin/fakebackend -addr "127.0.0.1:${FB1_PORT}" -ttft 10ms -inter-token 5ms -tokens 8 -model fake-model &
FB1=$!
./bin/fakebackend -addr "127.0.0.1:${FB2_PORT}" -ttft 10ms -inter-token 5ms -tokens 8 -model fake-model &
FB2=$!
./bin/gateway -config "${cfg}" &
GW=$!
cleanup() {
  kill "${GW}" "${FB1}" "${FB2}" >/dev/null 2>&1 || true
  wait "${GW}" "${FB1}" "${FB2}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done

./bin/loadgen -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
  -rps "${RPS}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "${SEED}" \
  -output-tokens 8 -config-hash "${cfg_hash}" \
  -target-process gateway -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
  -backend-addrs "127.0.0.1:${FB1_PORT},127.0.0.1:${FB2_PORT}" \
  -out-dir "${OUT_DIR}" -name "failover" &
LG=$!

sleep 10
echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) killing fb-1" > "${OUT_DIR}/events.log"
kill "${FB1}" >/dev/null 2>&1 || true
wait "${FB1}" >/dev/null 2>&1 || true

sleep 10
echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) restarting fb-1" >> "${OUT_DIR}/events.log"
./bin/fakebackend -addr "127.0.0.1:${FB1_PORT}" -ttft 10ms -inter-token 5ms -tokens 8 -model fake-model &
FB1=$!

wait "${LG}"
curl -sf "http://127.0.0.1:${GATEWAY_PORT}/metrics" > "${OUT_DIR}/metrics.txt" || true
