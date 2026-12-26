# TCP Framed Wire Protocol

## Frame Format

Every frame on the wire uses a fixed 5-byte header followed by a variable-length payload:

| Offset | Size (bytes) | Field | Encoding |
| --- | --- | --- | --- |
| 0 | 4 | `length` | Unsigned big-endian integer (`uint32`), length of `payload` only |
| 4 | 1 | `type` | Unsigned byte (`uint8`) message type |
| 5 | `length` | `payload` | Raw payload bytes (`0 <= length <= max_frame_size`) |

Default `max_frame_size` is `1048576` bytes (1 MiB). Frames whose `length` exceeds `max_frame_size` or whose `type` is unrecognized are rejected immediately.

## Message Types

| Value | Name | Direction | Payload |
| --- | --- | --- | --- |
| `0x01` | `request` | Client -> Server | JSON body matching `POST /v1/chat/completions` |
| `0x02` | `token_chunk` | Server -> Client | Streamed chunk bytes |
| `0x03` | `end` | Server -> Client | Empty payload signaling completion |
| `0x04` | `error` | Server -> Client | UTF-8 error message |
| `0x05` | `ping` | Client -> Server | Arbitrary heartbeat bytes |
| `0x06` | `pong` | Server -> Client | Echo of `ping` payload |

## Connection State Machine

```mermaid
stateDiagram-v2
    [*] --> Idle: TCP accept (keepalive, TCP_NODELAY)
    Idle --> Idle: ping -> pong
    Idle --> Streaming: request received
    Streaming --> Streaming: token_chunk sent
    Streaming --> Idle: end sent
    Streaming --> Idle: error sent
    Idle --> Closed: EOF / idle timeout / invalid frame
    Streaming --> Closed: slow client backpressure / write timeout / disconnect
    Closed --> [*]
```

## Transport Controls and Backpressure

- **Socket options**: `TCP_NODELAY` is enabled for low-latency token delivery; TCP keepalive is enabled with a configurable period (default `30s`).
- **Deadlines**:
  - `idle_timeout` (default `60s`) bounds time waiting for the next frame header in `Idle`.
  - `read_timeout` (default `10s`) bounds reading the remainder of a frame once its header begins.
  - `write_timeout` (default `10s`) bounds both enqueuing a frame into the bounded write buffer and writing it to the TCP socket.
- **Backpressure**: Each connection has a bounded outbound queue (`write_buffer_size`, default `32` frames) drained by a dedicated writer goroutine. When a client stops reading and the queue remains full for `write_timeout`, the server cancels the in-flight request and closes the connection.
- **Concurrency**: Requests on a single TCP connection execute sequentially; `ping` may be sent between requests.

## Packet Capture

Use `scripts/capture.sh` to record a local session for inspection in Wireshark:

```bash
./scripts/capture.sh lo 9091 15
```

Captures are written to `docs/captures/` (ignored by git).
