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

## Current Milestone (M0)

Repository scaffold, build tooling, linter configuration, and baseline requirement and design documentation.
