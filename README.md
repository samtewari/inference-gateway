# inference-gateway

Production-style LLM inference gateway written in Go.

## Problem Statement

OpenAI-compatible inference servers (such as vLLM and `llama-server`) handle model execution and continuous batching, but leaving them exposed directly to clients leaves edge concerns unsolved: burst traffic overwhelms backend memory, slow or failing backends stall callers, and operational visibility into queue wait, TTFT, and inter-token latency is inconsistent.

`inference-gateway` sits in front of one or more OpenAI-compatible backends to enforce bounded priority admission control, least-outstanding-requests routing with latency EWMA tie-breaking, active and passive health checking with circuit breaking, pre-stream retries with jittered exponential backoff, Prometheus metrics, structured JSON logging, an optional length-prefixed binary TCP protocol, and graceful shutdown.

## Architecture

```mermaid
flowchart LR
    HTTPClient["HTTP/SSE Client"] -->|"POST /v1/chat/completions"| HTTPServer["internal/server (HTTP/SSE Proxy)"]
    TCPClient["TCP Wire Client"] -->|"5-byte framed TCP"| WireServer["internal/wire (TCP Server)"]
    WireServer -->|"wire_bridge.go"| HTTPServer
    Probe["K8s Probes / Prometheus"] -->|"GET /healthz, /readyz, /metrics"| HTTPServer

    HTTPServer -->|"X-Priority"| Queue["internal/queue (Priority Limiter)"]
    Queue --> Router["internal/router (LOR + EWMA Pool)"]
    Router --> Health["internal/health (Circuit Breaker)"]
    Checker["internal/health (Active Checker)"] -->|"GET health_path"| B1["Backend 1 (vLLM / llama-server / fakebackend)"]
    Checker -->|"GET health_path"| B2["Backend N"]

    Router --> B1
    Router --> B2

    HTTPServer --> Metrics["internal/metrics (Prometheus Registry)"]
    Queue -.-> Metrics
    Health -.-> Metrics
```

Operational endpoints (`GET /healthz`, `GET /readyz`, `GET /metrics`) bypass the admission queue so scraping and probes remain responsive under load.

## Quickstart

### Build

```bash
make build
```

This produces `bin/gateway`, `bin/fakebackend`, and `bin/loadgen`.

### Run locally with `fakebackend`

Start the deterministic streaming backend:

```bash
./bin/fakebackend -addr :9000 -ttft 20ms -inter-token 10ms -tokens 12 -model fake-model
```

In a second terminal, start the gateway:

```bash
GATEWAY_LISTEN_ADDR=127.0.0.1:8080 \
GATEWAY_BACKENDS=http://127.0.0.1:9000 \
./bin/gateway
```

Send a streaming chat completion request:

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H 'X-Priority: 5' \
  -d '{"model":"fake-model","stream":true,"messages":[{"role":"user","content":"hello"}]}'
```

Run the open-loop load generator:

```bash
./bin/loadgen \
  -url http://127.0.0.1:8080/v1/chat/completions \
  -rps 20 -duration 5s -warmup 1s -output-tokens 12 \
  -target-process gateway \
  -gateway-addr 127.0.0.1:8080 \
  -backend-addrs 127.0.0.1:9000
