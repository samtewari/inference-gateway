# ADR 0003: Custom Length-Prefixed TCP Wire Protocol

## Status

Accepted

## Context

HTTP/SSE adds text header framing and chunked-encoding overhead. Supporting a compact framed binary protocol allows exercising socket tuning (`TCP_NODELAY`, keepalive), bounded outbound backpressure, and frame-decoder fuzzing alongside HTTP.

## Decision

Expose an optional second TCP listener (`tcp.listen_addr`) speaking a 5-byte header (`uint32` big-endian payload length + `uint8` message type) followed by raw payload bytes. Bridge `TypeRequest` frames through the existing `http.Handler` so admission control, routing, resilience, and metrics remain unified. Process one active request per connection sequentially and drain active streams on shutdown.

## Consequences

- Single pipeline for both HTTP and TCP wire traffic.
- No per-connection request multiplexing without adding a stream identifier field to the header.
