# inference-gateway

[![CI](https://github.com/samtewari/inference-gateway/actions/workflows/ci.yml/badge.svg)](https://github.com/samtewari/inference-gateway/actions/workflows/ci.yml)
[![Go 1.23.4](https://img.shields.io/badge/Go-1.23.4-00ADD8?logo=go)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Production-style LLM inference gateway written in Go.

## Problem Statement

OpenAI-compatible inference servers (such as vLLM and `llama-server`) handle model execution and continuous batching, but leaving them exposed directly to clients leaves edge concerns unsolved: burst traffic overwhelms backend memory, slow or failing backends stall callers, and operational visibility into queue wait, TTFT, and inter-token latency is inconsistent.

`inference-gateway` sits in front of one or more OpenAI-compatible backends to enforce bounded priority admission control, DNS-based per-pod backend discovery, least-outstanding-requests routing with latency EWMA tie-breaking (and `round_robin` baseline), active and passive health checking with per-backend circuit breaking and ejection caps, pre-stream retries gated by a sliding-window retry budget, Prometheus metrics, structured JSON logging, an optional length-prefixed binary TCP protocol, and graceful shutdown draining.

## Architecture

```mermaid
flowchart LR
    HTTPClient["HTTP/SSE Client"] -->|"POST /v1/chat/completions"| HTTPServer["internal/server (Validation + HTTP/SSE Proxy)"]
    TCPClient["TCP Wire Client"] -->|"5-byte framed TCP"| WireServer["internal/wire (TCP Server)"]
    WireServer -->|"wire_bridge.go"| HTTPServer
    Probe["K8s Probes / Prometheus"] -->|"GET /healthz, /readyz, /metrics"| HTTPServer
    Pprof["Profiler (optional)"] -->|"pprof_addr"| PprofSrv["/debug/pprof/*"]

    HTTPServer -->|"X-Priority"| Queue["internal/queue (Priority Limiter)"]
    Queue --> Retry["internal/router (Retry Budget + Backoff)"]
    Retry --> Router["internal/router (LOR+EWMA / Round-Robin Pool)"]
    DNS["internal/router (DNS Discovery)"] -->|"reconcile A records"| Router
    Router --> Health["internal/health (Circuit Breaker + Ejection Cap)"]
    Checker["internal/health (Active Checker)"] -->|"GET health_path"| B1["Backend Pod 1"]
    Checker -->|"GET health_path"| B2["Backend Pod N"]

    Router --> B1
    Router --> B2

    HTTPServer --> Metrics["internal/metrics (Prometheus Registry)"]
    Queue -.-> Metrics
    Retry -.-> Metrics
    Health -.-> Metrics
```

Operational endpoints (`GET /healthz`, `GET /readyz`, `GET /metrics`) bypass the admission queue so scraping and probes remain responsive under saturation.

## Quickstart

### Build and verify

```bash
make build
make lint
make test
```

`make build` produces `bin/gateway`, `bin/fakebackend`, and `bin/loadgen`.

### Run locally with `fakebackend`

```bash
./bin/fakebackend -addr :9000 -ttft 20ms -inter-token 10ms -tokens 12 -model fake-model
```

In a second terminal:

```bash
GATEWAY_LISTEN_ADDR=127.0.0.1:8080 \
GATEWAY_BACKENDS=http://127.0.0.1:9000 \
./bin/gateway
```

Send a streaming request:

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H 'X-Priority: 5' \
  -d '{"model":"fake-model","stream":true,"messages":[{"role":"user","content":"hello"}]}'
```

### Deploy on local `kind`

Requires Docker, `kind`, and `kubectl`:

```bash
./scripts/kind-up.sh
```

`scripts/kind-up.sh` creates the `inference-gateway` kind cluster (`deploy/kind-config.yaml`), builds and loads both image targets from `deploy/Dockerfile`, installs and patches `metrics-server`, and applies `deploy/k8s/overlays/kind` (headless `fakebackend` Service with `backends_dns`).

### Local observability stack

```bash
docker compose -f deploy/observability/docker-compose.yml up --build
```

Starts `gateway`, two `fakebackend` instances, Prometheus (`:9090`), and Grafana (`:3000`, provisioned dashboard).

## Configuration Reference

Pass a YAML file with `-config <path>`. YAML is decoded strictly with `gopkg.in/yaml.v3` (`KnownFields(true)`). Exactly one of static `backends`/`upstream_url` or `backends_dns` must be configured (`internal/config/config.go`).

| YAML Key | Env Override | Default | Description |
| --- | --- | --- | --- |
| `listen_addr` | `GATEWAY_LISTEN_ADDR` | `:8080` | HTTP listen address. |
| `pprof_addr` | `GATEWAY_PPROF_ADDR` | `""` | Optional separate pprof listener address. |
| `upstream_url` | `GATEWAY_UPSTREAM_URL` | `""` | Single backend URL fallback when `backends` and `backends_dns` are empty. |
| `backends` | `GATEWAY_BACKENDS` | `[]` | List of `{name, url, health_path}`; env accepts comma-separated URLs. |
| `backends_dns.service` | `GATEWAY_BACKENDS_DNS_SERVICE` | `""` | Headless Service DNS name for per-pod A-record discovery. |
| `backends_dns.port` | `GATEWAY_BACKENDS_DNS_PORT` | `0` | Target backend port (`1..65535`). |
| `backends_dns.scheme` | — | `http` | `http` or `https`. |
| `backends_dns.health_path` | — | `/health` | Health probe path for discovered pods. |
| `backends_dns.refresh_interval` | `GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL` | `2s` | DNS reconciliation interval. |
| `max_request_body_bytes` | `GATEWAY_MAX_REQUEST_BODY_BYTES` | `1048576` | Request body limit in bytes (`413` if exceeded). |
| `request_timeout` | `GATEWAY_REQUEST_TIMEOUT` | `60s` | Total per-request timeout. |
| `first_byte_timeout` | — | `30s` | Timeout waiting for upstream response headers (`504`). |
| `stream_idle_timeout` | — | `30s` | Mid-stream idle read timeout (emits SSE error event). |
| `shutdown_timeout` | `GATEWAY_SHUTDOWN_TIMEOUT` | `15s` | Graceful drain timeout on `SIGINT`/`SIGTERM`. |
| `request_id_header` | `GATEWAY_REQUEST_ID_HEADER` | `X-Request-ID` | Header propagated and echoed on every response. |
| `ewma_alpha` | — | `0.2` | Smoothing factor in `(0, 1]` for latency EWMA. |
| `routing.policy` | `GATEWAY_ROUTING_POLICY` | `lor_ewma` | `lor_ewma` or `round_robin`. |
| `queue.max_in_flight` | `GATEWAY_QUEUE_MAX_IN_FLIGHT` | `64` | Global maximum concurrent proxied requests. |
| `queue.max_depth` | `GATEWAY_QUEUE_MAX_DEPTH` | `256` | Maximum queued requests awaiting an in-flight slot. |
| `queue.wait_timeout` | `GATEWAY_QUEUE_WAIT_TIMEOUT` | `5s` | Queue wait deadline (`503`). |
| `queue.retry_after` | `GATEWAY_QUEUE_RETRY_AFTER` | `1s` | `Retry-After` value returned on `429`. |
| `health.check_interval` | — | `5s` | Interval between active health probes. |
| `health.check_timeout` | — | `2s` | Timeout per active health probe. |
| `health.failure_threshold` | — | `5` | Consecutive failures before opening a circuit breaker. |
| `health.open_duration` | — | `10s` | Time a circuit stays open before half-open probing. |
| `health.half_open_max_probes` | — | `1` | Concurrent probes permitted in `half_open`. |
| `health.max_ejection_percent` | — | `50` | Caps simultaneous circuit ejections (`0..100`) so at least one backend remains eligible when pool size > 1. |
| `retry.max_attempts` | — | `3` | Maximum pre-stream attempts (initial + retries). |
| `retry.base_backoff` | — | `50ms` | Base delay for full-jitter exponential backoff. |
| `retry.max_backoff` | — | `1s` | Maximum backoff ceiling. |
| `retry.budget_ratio` | — | `0.10` | Sliding-window max retry fraction in `(0, 1]`. |
| `retry.budget_window` | — | `10s` | Sliding-window duration for retry budget. |
| `retry.budget_min_retries` | — | `3` | Minimum retries permitted per window at low traffic. |
| `readiness.require_healthy_backend` | — | `false` | If `false`, `/readyz` stays `200` during backend outages and flips to `503` only when draining. |
| `validation.strict` | — | `true` | Returns `400` for non-JSON `Content-Type`, invalid JSON, or missing/empty `messages`. |
| `tcp.listen_addr` | `GATEWAY_TCP_LISTEN_ADDR` | `""` | Optional TCP wire listener address. |
| `tcp.max_frame_size` | — | `1048576` | Max TCP frame payload size in bytes. |
| `tcp.read_timeout` | — | `10s` | Deadline reading frame payload after header starts. |
| `tcp.write_timeout` | — | `10s` | Deadline enqueueing and writing outbound frames. |
| `tcp.idle_timeout` | — | `60s` | Idle deadline waiting for next frame header. |
| `tcp.keepalive_period` | — | `30s` | TCP keepalive period. |
| `tcp.write_buffer_size` | — | `32` | Bounded outbound frame queue length per connection. |

## Metrics and Endpoints Reference

- `POST /v1/chat/completions`: OpenAI-compatible proxy supporting SSE streaming (per-chunk flushing, trailing SSE error event on mid-stream failure) and non-streaming responses. Optional integer `X-Priority`.
- `GET /healthz`: returns `200 {"status":"ok"}`.
- `GET /readyz`: returns `503 {"status":"draining"}` on `SIGTERM`/`SIGINT`; returns `200 {"status":"ready"}` unless `readiness.require_healthy_backend` is `true` and no backend is eligible.
- `GET /metrics`: Prometheus exposition endpoint using an isolated `*prometheus.Registry` plus Go runtime and process collectors.

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `inference_gateway_queue_depth` | Gauge | — | Requests waiting in admission queue. |
| `inference_gateway_in_flight` | Gauge | — | Active proxied requests. |
| `inference_gateway_queue_wait_seconds` | Histogram | — | Queue wait duration. |
| `inference_gateway_queue_rejections_total` | Counter | `reason` | Queue rejections (`queue_full`, `queue_timeout`). |
| `inference_gateway_ttft_seconds` | Histogram | — | Dispatch to first streamed content delta. |
| `inference_gateway_inter_token_seconds` | Histogram | — | Delay between consecutive streamed content deltas. |
| `inference_gateway_request_duration_seconds` | Histogram | — | End-to-end request latency. |
| `inference_gateway_tokens_per_second` | Histogram | — | Mean streamed tokens/sec per request. |
| `inference_gateway_upstream_errors_total` | Counter | `class` | Upstream errors (`connect`, `status_5xx`, `timeout`, `no_healthy`, `mid_stream`, `stream_idle_timeout`). |
| `inference_gateway_circuit_state` | Gauge | `backend` | Circuit state (`0=closed`, `1=half_open`, `2=open`). |
| `inference_gateway_ejections_total` | Counter | `backend` | Circuit-breaker ejections per backend. |
| `inference_gateway_retries_total` | Counter | — | Upstream retry attempts. |
| `inference_gateway_retry_budget_exhausted_total` | Counter | — | Retries skipped because budget was exhausted. |
| `inference_gateway_backend_in_flight` | Gauge | `backend` | Outstanding requests per backend. |
| `inference_gateway_backend_requests_total` | Counter | `backend`, `status` | Backend request counts by status. |
| `inference_gateway_backend_latency_seconds` | Histogram | `backend` | Backend request latency histogram. |
| `inference_gateway_build_info` | Gauge | `go_version` | Build metadata (`1`). |

Structured JSON logs (`log/slog`) include `request_id` on every request-scoped line, and `backend`, `attempt`, `status`, and `ttft_ms` on final request completion/failure lines.

## TCP Wire Protocol Summary

See [docs/protocol.md](docs/protocol.md) for the full wire format and state machine:

- **Header (5 bytes)**: `uint32` big-endian payload length + `uint8` message type (`0x01` `request`, `0x02` `token_chunk`, `0x03` `end`, `0x04` `error`, `0x05` `ping`, `0x06` `pong`).
- **Transport controls**: `TCP_NODELAY`, keepalive, read/write/idle deadlines, bounded per-connection outbound queue, and graceful drain of active streaming connections on shutdown.
- **Capture**: `./scripts/capture.sh lo 9091 15` records a pcap to `docs/captures/` via `tcpdump`.

## Benchmarks

<!-- BENCHMARKS:START -->
Fake-backend runs measure gateway overhead and resilience behavior rather than real LLM inference performance.

| Artifact | Label | Topology | Host / Machine | Target / Achieved RPS | Requests (ok / fail / drop) | Error Rate | Latency p50 / p99 (ms) | TTFT p50 / p99 (ms) | Mean Tok/s |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| [chaos-load-20261226T045741Z.json](docs/benchmarks/chaos-load-20261226T045741Z.json) | pre-fix baseline: v1.0.0 topology, loadgen schema v1; its achieved RPS was computed with a wrong denominator | `gateway` (127.0.0.1:8080) -> fakebackend:9000 | Sam (linux/amd64, 16 CPU, go1.23.4) | 10.00 / 6.73 | 202 / 72 / 0 | 26.28% (1x 502, 71x 503) | 183.37 / 191.21 | 22.84 / 26.95 | 86.51 |
| [fakebackend-gateway-20rps.json](docs/benchmarks/fakebackend-gateway-20rps.json) | agent-sandbox smoke test, not a host benchmark | `gateway` (127.0.0.1:18081) -> 127.0.0.1:19001 | sandbox (linux/amd64, 16 CPU, go1.23.4) | 20.00 / 20.20 | 101 / 0 / 0 | 0.00% | 141.33 / 143.80 | 22.45 / 24.85 | 85.02 |
<!-- BENCHMARKS:END -->

Regenerate this table and [docs/benchmarks/RESULTS.md](docs/benchmarks/RESULTS.md) from committed artifacts with:

```bash
python3 scripts/render-benchmarks.py docs/benchmarks
```

See [docs/benchmarks/METHODOLOGY.md](docs/benchmarks/METHODOLOGY.md) for arrival modeling, coordinated omission handling, knee detection, and reproduction commands.

## Limitations

- **Continuous batching is performed by the backend, not the gateway**: `inference-gateway` provides admission control, routing, health checking, circuit breaking, retries, observability, and graceful shutdown; it does not batch tokens or manage KV-cache slots.
- **No mid-stream retries**: Once the first byte has been flushed downstream, upstream failures emit a final SSE error event and close without retrying.
- **Sequential TCP wire requests**: One active request per TCP connection at a time (`ping` allowed between requests).
- **IPv4-only DNS discovery**: `backends_dns` reconciles IPv4 (`A`) records only.
- **No TLS termination, auth, or per-tenant rate limiting**: Run behind an API gateway or ingress when those are required.
- **CPU HPA is a weak signal for streaming proxies**: See [docs/design.md](docs/design.md) for in-flight-based scaling tradeoffs.

## Documentation

- [docs/design.md](docs/design.md): architecture, request lifecycle, failure modes, and tradeoffs
- [docs/requirements.md](docs/requirements.md): functional and non-functional requirements
- [docs/protocol.md](docs/protocol.md): TCP wire protocol specification
- [docs/benchmarks/METHODOLOGY.md](docs/benchmarks/METHODOLOGY.md): benchmark methodology and reproduction
- [docs/adr/](docs/adr/): architecture decision records (`0001`–`0006`)
- [docs/slo.md](docs/slo.md): example SLO definitions
- [docs/runbook.md](docs/runbook.md): operational failure modes and signals
- [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [CHANGELOG.md](CHANGELOG.md)

## License

MIT. See [LICENSE](LICENSE).
