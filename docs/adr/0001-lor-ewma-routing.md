# ADR 0001: Least-Outstanding-Requests with Latency EWMA

## Status

Accepted

## Context

LLM inference requests vary significantly in duration depending on prompt size and generated token count. Round-robin routing ignores active load and sends equal traffic to slow or saturated backends.

## Decision

Default `routing.policy` to `lor_ewma`: pick the eligible backend with the fewest `outstanding` requests, breaking ties by lowest latency EWMA (`ewma_alpha`, default `0.2`). Keep `round_robin` available as a configurable baseline for comparison experiments.

## Consequences

- Load naturally drains away from slower backends without requiring backend-reported queue metrics.
- Selection runs under a short mutex so checking health, breaker state, EWMA, and incrementing `outstanding` remain atomic.