```

### Deploy on local `kind`

Requires Docker, `kind`, and `kubectl`:

```bash
./scripts/kind-up.sh
```

`scripts/kind-up.sh` creates the `inference-gateway` kind cluster (`deploy/kind-config.yaml`, mapping host ports `8080` and `9091`), builds and loads both image targets from `deploy/Dockerfile`, and applies `deploy/k8s/overlays/kind`.

### Verify

```bash
make lint
make test
```

## Configuration Reference

Pass a YAML file with `-config <path>`. YAML is decoded strictly with `gopkg.in/yaml.v3` (`KnownFields(true)`). Supported `GATEWAY_*` environment variables override file values before startup validation (`internal/config/config.go`).

| YAML Key | Env Override | Default | Description |
| --- | --- | --- | --- |
| `listen_addr` | `GATEWAY_LISTEN_ADDR` | `:8080` | HTTP listen address. |
| `upstream_url` | `GATEWAY_UPSTREAM_URL` | `""` | Single backend URL fallback when `backends` is empty. |
| `backends` | `GATEWAY_BACKENDS` | `[]` | List of `{name, url, health_path}` objects; env accepts comma-separated URLs. |
| `max_request_body_bytes` | `GATEWAY_MAX_REQUEST_BODY_BYTES` | `1048576` | Request body limit in bytes (returns `413` if exceeded). |
| `request_timeout` | `GATEWAY_REQUEST_TIMEOUT` | `60s` | End-to-end per-request timeout. |
| `shutdown_timeout` | `GATEWAY_SHUTDOWN_TIMEOUT` | `15s` | Graceful drain timeout on `SIGINT`/`SIGTERM`. |
| `request_id_header` | `GATEWAY_REQUEST_ID_HEADER` | `X-Request-ID` | Header propagated and echoed on every response. |
| `ewma_alpha` | — | `0.2` | Smoothing factor in `(0, 1]` for backend latency EWMA. |
| `queue.max_in_flight` | `GATEWAY_QUEUE_MAX_IN_FLIGHT` | `64` | Global maximum concurrent proxied requests. |
| `queue.max_depth` | `GATEWAY_QUEUE_MAX_DEPTH` | `256` | Maximum queued requests awaiting an in-flight slot. |
| `queue.wait_timeout` | `GATEWAY_QUEUE_WAIT_TIMEOUT` | `5s` | Max wait time in queue before returning `503`. |
| `queue.retry_after` | `GATEWAY_QUEUE_RETRY_AFTER` | `1s` | Value used to compute `Retry-After` header on `429`. |
| `health.check_interval` | — | `5s` | Interval between active HTTP health checks. |
| `health.check_timeout` | — | `2s` | Timeout per active health check probe. |
| `health.failure_threshold` | — | `5` | Consecutive failures before opening a circuit breaker. |
| `health.open_duration` | — | `10s` | Time a circuit stays open before half-open probing. |
| `health.half_open_max_probes` | — | `1` | Concurrent probes permitted in `half_open` state. |
| `retry.max_attempts` | — | `3` | Maximum pre-stream attempts (initial + retries). |
| `retry.base_backoff` | — | `50ms` | Base delay for full-jitter exponential backoff. |
| `retry.max_backoff` | — | `1s` | Maximum backoff ceiling. |
| `tcp.listen_addr` | `GATEWAY_TCP_LISTEN_ADDR` | `""` | Optional TCP wire protocol listen address (disabled if empty). |
| `tcp.max_frame_size` | — | `1048576` | Maximum frame payload size in bytes. |
| `tcp.read_timeout` | — | `10s` | Deadline for reading frame payload after header starts. |
| `tcp.write_timeout` | — | `10s` | Deadline for enqueueing and writing outbound frames. |
| `tcp.idle_timeout` | — | `60s` | Idle deadline waiting for the next frame header. |
| `tcp.keepalive_period` | — | `30s` | TCP keepalive period on accepted connections. |
| `tcp.write_buffer_size` | — | `32` | Bounded per-connection outbound frame buffer length. |

## Metrics and Endpoints Reference

### HTTP Endpoints

- `POST /v1/chat/completions`: OpenAI-compatible proxy supporting SSE streaming (`text/event-stream`) with per-chunk flushing and non-streaming responses. Reads optional integer `X-Priority` (higher served first, FIFO ties).
- `GET /healthz`: Liveness probe returning `200 {"status":"ok"}`.
- `GET /readyz`: Readiness probe returning `200 {"status":"ready"}` if at least one backend is actively healthy and circuit-eligible, otherwise `503 {"status":"not_ready"}`.
- `GET /metrics`: Prometheus exposition endpoint backed by an isolated `*prometheus.Registry`.

### Prometheus Metrics (`internal/metrics/metrics.go`)

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `inference_gateway_queue_depth` | Gauge | — | Current requests waiting in the admission queue. |
| `inference_gateway_in_flight` | Gauge | — | Current in-flight proxied requests. |
| `inference_gateway_queue_wait_seconds` | Histogram | — | Time spent waiting in the admission queue. |
| `inference_gateway_ttft_seconds` | Histogram | — | Time from dispatch to first streamed content delta. |
| `inference_gateway_inter_token_seconds` | Histogram | — | Delay between consecutive streamed content deltas. |
| `inference_gateway_request_duration_seconds` | Histogram | — | End-to-end request latency. |
| `inference_gateway_tokens_per_second` | Histogram | — | Mean streamed tokens/sec per completed request. |
| `inference_gateway_upstream_errors_total` | Counter | `class` | Upstream errors by class (`connect`, `status_5xx`, `timeout`, `no_healthy`, `mid_stream`). |
| `inference_gateway_circuit_state` | Gauge | `backend` | Circuit breaker state (`0=closed`, `1=half_open`, `2=open`). |

All request-scoped logs are structured JSON via `log/slog` and carry `request_id`.

## TCP Wire Protocol Summary

When `tcp.listen_addr` is configured, the gateway exposes a length-prefixed binary protocol over raw TCP (`internal/wire/frame.go`, `docs/protocol.md`):

- **Header (5 bytes)**: 4-byte unsigned big-endian payload `length` + 1-byte message `type`, followed by `length` payload bytes (`0 <= length <= max_frame_size`, default 1 MiB).
- **Message types**: `0x01` `request`, `0x02` `token_chunk`, `0x03` `end`, `0x04` `error`, `0x05` `ping`, `0x06` `pong`.
- **Transport controls**: `TCP_NODELAY`, TCP keepalive, read/write/idle deadlines, bounded per-connection outbound queue (`write_buffer_size`) that cancels and disconnects slow clients on backpressure timeout.
- **Capture**: `./scripts/capture.sh lo 9091 15` records a pcap file to `docs/captures/` via `tcpdump`.

## Benchmarks

All figures below come strictly from raw JSON/CSV artifacts committed in `docs/benchmarks/`. Fake-backend runs measure gateway proxying overhead and resilience behavior rather than real LLM inference performance. No `vLLM` or `llama-server` benchmark files are present in `docs/benchmarks/`.

| Run / Artifact | Topology | Machine Specs | Target / Achieved RPS | Requests (ok / fail / drop) | Error Rate | Latency p50 / p90 / p95 / p99 (ms) | TTFT p50 / p99 (ms) | Mean Tok/s |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| [fakebackend-gateway-20rps.json](docs/benchmarks/fakebackend-gateway-20rps.json) | `gateway` (`127.0.0.1:18081`) -> `127.0.0.1:19001` (`fakebackend`, 5s run, 1s warmup, 32 prompt / 12 output tokens) | `linux/amd64`, `go1.23.4`, 16 CPUs (`AMD Ryzen 7 8845HS w/ Radeon 780M Graphics`), `7772344 kB` RAM, kernel `6.6.87.2-microsoft-standard-WSL2` | `20.00` / `20.20` | `101` / `0` / `0` | `0.00%` | `141.33` / `143.00` / `143.40` / `143.80` | `22.45` / `24.85` | `85.02` |
| [chaos-load-20261226T045741Z.json](docs/benchmarks/chaos-load-20261226T045741Z.json) + [chaos-20261226T045741Z.json](docs/benchmarks/chaos-20261226T045741Z.json) | `kind` cluster: `gateway` (`127.0.0.1:8080`) -> `fakebackend:9000` (2 gateway replicas, 2 fakebackend replicas, 30s run, 3s warmup, 32 prompt / 16 output tokens) | `linux/amd64`, `go1.23.4`, 16 CPUs (`AMD Ryzen 7 8845HS w/ Radeon 780M Graphics`), `7772344 kB` RAM, kernel `6.6.87.2-microsoft-standard-WSL2` | `10.00` / `6.73` | `202` / `72` / `0` | `26.28%` (`71x 503`, `1x 502`) | `183.37` / `187.04` / `188.02` / `191.21` | `22.84` / `26.95` | `86.51` |

### Kind Chaos Run Details

In the real `kind` chaos run ([chaos-20261226T045741Z.json](docs/benchmarks/chaos-20261226T045741Z.json)), `scripts/chaos.sh` (default `DELETE_INTERVAL=6`) deleted 4 `fakebackend` pods across 2 replicas every 6s (`fakebackend-75dc7f88cd-928kk`, `fakebackend-75dc7f88cd-57zbz`, `fakebackend-75dc7f88cd-95hrq`, `fakebackend-75dc7f88cd-dlzsc`), yielding `202` ok, `71x 503`, and `1x 502` (`recovery_seconds: 0`, meaning both deployments reported rolled out immediately after `loadgen` exited).

Benchmark scripts for real backends (`scripts/bench-vllm.sh`, `scripts/bench-llamacpp.sh`) are included and exit cleanly when the required binary, GPU, or model file is absent.

## Limitations

- **Continuous batching is performed by the backend, not the gateway**: `inference-gateway` provides admission control, load-aware routing, health checking, circuit breaking, retries, observability, and graceful shutdown. It does not perform token batching or KV-cache scheduling.
- **No mid-stream retries**: Once the first response byte has been written to the client, upstream disconnects terminate the stream and record a failure without retrying.
- **Sequential TCP wire requests**: Each TCP wire connection processes one active request at a time (`ping` is permitted between requests).
- **Single-service DNS in default Kubernetes manifest**: `deploy/k8s/base/configmap.yaml` points at one Service URL (`http://fakebackend:9000`); pod-level circuit breaking and EWMA routing require explicit per-backend URLs in `backends`.
- **No TLS termination, auth, or rate-limit-by-tenant**: Intended to sit behind an API gateway or ingress if those are required.
- **No real-GPU inference benchmarks included**: Only `fakebackend` overhead and `kind` chaos results are committed in `docs/benchmarks/`.

