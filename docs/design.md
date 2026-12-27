# Design

## Overview

`inference-gateway` is a reverse proxy and admission-control layer placed in front of one or more OpenAI-compatible inference backends (such as vLLM or `llama-server`). Continuous batching and GPU/CPU scheduling remain the responsibility of the backend; the gateway provides bounded priority queuing, load-aware routing, health checking, circuit breaking, pre-stream retries, observability, an optional framed TCP listener, and graceful shutdown.

## Component Responsibilities

| Component | Path | Responsibility |
| --- | --- | --- |
| Gateway binary | `cmd/gateway` | Loads and validates config, wires pool, active health checker, queue limiter, Prometheus metrics, HTTP server, optional TCP wire listener, and `SIGTERM`/`SIGINT` graceful shutdown. |
| Wire bridge | `cmd/gateway/wire_bridge.go` | Adapts TCP `TypeRequest` frames into `POST /v1/chat/completions` calls against the HTTP handler so admission control, routing, resilience, and metrics share one pipeline. |
| Fake backend | `cmd/fakebackend`, `internal/fakebackend` | Deterministic OpenAI-compatible streaming server (`/v1/chat/completions`, `/v1/models`, `/health`) with configurable TTFT, inter-token delay, token count, seeded error injection, and test hooks (`FailFirst`, `DisconnectAfter`, `SetHealthStatus`). |
| Load generator | `cmd/loadgen`, `internal/loadgen` | Open-loop Poisson arrival generator (`-ln(1-U)/target_rps`) with warmup exclusion, concurrency cap, SSE TTFT/token parsing, nearest-rank percentiles, host spec collection, topology metadata, and JSON/CSV writers. |
| Configuration | `internal/config` | Decodes YAML with `gopkg.in/yaml.v3` (`KnownFields(true)`), applies `GATEWAY_*` environment overrides, defaults missing values, and validates invariants at startup. |
| HTTP/SSE proxy | `internal/server` | Exposes `POST /v1/chat/completions`, `GET /healthz`, `GET /readyz`, and `GET /metrics`; manages request IDs (`crypto/rand` UUID v4 when absent), body caps, timeouts, SSE chunk flushing, token metric observation, and structured JSON logging via `log/slog`. |
| Admission control | `internal/queue` | Lock-protected `container/heap` max-priority queue with monotonic FIFO tie-breaking, global in-flight cap, per-request wait timeout, and direct slot handoff without background goroutines. |
| Routing and retry | `internal/router` | Backend pool tracking `outstanding` counts and latency EWMA per backend, atomic least-outstanding-requests selection with EWMA tie-breaking, and full-jitter exponential backoff helpers. |
| Health and breaker | `internal/health` | Three-state circuit breaker (`closed`, `open`, `half_open`) with injectable clock, plus a periodic active HTTP health checker that stops cleanly on context cancellation. |
| Metrics | `internal/metrics` | Registers Prometheus collectors on an isolated `*prometheus.Registry` and exposes `GET /metrics` via `promhttp.HandlerFor`. |
| Wire protocol | `internal/wire` | Length-prefixed binary TCP frame codec (`uint32` big-endian length + `uint8` type + payload) and concurrent TCP server with `TCP_NODELAY`, keepalive, read/write/idle deadlines, and bounded per-connection write queues. |

## Request Lifecycle

### HTTP (`POST /v1/chat/completions`)

1. **Ingress and metadata**: `handleChatCompletions` records `reqStart`, reads or generates `X-Request-ID` (configurable via `request_id_header`), echoes it on the response, binds it to a request-scoped `log/slog` logger, and derives a timeout context from `r.Context()` with `request_timeout`.
2. **Body read and limit**: Reads the request body through `http.MaxBytesReader` capped at `max_request_body_bytes`. Oversized payloads return `413`; other read failures return `400`.
3. **Admission control**: Parses integer `X-Priority` (defaulting missing/invalid values to `0`) and calls `Limiter.Acquire`. Wait time is recorded in `inference_gateway_queue_wait_seconds`.
   - If `inFlight < max_in_flight`, a slot is acquired immediately.
   - If `queueDepth >= max_depth`, returns `429 Too Many Requests` with `Retry-After`.
   - If waiting exceeds `queue.wait_timeout`, returns `503 Service Unavailable`.
   - If the request context is canceled while queued, the waiter is removed under lock and the handler returns without leaking slots or goroutines.
   - On release, slot ownership transfers directly to the highest-priority waiter before new arrivals can acquire it, preventing barging.
