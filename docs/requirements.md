# Requirements

## Functional Requirements

- FR-01: Expose `POST /v1/chat/completions` as an OpenAI-compatible HTTP proxy supporting SSE streaming with per-chunk flushing and non-streaming responses.
- FR-02: Propagate client cancellation upstream through request context.
- FR-03: Enforce configurable request body size limits and end-to-end request timeouts.
- FR-04: Assign or preserve a request ID on every request and include it in response headers.
- FR-05: Provide a deterministic `fakebackend` binary serving `/v1/chat/completions`, `/v1/models`, and `/health` with configurable time-to-first-token, inter-token delay, token count, error rate, and SSE streaming.
- FR-06: Bound concurrent in-flight requests with a priority queue (`X-Priority` header) and per-request queue wait timeout.
- FR-07: Return HTTP `429` with `Retry-After` when the queue is full and HTTP `503` when the queue wait deadline expires.
- FR-08: Manage a configured pool of backends using least-outstanding-requests routing with latency EWMA tie-breaking.
- FR-09: Perform active health checks, passive ejection on consecutive failures, and circuit breaking with half-open probing.
- FR-10: Retry failed requests with jittered exponential backoff only before the first streamed byte is written to the client.
- FR-11: Drain in-flight streams gracefully on `SIGTERM` before exiting.
- FR-12: Load configuration from a YAML file with environment variable overrides and fail fast on invalid values.

## Non-Functional Requirements

- NFR-01: Go 1.22 or newer, standard library first; only `prometheus/client_golang` and `google/uuid` are permitted third-party dependencies.
- NFR-02: No data races under `go test -race ./...`.
- NFR-03: No goroutine leaks on cancellation or timeout paths.
- NFR-04: Test coverage above 75 percent across `internal/`.
- NFR-05: All public behavior is documented in `docs/`.
- NFR-06: Benchmark figures are derived solely from real runs stored in `docs/benchmarks/`.

## Milestone Notes

### M1: Core Proxy (`feat/core-proxy`)
- Covers FR-01 through FR-05 and FR-12 (initial configuration subset).
- Request body limit defaults to 1 MiB and returns `413` when exceeded.
- Request timeout defaults to 60s and returns `504` when exceeded before headers are written.
- Request ID header defaults to `X-Request-ID`; generated as UUID v4 if absent.
- `fakebackend` serves `POST /v1/chat/completions`, `GET /v1/models`, and `GET /health`.

### M2: Admission Control (`feat/admission-control`)
- Covers FR-06 and FR-07.
- Requests carry an optional integer `X-Priority` header (higher values are served first; ties broken FIFO; missing or invalid values default to `0`).
- Global `max_in_flight` limits active proxied requests; `max_depth` bounds waiting requests.
- Full queue returns HTTP `429 Too Many Requests` with a `Retry-After` header.
- Wait timeout returns HTTP `503 Service Unavailable`.
- Client cancellation while queued removes the waiter promptly without leaking goroutines or slots.

### M3: Routing, Health, and Resilience (`feat/routing-resilience`)
- Covers FR-08 through FR-11.
- Configure a backend pool via `backends` YAML list (falling back to single `upstream_url` when `backends` is omitted).
- Route using least-outstanding-requests with tie-breaking by latency EWMA.
- Perform active HTTP health checks and passive circuit-breaker ejection on consecutive failures, with half-open probing after `open_duration`.
- Retry with full-jitter exponential backoff only when a failure occurs before the first byte is written to the client; never retry after streaming starts.
- Drain in-flight SSE streams gracefully on `SIGTERM` within `shutdown_timeout`.

### M4: Observability (`feat/metrics`)
- Expose Prometheus metrics at `GET /metrics`: queue depth, in-flight requests, queue wait latency histogram, time to first token histogram, inter-token latency histogram, end-to-end request latency histogram, tokens per second histogram, upstream errors counter by class, and circuit breaker state gauge per backend.
- Expose `GET /healthz` returning `200` when the process is alive and `GET /readyz` returning `200` when at least one backend is eligible for routing or `503` otherwise.
- Emit structured JSON logs via `log/slog` with `request_id` on every request-scoped log line.

