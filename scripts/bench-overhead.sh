#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-1}"
RPS_LIST="${RPS_LIST:-50 100 200 500 1000}"
DURATION="${DURATION:-60s}"
WARMUP="${WARMUP:-10s}"
REPS="${REPS:-3}"
BACKEND_PORT="${BACKEND_PORT:-19010}"
GATEWAY_PORT="${GATEWAY_PORT:-18010}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/overhead-${TS}}"

mkdir -p "${OUT_DIR}"
make build

export HOST_LABEL
CFG_FILE="${OUT_DIR}/gateway.yaml"
cat > "${CFG_FILE}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
queue:
  max_in_flight: 1024
  max_depth: 2048
  wait_timeout: 10s
  retry_after: 1s
validation:
  strict: false
EOF
CFG_HASH="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${CFG_FILE}")"

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 5ms -inter-token 1ms -tokens 8 -model fake-model &
FB_PID=$!
./bin/gateway -config "${CFG_FILE}" &
GW_PID=$!
cleanup() {
  kill "${GW_PID}" "${FB_PID}" >/dev/null 2>&1 || true
  wait "${GW_PID}" "${FB_PID}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  if curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 0.1
done

sample_proc() {
  local pid="$1" out="$2"
  echo "timestamp,cpu_pct,rss_kb" > "${out}"
  while kill -0 "${pid}" >/dev/null 2>&1; do
    ps -p "${pid}" -o pcpu=,rss= 2>/dev/null | awk -v ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{print ts "," $1 "," $2}' >> "${out}" || true
    sleep 1
  done
}

for rep in $(seq 1 "${REPS}"); do
  for rps in ${RPS_LIST}; do
    run_seed=$(( SEED + rep * 1000 + rps ))
    order="direct gateway"
    if [ $(( rep % 2 )) -eq 0 ]; then
      order="gateway direct"
    fi
    for mode in ${order}; do
      name="${mode}-rps${rps}-rep${rep}"
      sample_proc "${GW_PID}" "${OUT_DIR}/${name}-proc.csv" &
      SMP_PID=$!
      if [ "${mode}" = "direct" ]; then
        ./bin/loadgen \
          -url "http://127.0.0.1:${BACKEND_PORT}/v1/chat/completions" \
          -rps "${rps}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "${run_seed}" \
          -concurrency 1024 -output-tokens 8 \
          -target-process fakebackend-direct \
          -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
          -config-hash "${CFG_HASH}" \
          -out-dir "${OUT_DIR}" -name "${name}"
      else
        ./bin/loadgen \
          -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
          -rps "${rps}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "${run_seed}" \
          -concurrency 1024 -output-tokens 8 \
          -target-process gateway \
          -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
          -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
          -config-hash "${CFG_HASH}" \
          -out-dir "${OUT_DIR}" -name "${name}"
      fi
      kill "${SMP_PID}" >/dev/null 2>&1 || true
      wait "${SMP_PID}" >/dev/null 2>&1 || true
    done
  done
done

python3 scripts/analyze.py "${OUT_DIR}"
