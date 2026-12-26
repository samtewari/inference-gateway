# Changelog

All notable changes to this project are documented in this file.

## [v1.0.0] - 2026-12-25

### Added
- `docs/benchmarks/chaos-20261226T045741Z.json` and `docs/benchmarks/chaos-load-20261226T045741Z.{json,csv}`: real `kind` chaos run deleting 4 `fakebackend` pods across 2 replicas every 6s (`202` ok, `71x 503`, `1x 502`).
- `README.md`: complete problem statement, Mermaid architecture diagram, quickstart, configuration/metrics/protocol reference, benchmark table backed strictly by `docs/benchmarks/`, and explicit limitations.
- `docs/requirements.md`: added M10 final documentation entry.

### Changed
- `docs/design.md`: finalized component responsibilities, HTTP/TCP request lifecycle, failure modes and handling, and design tradeoffs.
- `go.mod`: promoted `gopkg.in/yaml.v3` to a direct dependency via `go mod tidy`.

## [v0.10.0] - 2026-12-25

### Added
- `internal/loadgen` and `cmd/loadgen`: `topology` metadata (`target_process`, `gateway_addr`, `backend_addrs`) recorded in every JSON and CSV report.
- `scripts/chaos.sh`, `scripts/bench-vllm.sh`, and `scripts/bench-llamacpp.sh`.
- Refreshed `docs/benchmarks/fakebackend-gateway-20rps.{json,csv}` from a real run recording full topology and machine specs.

## [v0.9.0] - 2026-12-25

### Added
- `.github/workflows/ci.yml`: GitHub Actions CI with `verify` (`gofmt`, `go vet`, `golangci-lint`, `go test -race -cover`, `make build`), `docker` (multi-target build), and `fuzz` (`FuzzDecodeFrame`) jobs.

## [v0.8.0] - 2026-12-25

### Added
- `deploy/Dockerfile` and `.dockerignore`: multi-stage static distroless non-root images for `gateway` and `fakebackend`.
- `deploy/k8s/base`: `Deployment`, `Service`, `ConfigMap`, `HorizontalPodAutoscaler`, and `PodDisruptionBudget`.
- `deploy/k8s/overlays/dev` and `deploy/k8s/overlays/kind`: Kustomize overlays including `fakebackend` for local clusters.
- `deploy/kind-config.yaml` and `scripts/kind-up.sh`.

## [v0.7.1] - 2026-12-25

### Changed
- `internal/config`: replaced the hand-written YAML subset parser with `gopkg.in/yaml.v3` (`KnownFields(true)`).

## [v0.7.0] - 2026-12-25

### Added
- `internal/loadgen`: open-loop Poisson arrival load generator with warmup exclusion, concurrency cap, SSE TTFT/token tracking, percentile aggregation, machine specs capture, and JSON/CSV writers.
- `cmd/loadgen`: CLI for running load tests and saving results to `docs/benchmarks/`.
- `Makefile`: added `bin/loadgen` to the `build` target.
- `docs/benchmarks/`: recorded a real `fakebackend` + gateway benchmark run (JSON and CSV) with machine specs.

## [v0.6.0] - 2026-12-25

### Added
- `internal/wire`: length-prefixed binary TCP frame codec, fuzz test, round-trip property test, partial-read test, and concurrent TCP server with keepalive, `TCP_NODELAY`, deadlines, idle timeout, and bounded write-buffer backpressure.
- `internal/config`: `tcp` YAML configuration section and `GATEWAY_TCP_LISTEN_ADDR` override.
- `cmd/gateway`: optional second TCP wire listener bridged to the HTTP proxy pipeline.
- `docs/protocol.md` and `scripts/capture.sh` for protocol documentation and `tcpdump` capture.

## [v0.5.0] - 2026-12-25

### Added
- `internal/metrics`: Prometheus collectors for queue depth, in-flight requests, queue wait, TTFT, inter-token latency, end-to-end latency, tokens per second, upstream errors by class, and circuit state per backend.
- `internal/server`: SSE token latency observer, `GET /metrics`, `GET /healthz`, `GET /readyz`, and structured JSON logging via `log/slog` with `request_id`.
- `cmd/gateway`: structured JSON startup/shutdown logging and Prometheus metrics wiring.

## [v0.4.0] - 2026-12-25

### Added
- `internal/health`: three-state circuit breaker with half-open probing and periodic active HTTP health checker.
- `internal/router`: backend pool with least-outstanding-requests routing, latency EWMA tie-breaking, and full-jitter exponential backoff.
- `internal/fakebackend`: `FailFirst`, `DisconnectAfter`, and `SetHealthStatus` failure injection hooks.
- `internal/config`: `backends`, `health`, `retry`, and `ewma_alpha` YAML fields plus `GATEWAY_BACKENDS` override.
- `internal/server`: pool routing, retries strictly prior to first streamed byte, passive failure tracking, and graceful stream drain tests.
- `cmd/gateway`: active health checker lifecycle and graceful shutdown coordination.

## [v0.3.0] - 2026-12-25

### Added
- `internal/queue`: bounded max-priority queue limiter with FIFO tie-breaking, global in-flight cap, wait timeout, and slot handoff without background goroutines.
- `internal/config`: `queue` YAML section and `GATEWAY_QUEUE_*` environment overrides.
- `internal/server`: `X-Priority` parsing, `429` with `Retry-After` on full queue, and `503` on queue wait timeout.

## [v0.2.0] - 2026-12-25

### Added
- `internal/config`: YAML subset parser, `GATEWAY_*` environment overrides, and startup validation.
- `internal/fakebackend` and `cmd/fakebackend`: deterministic OpenAI-compatible streaming server (`/v1/chat/completions`, `/v1/models`, `/health`).
- `internal/server`: `POST /v1/chat/completions` proxy with SSE chunk flushing, context cancellation propagation, body size limits, request timeouts, and request IDs.
- `cmd/gateway`: initial gateway entrypoint.

## [v0.1.0] - 2026-12-25

### Added
- Go module (`github.com/samtewari/inference-gateway`), `Makefile`, `.golangci.yml`, `.gitignore`, `.editorconfig`, and MIT `LICENSE`.
- Initial `README.md`, `docs/requirements.md`, and `docs/design.md`.