### M5: TCP Framed Protocol (`feat/tcp-protocol`)
- Provide an optional second listener speaking a length-prefixed binary protocol over raw TCP: 4-byte big-endian payload length, 1-byte message type, payload bytes.
- Message types: `request` (`0x01`), `token_chunk` (`0x02`), `end` (`0x03`), `error` (`0x04`), `ping` (`0x05`), `pong` (`0x06`).
- Enforce read/write deadlines, idle timeout, TCP keepalive, `TCP_NODELAY`, max frame size, and bounded per-connection write buffer backpressure.
- Include fuzz test for decoder, round-trip property test, partial-read test, and slow-client test.
- Document wire format and state machine in `docs/protocol.md` and provide `scripts/capture.sh` using `tcpdump`.

### M6: Load Generator (`feat/loadgen`)
- Generate open-loop Poisson arrivals at a target RPS with configurable prompt length, output token length, concurrency cap, warmup duration, and measurement duration.
- Exclude warmup requests from reported metrics while warming connections and backend paths.
- Report achieved RPS, total/succeeded/errored/dropped counts, error rate overall and by HTTP status (or error class), p50/p90/p95/p99 end-to-end latency, p50/p99 time to first token, and mean tokens per second.
- Include machine specifications alongside every saved JSON and CSV report written to `docs/benchmarks/`.

### M7: Packaging and Deployment (`feat/deploy`)
- Multi-stage `deploy/Dockerfile` compiling static (`CGO_ENABLED=0`) `gateway` and `fakebackend` binaries onto `gcr.io/distroless/static:nonroot`.
- `deploy/k8s/base` manifests: `Deployment` (requests/limits, `/healthz` liveness, `/readyz` readiness), `Service`, `ConfigMap`, `HorizontalPodAutoscaler`, and `PodDisruptionBudget`.
- Kustomize overlays for `dev` and `kind` (adding `fakebackend` deployment and service for local testing).
- `deploy/kind-config.yaml` and `scripts/kind-up.sh` to create a local kind cluster and deploy the stack.

### M8: CI (`ci/github-actions`)
- Run on `push` and `pull_request` to `main`.
- Primary job checks `gofmt`, runs `go vet ./...`, `golangci-lint`, `go test -race -cover ./...`, builds all binaries, and builds both Docker image targets (`gateway` and `fakebackend`) with Go module caching.
- Separate job executes `FuzzDecodeFrame` briefly (`-fuzztime=30s`).

### M9: Chaos and Benchmark Harness (`feat/chaos-bench`)
- Every benchmark JSON written by `loadgen` or harness scripts records full `topology` metadata (target process, gateway address/port, backend address(es)/port(s)) alongside `machine` specs.
- `scripts/chaos.sh` runs `loadgen` against the `kind` deployment while randomly deleting backend and gateway pods, recording error rate, recovery time, topology, and machine specs to `docs/benchmarks/chaos-<timestamp>.json`.
- `scripts/bench-vllm.sh` and `scripts/bench-llamacpp.sh` start the respective backend with documented flags and sweep target RPS both directly and through the gateway, saving raw JSON/CSV results to `docs/benchmarks/`.
- Detect available hardware and run only scripts whose dependencies and models exist locally.

### M10: Final Documentation (`docs/final`)
- Provide a complete `README.md` with problem statement, Mermaid architecture diagram, quickstart, configuration/metrics/protocol reference, benchmark table generated solely from real files in `docs/benchmarks/`, and explicit limitations.
- Finalize `docs/design.md` covering component responsibilities, request lifecycle, failure modes, and tradeoffs.
- Update `CHANGELOG.md` for `v1.0.0`.
- Verify `gofmt`, `go vet`, `golangci-lint`, and `go test -race ./...` before merging to `main` and tagging `v1.0.0`.
