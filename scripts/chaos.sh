#!/usr/bin/env bash
set -euo pipefail

TARGET_URL="${TARGET_URL:-http://127.0.0.1:8080/v1/chat/completions}"
RPS="${RPS:-10}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-3s}"
DELETE_INTERVAL="${DELETE_INTERVAL:-6}"
OUT_DIR="${OUT_DIR:-docs/benchmarks}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_JSON="${OUT_DIR}/chaos-${TS}.json"
LOAD_JSON="${OUT_DIR}/chaos-load-${TS}.json"

for cmd in docker kind kubectl python3; do
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "${cmd} is required but not installed" >&2
    exit 1
  fi
done

if ! docker info >/dev/null 2>&1; then
  echo "Docker daemon is not reachable" >&2
  exit 1
fi

if ! kubectl get deployment inference-gateway >/dev/null 2>&1; then
  echo "inference-gateway deployment not found in current kubectl context" >&2
  exit 1
fi

if [ ! -x bin/loadgen ]; then
  go build -o bin/loadgen ./cmd/loadgen
fi

mkdir -p "${OUT_DIR}"

./bin/loadgen \
  -url "${TARGET_URL}" \
  -rps "${RPS}" \
  -warmup "${WARMUP}" \
  -duration "${DURATION}" \
  -target-process gateway \
  -gateway-addr "127.0.0.1:8080" \
  -backend-addrs "fakebackend:9000" \
  -out-dir "${OUT_DIR}" \
  -name "chaos-load-${TS}" &
LOAD_PID=$!

DELETED_PODS=()
END_EPOCH=$(( $(date +%s) + 25 ))
while kill -0 "${LOAD_PID}" >/dev/null 2>&1 && [ "$(date +%s)" -lt "${END_EPOCH}" ]; do
  sleep "${DELETE_INTERVAL}"
  SELECTOR="app=fakebackend"
  if [ $(( RANDOM % 2 )) -eq 0 ]; then
    SELECTOR="app=inference-gateway"
  fi
  POD="$(kubectl get pods -l "${SELECTOR}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [ -n "${POD}" ]; then
    echo "Deleting pod ${POD} (${SELECTOR})"
    kubectl delete pod "${POD}" --wait=false >/dev/null
    DELETED_PODS+=("${POD}")
  fi
done

wait "${LOAD_PID}"

RECOVERY_START="$(date +%s)"
kubectl rollout status deployment/fakebackend --timeout=120s >/dev/null
kubectl rollout status deployment/inference-gateway --timeout=120s >/dev/null
RECOVERY_END="$(date +%s)"
RECOVERY_SECONDS=$(( RECOVERY_END - RECOVERY_START ))

python3 - "${LOAD_JSON}" "${OUT_JSON}" "${RECOVERY_SECONDS}" "${DELETED_PODS[*]:-}" <<'PY'
import json, sys

load_path, out_path, recovery_s, deleted_raw = sys.argv[1:5]
with open(load_path) as f:
    report = json.load(f)

out = {
    "timestamp": report["timestamp"],
    "topology": report["topology"],
    "machine": report["machine"],
    "deleted_pods": [p for p in deleted_raw.split() if p],
    "recovery_seconds": int(recovery_s),
    "error_rate": report["error_rate"],
    "error_by_status": report["error_by_status"],
    "achieved_rps": report["achieved_rps"],
    "loadgen_report": load_path,
}
with open(out_path, "w") as f:
    json.dump(out, f, indent=2)
    f.write("\n")
print(f"chaos report written to {out_path}")
PY
