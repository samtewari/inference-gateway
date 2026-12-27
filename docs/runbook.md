# Runbook

| Failure Mode | Symptom | Metric / Log Signal | Action |
| --- | --- | --- | --- |
| Queue saturation | Clients receive HTTP `429` with `Retry-After` | `inference_gateway_queue_rejections_total{reason="queue_full"}`, `inference_gateway_queue_depth`, log `"reason":"queue_full"` | Check backend throughput/latency; scale backends or tune `queue.max_in_flight` and `queue.max_depth`. |
| Queue wait timeouts | Clients receive HTTP `503` | `inference_gateway_queue_rejections_total{reason="queue_timeout"}`, `inference_gateway_queue_wait_seconds`, log `"reason":"queue_timeout"` | Inspect slow backend `inference_gateway_backend_latency_seconds`; increase capacity or adjust `queue.wait_timeout`. |
| Backend circuit open | Traffic shifts off one backend; possible ejection cap warning | `inference_gateway_circuit_state{backend="..."} == 2`, `inference_gateway_ejections_total{backend="..."}` | Inspect backend pod health and logs; verify DNS discovery resolves healthy pod IPs. |
| Retry budget exhausted | Elevated upstream errors without additional retries | `inference_gateway_retry_budget_exhausted_total`, log `"msg":"retry budget exhausted"` | Diagnose systemic backend outage; do not raise `budget_ratio` blindly during an outage. |
| Mid-stream disconnect / idle stall | Clients receive trailing SSE error event (`upstream_error` or `stream_idle_timeout`) | `inference_gateway_upstream_errors_total{class=~"mid_stream|stream_idle_timeout"}`, log `"msg":"upstream mid-stream error"` | Inspect backend OOM kills, crashes, or stalled token generation; check `stream_idle_timeout`. |
| All backends unhealthy | Clients receive HTTP `503` (`no_healthy`) | `inference_gateway_upstream_errors_total{class="no_healthy"}`, log `"msg":"no healthy backend"` | Check backend deployment status and active health probe path (`health_path`). |
| Pod draining | `/readyz` returns `503 {"status":"draining"}` | `/readyz` HTTP status | Expected during `SIGTERM` rollout; wait for active streams to finish within `shutdown_timeout`. |
| Slow TCP wire client | Wire connection closes under backpressure | Log `"msg":"tcp write buffer full"` or connection reset | Inspect client read loop and tune `tcp.write_buffer_size` / `tcp.write_timeout`. |