## Repository Layout

- `cmd/gateway`: gateway binary and TCP wire bridge
- `cmd/fakebackend`: deterministic OpenAI-compatible streaming server
- `cmd/loadgen`: open-loop Poisson load generator
- `internal/config`: YAML (`yaml.v3`) and env configuration loader
- `internal/server`: HTTP/SSE proxy, operational endpoints, and SSE token observer
- `internal/queue`: bounded priority queue and in-flight limiter
- `internal/router`: backend pool, least-outstanding/EWMA routing, and retry backoff
- `internal/health`: circuit breaker and active HTTP health checker
- `internal/metrics`: Prometheus collectors
- `internal/wire`: length-prefixed binary TCP frame codec and server
- `internal/loadgen`: load generation, percentiles, host info, and report writers
- `deploy/`: multi-stage distroless Dockerfile, Kubernetes base/overlays, `kind` config
- `scripts/`: `kind-up.sh`, `chaos.sh`, `bench-vllm.sh`, `bench-llamacpp.sh`, `capture.sh`
- `docs/`: `requirements.md`, `design.md`, `protocol.md`, `benchmarks/`
- `.github/workflows/ci.yml`: CI workflow (`verify`, `docker`, `fuzz`)

## License

MIT. See [LICENSE](LICENSE).
