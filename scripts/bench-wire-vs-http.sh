#!/usr/bin/env bash
set -euo pipefail

HOST_LABEL="${HOST_LABEL:-local}"
SEED="${SEED:-6}"
COUNT="${COUNT:-200}"
BACKEND_PORT="${BACKEND_PORT:-19070}"
GATEWAY_PORT="${GATEWAY_PORT:-18070}"
TCP_PORT="${TCP_PORT:-19071}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${OUT_DIR:-docs/benchmarks/wire-vs-http-${TS}}"

mkdir -p "${OUT_DIR}"
make build

cfg="${OUT_DIR}/gateway.yaml"
cat > "${cfg}" <<EOF
listen_addr: "127.0.0.1:${GATEWAY_PORT}"
backends:
  - name: fb-0
    url: http://127.0.0.1:${BACKEND_PORT}
    health_path: /health
tcp:
  listen_addr: "127.0.0.1:${TCP_PORT}"
validation:
  strict: false
EOF
cfg_hash="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "${cfg}")"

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

python3 - "${GATEWAY_PORT}" "${TCP_PORT}" "${COUNT}" "${HOST_LABEL}" "${cfg_hash}" "${SEED}" "${OUT_DIR}/summary.json" <<'PY'
import json, math, socket, struct, sys, time, urllib.request

gw_port, tcp_port, count = int(sys.argv[1]), int(sys.argv[2]), int(sys.argv[3])
host_label, cfg_hash, seed, out_path = sys.argv[4], sys.argv[5], int(sys.argv[6]), sys.argv[7]
payload = json.dumps({"model": "fake-model", "stream": True, "messages": [{"role": "user", "content": "bench"}]}).encode()

def pct(xs, p):
    if not xs:
        return 0.0
    xs = sorted(xs)
    idx = max(0, min(len(xs) - 1, math.ceil((p / 100.0) * len(xs)) - 1))
    return xs[idx]

http_lats = []
t0 = time.perf_counter()
for _ in range(count):
    s = time.perf_counter()
    req = urllib.request.Request(
        f"http://127.0.0.1:{gw_port}/v1/chat/completions",
        data=payload,
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req) as resp:
        resp.read()
    http_lats.append((time.perf_counter() - s) * 1000.0)
http_total = time.perf_counter() - t0

def recv_exact(sock, n):
    buf = bytearray()
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise RuntimeError("eof")
        buf.extend(chunk)
    return bytes(buf)

wire_lats = []
t0 = time.perf_counter()
with socket.create_connection(("127.0.0.1", tcp_port), timeout=10) as sock:
    sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    for _ in range(count):
        s = time.perf_counter()
        sock.sendall(struct.pack(">IB", len(payload), 0x01) + payload)
        while True:
            hdr = recv_exact(sock, 5)
            length, mtype = struct.unpack(">IB", hdr)
            if length:
                recv_exact(sock, length)
            if mtype == 0x03:
                break
            if mtype == 0x04:
                raise RuntimeError("wire error frame")
        wire_lats.append((time.perf_counter() - s) * 1000.0)
wire_total = time.perf_counter() - t0

res = {
    "host_label": host_label,
    "config_hash": cfg_hash,
    "seed": seed,
    "count": count,
    "http": {"throughput_rps": count / http_total, "p50_ms": pct(http_lats, 50), "p99_ms": pct(http_lats, 99)},
    "tcp_wire": {"throughput_rps": count / wire_total, "p50_ms": pct(wire_lats, 50), "p99_ms": pct(wire_lats, 99)},
}
with open(out_path, "w") as f:
    json.dump(res, f, indent=2)
    f.write("\n")
print(json.dumps(res, indent=2))
PY