4. **Routing and pre-stream retries**: Runs up to `retry.max_attempts`:
   - Before each retry attempt (`attempt > 0`), sleeps for full-jitter exponential backoff bounded by `retry.base_backoff` and `retry.max_backoff`, aborting on context cancellation.
   - Calls `Pool.Pick(exclude)` under a short mutex so checking `activeHealthy`, checking circuit breaker availability, breaking ties by latency EWMA, and incrementing `outstanding` occur atomically. When `pool.Len() == 1`, `exclude` is `nil` so retries can re-attempt the single backend.
   - If no backend is eligible on attempt 0, increments `no_healthy` and returns `503`.
5. **Upstream dispatch and streaming**:
   - Sends the request upstream with non-hop-by-hop headers copied and `request_id_header` propagated.
   - Transport errors (excluding client cancellation) and `5xx` responses before any response byte is sent record a breaker failure and are retryable (except `context.DeadlineExceeded`, which returns `504` without retrying).
   - Once headers are written, SSE responses (`Content-Type: text/event-stream`) are flushed immediately and then flushed after every `Read` chunk (4 KiB buffer).
   - A non-blocking `sseObserver` parses `data:` lines as chunks pass through, recording TTFT on the first non-empty `choices[].delta.content`, inter-token latency between consecutive content deltas, and mean tokens per second when the stream ends.
   - On `io.EOF`, `Selection.RecordSuccess` decrements `outstanding`, updates latency EWMA, and closes a half-open breaker if the request was a probe. On client cancellation, `Selection.ReleaseNeutral` releases the slot (and any probe token) without penalizing the backend. On upstream mid-stream read error, `Selection.RecordFailure` increments failure state and increments `upstream_errors_total{class="mid_stream"}` without retrying.
6. **Completion**: The deferred `release()` returns the admission slot, refreshes Prometheus gauges (`queue_depth`, `in_flight`, `circuit_state`), and observes `request_duration_seconds`.

### Operational Endpoints

`GET /healthz`, `GET /readyz`, and `GET /metrics` are registered directly on the `http.ServeMux` and bypass the admission queue so Kubernetes probes and Prometheus scrapes remain responsive under saturation. `/healthz` returns `200 {"status":"ok"}`. `/readyz` returns `200 {"status":"ready"}` when `Pool.HasHealthy()` is true and `503 {"status":"not_ready"}` otherwise.

### TCP Wire Protocol

When `tcp.listen_addr` (`GATEWAY_TCP_LISTEN_ADDR`) is set, `internal/wire.Server` accepts raw TCP connections with `TCP_NODELAY`, TCP keepalive, per-operation read/write deadlines, idle timeout, and a dedicated writer goroutine fed by a bounded channel (`write_buffer_size`). `TypePing` echoes `TypePong`. `TypeRequest` invokes `newWireHandler(httpHandler)` sequentially per connection, emitting each response chunk as `TypeTokenChunk`, followed by `TypeEnd` on success or `TypeError` on failure. See [protocol.md](protocol.md) for the frame layout and state machine.

### Shutdown

On `SIGINT` or `SIGTERM`, `cmd/gateway` cancels the TCP listener context, invokes `http.Server.Shutdown` bounded by `shutdown_timeout` to drain in-flight HTTP and SSE streams, waits for the TCP server to finish, and finally cancels and waits on the active health checker.

## Failure Modes and Handling

