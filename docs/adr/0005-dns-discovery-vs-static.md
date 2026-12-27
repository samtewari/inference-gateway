# ADR 0005: DNS Discovery for Per-Pod Backends

## Status

Accepted (v1.1.0)

## Context

Pointing a single static `backends` entry at a Kubernetes `ClusterIP` Service shares one circuit breaker and EWMA across all backend pods. Intermittent failures from a single restarting pod can open that shared circuit and cause full-outage `503` bursts across healthy pods.

## Decision

Support `backends_dns` (headless Service name, port, scheme, `health_path`, `refresh_interval`) via an injectable `Resolver` interface. Reconcile the pool on each refresh: preserve existing `*Backend` instances (and their circuit breaker/EWMA state), add newly discovered IPv4 addresses, mark removed addresses as draining while in-flight streams finish, and ignore empty or failing DNS responses so healthy pools are never cleared. Require exactly one of static `backends`/`upstream_url` or `backends_dns`.

## Consequences

- Each backend pod gets isolated circuit breaking, health probing, and EWMA latency tracking.
- The `kind` overlay configures `fakebackend` with `clusterIP: None` and `backends_dns`.
