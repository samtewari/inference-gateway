# ADR 0002: Pre-Stream-Only Retries with a Sliding-Window Retry Budget

## Status

Accepted

## Context

Retrying after SSE chunks have already been flushed to a client duplicates or corrupts output. Conversely, unbounded retries during a broad outage amplify load and trigger retry storms.

## Decision

Retry only on transport errors (excluding client cancellation) and `5xx` responses received before the first byte is written downstream. Exclude previously failed backends when alternatives are eligible. Gate retries through a sliding-window `RetryBudget` (default `budget_ratio: 0.10`, `budget_window: 10s`, `budget_min_retries: 3`) and expose `inference_gateway_retries_total` and `inference_gateway_retry_budget_exhausted_total`.

## Consequences

- Mid-stream failures emit a final SSE error event and terminate cleanly without duplicating tokens.
- Transient single-backend failures fail over automatically while sustained outages are bounded to at most 10% retry overhead under load.
