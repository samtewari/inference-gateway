#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-7}"
RPS="${RPS:-20}"
DURATION="${DURATION:-15m}"
WARMUP="${WARMUP:-10s}"
SAMPLE_INTERVAL="${SAMPLE_INTERVAL:-10}"
BACKEND_PORT="${BACKEND_PORT:-19080}"
GATEWAY_PORT="${GATEWAY_PORT:-18080}"
PPROF_PORT="${PPROF_PORT:-16080}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/soak-${TS}}"

mkdir -p "${OUT_DIR}"
make build
export HOST_LABEL

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
pprof_addr: "127.0.0.1:${PPROF_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
validation:
  strict: false
EOF
cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"

./bin/fakebackend -addr "127.0.0.1:${BACKEND_PORT}" -ttft 10ms -inter-token 5ms -tokens 8 -model fake-model &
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

SAMPLES_CSV="${OUT_DIR}/samples.csv"
echo "timestamp,rss_kb,goroutines,heap_alloc_bytes" > "${SAMPLES_CSV}"
(
  while kill -0 "${GW}" >/dev/null 2>&1; do
    ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    rss="$(ps -p "${GW}" -o rss= 2>/dev/null | tr -d ' ' || echo 0)"
    gcount="$(curl -sf "http://127.0.0.1:${PPROF_PORT}/debug/pprof/goroutine?debug=1" 2>/dev/null | head -n 1 | awk '{print $4}' || echo 0)"
    heap="$(curl -sf "http://127.0.0.1:${PPROF_PORT}/debug/pprof/heap?debug=1" 2>/dev/null | awk '/# HeapAlloc =/ {print $4; exit}' || echo 0)"
    echo "${ts},${rss:-0},${gcount:-0},${heap:-0}" >> "${SAMPLES_CSV}"
    sleep "${SAMPLE_INTERVAL}"
  done
) &
SMP=$!

./bin/loadgen -url "http://127.0.0.1:${GATEWAY_PORT}/v1/chat/completions" \
  -rps "${RPS}" -duration "${DURATION}" -warmup "${WARMUP}" -seed "${SEED}" \
  -output-tokens 8 -config-hash "${cfg_hash}" \
  -target-process gateway -gateway-addr "127.0.0.1:${GATEWAY_PORT}" \
  -backend-addrs "127.0.0.1:${BACKEND_PORT}" \
  -out-dir "${OUT_DIR}" -name "soak"

kill "${SMP}" >/dev/null 2>&1 || true
wait "${SMP}" >/dev/null 2>&1 || true

python3 - "${SAMPLES_CSV}" "${OUT_DIR}" <<'PY'
import csv, json, os, sys

csv_path, out_dir = sys.argv[1], sys.argv[2]
rows = list(csv.DictReader(open(csv_path)))
if len(rows) < 6:
    res = {"status": "insufficient_samples", "samples": len(rows)}
else:
    q = max(1, len(rows) // 4)
    def avg(slice_rows, key):
        vals = [float(r[key]) for r in slice_rows]
        return sum(vals) / len(vals)
    rss_start, rss_end = avg(rows[:q], "rss_kb"), avg(rows[-q:], "rss_kb")
    g_start, g_end = avg(rows[:q], "goroutines"), avg(rows[-q:], "goroutines")
    h_start, h_end = avg(rows[:q], "heap_alloc_bytes"), avg(rows[-q:], "heap_alloc_bytes")
    leak = (rss_end > rss_start * 1.25 and rss_end - rss_start > 16384) or (g_end > g_start + 10) or (h_end > h_start * 1.5 and h_end - h_start > 10485760)
    res = {
        "status": "fail" if leak else "pass",
        "samples": len(rows),
        "rss_kb_first_q": rss_start,
        "rss_kb_last_q": rss_end,
        "goroutines_first_q": g_start,
        "goroutines_last_q": g_end,
        "heap_bytes_first_q": h_start,
        "heap_bytes_last_q": h_end,
    }
with open(os.path.join(out_dir, "soak-check.json"), "w") as f:
    json.dump(res, f, indent=2)
    f.write("\n")
print(json.dumps(res, indent=2))

try:
    import matplotlib
    matplotlib.use("Agg")
    import matplotlib.pyplot as plt
    xs = list(range(len(rows)))
    fig, axes = plt.subplots(3, 1, figsize=(8, 7), sharex=True)
    axes[0].plot(xs, [float(r["rss_kb"]) for r in rows]); axes[0].set_ylabel("RSS (KB)")
    axes[1].plot(xs, [float(r["goroutines"]) for r in rows]); axes[1].set_ylabel("Goroutines")
    axes[2].plot(xs, [float(r["heap_alloc_bytes"]) for r in rows]); axes[2].set_ylabel("Heap (B)")
    axes[2].set_xlabel("Sample")
    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "soak.png"))
    plt.close(fig)
except ImportError:
    print("matplotlib not installed; skipping soak.png")
PY
