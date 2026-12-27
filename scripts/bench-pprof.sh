#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-8}"
RPS="${RPS:-100}"
PROFILE_SECONDS="${PROFILE_SECONDS:-30}"
BACKEND_PORT="${BACKEND_PORT:-19090}"
GATEWAY_PORT="${GATEWAY_PORT:-18090}"
PPROF_PORT="${PPROF_PORT:-16090}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/pprof-${TS}}"

mkdir -p "${OUT_DIR}"
make build

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
pprof_addr: "127.0.0.1:${PPROF_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
queue:
  max_in_flight: 256
  max_depth: 512
validation:
  strict: false
EOF

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 5ms -inter-token 1ms -tokens 8 -model fake-model &
FB=$!
./bin/gateway -config "${cfg}" &
GW=$!
cleanup() {
  kill "${GW}" "${FB}" >/dev/null 2>&1 || true
  wait "${GW}" "${FB}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done

export HOST_LABEL
./bin/loadgen -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
  -rps "${RPS}" -duration "$(( PROFILE_SECONDS + 5 ))s" -warmup 2s -seed "${SEED}" \
  -output-tokens 8 -out-dir "${OUT_DIR}" -name "load" &
LG=$!

sleep 3
curl -sf "http://127.0.0.1:${PPROF_PORT}/debug/pprof/profile?seconds=${PROFILE_SECONDS}" -o "${OUT_DIR}/cpu.prof"
curl -sf "http://127.0.0.1:${PPROF_PORT}/debug/pprof/heap" -o "${OUT_DIR}/heap.prof"
wait "${LG}"
echo "profiles written to ${OUT_DIR}/cpu.prof and ${OUT_DIR}/heap.prof"
