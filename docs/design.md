# Design

## Overview

`inference-gateway` sits in front of one or more OpenAI-compatible inference backends (such as vLLM or `llama-server`). Continuous batching remains the responsibility of the backend; the gateway handles admission control, load-aware routing, health checking, retries prior to streaming, and graceful shutdown.

## Planned Components

- `cmd/gateway`: entrypoint loading configuration and wiring HTTP server components.
- `cmd/fakebackend`: deterministic OpenAI-compatible server for automated tests.
- `cmd/loadgen`: open-loop load generator (M6).
- `internal/config`: YAML subset loader, environment overrides, and validation.
- `internal/server`: HTTP handlers, SSE streaming proxy, request ID propagation, size limits, and timeouts.
- `internal/queue`: bounded priority queue and global in-flight concurrency limiter (M2).
- `internal/router`: backend pool, least-outstanding-requests selector, latency EWMA, and retry coordinator (M3).
- `internal/health`: active health prober, passive failure tracker, and circuit breaker (M3).
- `internal/metrics`: Prometheus instrumentation (M4).
- `internal/wire`: length-prefixed binary TCP protocol (M5).

## Current Milestone (M1)

`internal/config` decodes YAML configuration with `gopkg.in/yaml.v3` (`KnownFields(true)`) and applies `GATEWAY_*` environment overrides before validating fields.

`internal/fakebackend` provides a deterministic OpenAI-compatible HTTP handler shared by `cmd/fakebackend` and integration tests, supporting configurable TTFT, inter-token delay, token count, and seeded error injection.

`internal/server` exposes `POST /v1/chat/completions`. For each request it assigns or preserves `X-Request-ID`, caps the request body via `http.MaxBytesReader`, derives a timeout context from the incoming request context, forwards non-hop-by-hop headers upstream, and copies upstream bytes back while flushing after every chunk for SSE responses.

## Current Milestone (M2)

`internal/queue` implements a lock-protected `Limiter` backed by a `container/heap` max-priority queue with monotonic sequence numbers for FIFO tie-breaking. It requires no background goroutines.

When an in-flight slot is released, ownership transfers directly to the highest-priority waiter before new arrivals can acquire it, preventing barging. If a waiter's context or wait deadline fires concurrently with a grant, the waiter checks its `ready` channel under lock so slots are never leaked.

`internal/server` acquires a slot after body validation and before dispatching upstream, mapping `ErrQueueFull` to `429` with `Retry-After` and `ErrQueueTimeout` to `503`. The slot is held for the entire lifetime of the response stream and released on return.

## Current Milestone (M3)

`internal/health` provides a three-state `CircuitBreaker` (`closed`, `open`, `half_open`) with an injectable clock and a periodic `Checker` that probes each backend's health endpoint and stops cleanly on context cancellation.

`internal/router` manages a `Pool` of backends tracking outstanding request counts, latency EWMA, active health status, and per-backend circuit breakers. Selection runs under a short mutex so checking availability, breaking ties by EWMA, and incrementing `outstanding` happen atomically without consuming probe slots on losing candidates.

`internal/server` dispatches requests through the pool with jittered exponential backoff retries strictly before the first byte is written to the downstream response. Once streaming begins, any mid-stream disconnect records a breaker failure and terminates without retrying. `cmd/gateway` starts the active health checker and drains active streams via `http.Server.Shutdown` on `SIGTERM`.

## Current Milestone (M4)

`internal/metrics` registers Prometheus collectors on an isolated `*prometheus.Registry` to prevent global state collisions in tests. Circuit state gauges encode `closed=0`, `half_open=1`, and `open=2` per backend.

`internal/server` attaches a non-blocking SSE line observer to the streaming copy loop. It records time-to-first-token on the first content delta, inter-token latency between consecutive content deltas, and mean tokens per second on completion, while continuing to flush every raw chunk downstream immediately.

Operational endpoints `GET /metrics`, `GET /healthz`, and `GET /readyz` bypass the admission queue so scraping and probes remain responsive under saturation. Request handling emits structured JSON logs via `log/slog` carrying `request_id` on every line.

## Current Milestone (M5)

`internal/wire` implements a length-prefixed binary frame codec (`uint32` big-endian payload length + `uint8` message type + payload) and a concurrent TCP server. Each connection disables Nagle (`TCP_NODELAY`), enables TCP keepalive, applies per-operation read/write deadlines and an idle timeout, and routes outbound frames through a bounded channel drained by a dedicated writer goroutine.

If a slow client allows the outbound buffer to stay full past the write deadline, the server cancels the active request and closes the connection rather than blocking indefinitely. When configured via `tcp.listen_addr` (`GATEWAY_TCP_LISTEN_ADDR`), `cmd/gateway` starts the TCP listener alongside the HTTP server and adapts `TypeRequest` frames through the HTTP handler so admission control, routing, resilience, and metrics remain unified.

## Current Milestone (M6)

`internal/loadgen` schedules requests according to an open-loop Poisson arrival process (`-ln(1-U)/target_rps`) with a seeded RNG. Unlike closed-loop workers, arrivals remain independent of backend latency; when active requests reach `concurrency_cap`, excess arrivals are recorded as dropped rather than delaying future scheduled arrivals.

Each SSE response is scanned line-by-line to capture time-to-first-token on the first content delta and total streamed tokens. `Report` aggregates nearest-rank percentiles across the measurement window (excluding warmup), computes achieved RPS over the configured duration, attaches host hardware and OS specs, and writes both JSON and CSV artifacts.

## Current Milestone (M7)

`deploy/Dockerfile` uses a multi-stage Go builder (`CGO_ENABLED=0`) targeting `gcr.io/distroless/static:nonroot` with separate `fakebackend` and default `gateway` runtime stages.

Kubernetes manifests follow a Kustomize base-and-overlay layout under `deploy/k8s/`. The base defines the gateway `Deployment` (non-root security context, resource requests/limits, `/healthz` and `/readyz` probes), `Service`, `ConfigMap`, `HorizontalPodAutoscaler`, and `PodDisruptionBudget`. The `dev` overlay runs a single replica with `IfNotPresent`, while the `kind` overlay deploys two gateway replicas and two `fakebackend` replicas so readiness and chaos pod deletions can be exercised locally.

## Current Milestone (M8)

`.github/workflows/ci.yml` defines three parallel jobs on `push` and `pull_request`:
- `verify`: Go 1.23 with module caching running `gofmt`, `go vet`, `golangci-lint`, `go test -race -cover ./...`, and `make build`.
- `docker`: builds both `gateway` and `fakebackend` targets from `deploy/Dockerfile` with `load: false`.
- `fuzz`: runs `go test -fuzz=FuzzDecodeFrame -fuzztime=30s ./internal/wire` independently so fuzz runtime does not delay unit feedback.

## Current Milestone (M9)

`internal/loadgen` extends `Report` with a `Topology` struct capturing `target_process`, `gateway_addr`, and `backend_addrs`, ensuring every JSON artifact unambiguously identifies what `loadgen` hit and on which ports.

`scripts/chaos.sh` validates Docker, `kind`, `kubectl`, and cluster reachability before running `loadgen` alongside randomized pod deletions and measuring rollout recovery duration. `scripts/bench-vllm.sh` and `scripts/bench-llamacpp.sh` check for their respective binaries, models, and hardware (GPU for vLLM) and abort cleanly when absent rather than fabricating outputs.
