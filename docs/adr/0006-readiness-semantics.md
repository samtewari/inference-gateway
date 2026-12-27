# ADR 0006: Decouple Readiness from Backend Health

## Status

Accepted (v1.1.0)

## Context

If `/readyz` returns `503` whenever backends are temporarily unhealthy, Kubernetes removes healthy gateway pods from Service endpoints during backend disruptions, preventing traffic from reaching newly recovered backends and amplifying cascading failures.

## Decision

Add `readiness.require_healthy_backend` defaulting to `false`. `/readyz` returns `200` while the gateway is healthy and not draining, and flips immediately to `503 {"status":"draining"}` on `SIGTERM`/`SIGINT` before `http.Server.Shutdown` drains active streams. Pair this with a Kubernetes `preStop` sleep (`5s`) and `terminationGracePeriodSeconds` (`35s`) exceeding `preStop` plus `shutdown_timeout` (`15s`).

## Consequences

- Gateway pods stay in rotation during transient backend issues so they can still emit clear `503` responses, retry, and recover immediately.
- During pod termination, Service endpoints are drained cleanly with active streams completing untruncated.
