# Example Service Level Objectives

All values in this document are example targets and are not measured results. They illustrate which gateway Prometheus metrics measure each SLI; no production SLO compliance claim is made.

| SLI | Metric / Query | Example Target |
| --- | --- | --- |
| Availability (non-shed) | `1 - (sum(rate(inference_gateway_upstream_errors_total[5m])) / sum(rate(inference_gateway_request_duration_seconds_count[5m])))` | `99.5%` |
| Time to first token (p99) | `histogram_quantile(0.99, sum(rate(inference_gateway_ttft_seconds_bucket[5m])) by (le))` | Model/hardware-dependent |
| Queue wait time (p99) | `histogram_quantile(0.99, sum(rate(inference_gateway_queue_wait_seconds_bucket[5m])) by (le))` | `< 500ms` |
| Shedding visibility | `sum(rate(inference_gateway_queue_rejections_total[5m])) by (reason)` | Track `queue_full` vs `queue_timeout` |
| Retry storm protection | `sum(rate(inference_gateway_retry_budget_exhausted_total[5m]))` | `0` during steady state |
| Backend isolation | `max(inference_gateway_circuit_state)` | Alert if any backend stays `2` (open) |
