#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
STREAMS="${STREAMS:-16}"
BACKEND_PORT="${BACKEND_PORT:-19060}"
GATEWAY_PORT="${GATEWAY_PORT:-18060}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/shutdown-${TS}}"

mkdir -p "${OUT_DIR}"
make build

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
shutdown_timeout: 15s
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
validation:
  strict: false
EOF
cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 100ms -inter-token 100ms -tokens 20 -model fake-model &
FB=$!
./bin/gateway -config "${cfg}" &
GW=$!
cleanup() {
  kill "${FB}" >/dev/null 2>&1 || true
  wait "${FB}" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  curl -sf "http://127.0.0.1:${GATEWAY_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done

PIDS=()
for i in $(seq 1 "${STREAMS}"); do
  curl -sN "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
    -H 'Content-Type: application/json' \
    -d '{"model":"fake-model","stream":true,"messages":[{"role":"user","content":"drain"}]}' \
    > "${OUT_DIR}/stream-${i}.sse" &
  PIDS+=($!)
done

sleep 0.5
kill -TERM "${GW}"
for p in "${PIDS[@]}"; do
  wait "${p}" || true
done
wait "${GW}" || true

truncated=0
completed=0
for i in $(seq 1 "${STREAMS}"); do
  if grep -q '\[DONE\]' "${OUT_DIR}/stream-${i}.sse"; then
    completed=$(( completed + 1 ))
  else
    truncated=$(( truncated + 1 ))
  fi
done

python3 - "${OUT_DIR}/summary.json" "${HOST_LABEL}" "${cfg_hash}" "${STREAMS}" "${completed}" "${truncated}" <<'PY'
import json, sys
out, host, cfg_hash, streams, ok, trunc = sys.argv[1:7]
with open(out, "w") as f:
    json.dump({
        "host_label": host,
        "config_hash": cfg_hash,
        "streams": int(streams),
        "completed": int(ok),
        "truncated": int(trunc),
    }, f, indent=2)
    f.write("\n")
PY
echo "completed=${completed} truncated=${truncated}"