| Failure mode | Behavior |
| --- | --- |
| Request body exceeds `max_request_body_bytes` | Rejected with `413 Request Entity Too Large` before acquiring a queue slot. |
| Admission queue full (`max_depth` reached) | Rejected immediately with `429 Too Many Requests` and integer `Retry-After` header. |
| Request waits longer than `queue.wait_timeout` | Removed from heap and rejected with `503 Service Unavailable`. |
| Client disconnects while queued | Removed from heap under lock; ready channel checked under lock to avoid leaking granted slots. |
| Client disconnects during streaming | Context cancellation propagates to upstream HTTP request; `ReleaseNeutral` avoids tripping the breaker. |
| Backend unreachable or returns `5xx` before streaming | Counts toward `failure_threshold`, increments `upstream_errors_total` (`connect` or `status_5xx`), retries with jittered backoff up to `max_attempts` on another eligible backend (or the sole backend when pool size is 1). |
| Backend fails mid-stream | Does not retry (bytes already delivered); records breaker failure and increments `upstream_errors_total{class="mid_stream"}`. |
| Consecutive failures reach `failure_threshold` | Circuit breaker transitions `closed -> open` for `open_duration`, ejecting the backend from routing and `/readyz`. |
| `open_duration` elapses | Next selection transitions `open -> half_open` and allows up to `half_open_max_probes` probe requests; success closes the breaker, failure re-opens it. |
| Active health check fails (non-2xx or transport error) | Marks `activeHealthy = false`, excluding the backend from `Pool.Pick` and `Pool.HasHealthy()` until a subsequent probe returns 2xx. |
| All backends unhealthy or circuits open | Returns `503 Service Unavailable` (`no_healthy`); `/readyz` returns `503`. |
| Request exceeds `request_timeout` before headers | Returns `504 Gateway Timeout` and increments `upstream_errors_total{class="timeout"}`. |
| Slow TCP client stalls outbound buffer | When the bounded write channel stays full past `write_timeout`, the server cancels the active request and closes the connection. |
| Invalid or oversized TCP frame | Rejected immediately by `DecodeFrame` (`ErrUnknownType` or `ErrFrameTooLarge`) and connection closed. |
| Process receives `SIGTERM` | Stops accepting new HTTP/TCP work and drains active streams within `shutdown_timeout`. |

## Tradeoffs

- **No continuous batching in the gateway**: Batching KV-cache slots requires tight integration with model execution and token memory. Keeping the gateway backend-agnostic lets it front vLLM, `llama-server`, or `fakebackend` uniformly, while bounding concurrency and shedding load at the edge.
- **No retries after the first streamed byte**: Retrying mid-stream would duplicate or corrupt tokens already flushed to the client. Retries are restricted strictly to pre-stream transport errors and `5xx` responses.
- **Lock-based priority queue without background goroutines**: A single mutex + `container/heap` keeps cancellation deterministic and eliminates background leak surfaces. Contention is negligible relative to LLM request durations (tens to thousands of milliseconds).
- **Direct HTTP handler bridge for TCP wire protocol**: Adapting `TypeRequest` through `http.Handler` avoids duplicating admission control, routing, retry, and metric code paths, at the cost of allocating an in-memory `http.Request` per frame.
- **Single-pool configuration with Kubernetes Service DNS**: In `deploy/k8s/base/configmap.yaml`, the gateway configures one upstream URL (`http://fakebackend:9000`) backed by Kubernetes Service load balancing across pod replicas. That keeps manifests minimal, though pod-level circuit breaking and least-outstanding routing only take effect when individual backend endpoints are listed explicitly in `backends`.
- **Sequential requests per TCP connection**: Restricting each TCP connection to one active request simplifies framing (no stream ID field in the 5-byte header) and backpressure handling, trading off multiplexing on a single socket.
- **Isolated Prometheus registry and sync-on-scrape gauges**: Calling `syncGauges()` on `/metrics` and state transitions guarantees gauge accuracy without a background polling loop, and an isolated registry keeps parallel tests free of global metric collisions.
- **Non-blocking SSE observer via JSON unmarshaling**: Inspecting each `data:` line adds small CPU overhead to streaming responses in exchange for accurate TTFT, inter-token latency, and tokens/sec histograms without modifying backends.
- **Direct `yaml.v3` dependency**: `gopkg.in/yaml.v3` (`KnownFields(true)`) was adopted in `v0.7.1` to reject unknown configuration keys strictly and handle nested YAML reliably, replacing the initial hand-written subset parser.
- **CPU HPA vs in-flight scaling**: The included `HorizontalPodAutoscaler` targets CPU utilization so it works with standard Kubernetes `metrics-server` (installed and patched with `--kubelet-insecure-tls` in `scripts/kind-up.sh`). However, CPU is a weak scaling signal for an LLM streaming proxy because most request lifetime is spent blocked on network I/O waiting for backend tokens; pods can hit `queue.max_in_flight` and reject requests with `429` while CPU remains low. Scaling on active concurrency (`inference_gateway_in_flight`) or queue depth (`inference_gateway_queue_depth`) requires a custom metrics adapter (such as Prometheus Adapter or KEDA) exposing those Prometheus metrics to the Kubernetes Custom Metrics API.
