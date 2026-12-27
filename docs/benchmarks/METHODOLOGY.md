# Benchmark Methodology

## Arrival Process and Coordinated Omission

`cmd/loadgen` generates open-loop arrivals using an exponential inter-arrival distribution (`-ln(u) / target_rps`, seeded via `-seed`). Each next arrival time is computed from the previous **intended** send time (`nextAt = intended.Add(interval)`) rather than from completion or wakeup time, preventing slow responses from silently throttling the arrival schedule.

Request latency and time-to-first-token (TTFT) are measured from the **intended** send time so scheduling delays count against tail latency. Requests arriving when `concurrency_cap` is full are recorded as `dropped` and counted in `delayed_by_cap` instead of blocking future arrivals.

## Warmup, Send Window, and Percentiles

- Warmup requests (sent before `runStart + warmup`) are excluded from all statistics and time-series buckets.
- `achieved_rps` is computed as `succeeded / send_window_seconds`, where `send_window_seconds` tracks only the scheduled measurement send window (excluding post-window stream drain time).
- Latency percentiles (`p50`, `p90`, `p95`, `p99`) are reported separately for succeeded requests (`latency_*_ms`) and failed requests (`failed_latency_*_ms`) using nearest-rank indexing.
- Every run emits `schema_version: 2`, `seed`, `topology` (including `config_hash` when passed), `machine` specs (honoring `HOST_LABEL` to omit hostname), JSON/CSV summaries, and a per-second time-series CSV (`second,sent,ok,errors_by_status_json,p50_ms,p99_ms`).

## Repetitions and Knee Detection

`scripts/bench-overhead.sh` alternates `direct` and `gateway` order across repetitions (default `REPS=3`, `DURATION=60s`, `WARMUP=10s`, `RPS_LIST="50 100 200 500 1000"`). `scripts/analyze.py` computes `gateway - direct` differences for p50/p99 latency and TTFT (reporting min, median, max across repetitions) and flags the knee as the first RPS where median gateway p99 exceeds twice the lowest-RPS median p99 or where max error rate exceeds `0.01` (`1%`).

## Host vs Docker / Kubernetes Execution

- **Host (no Docker required)**: `bench-overhead.sh`, `bench-admission.sh`, `bench-priority.sh`, `bench-routing.sh`, `bench-failover.sh`, `bench-shutdown.sh`, `bench-wire-vs-http.sh`, `bench-soak.sh`, `bench-pprof.sh`, `bench-micro.sh`, `bench-llamacpp.sh`, and `bench-vllm.sh`.
- **Docker / kind required**: `scripts/kind-up.sh`, `scripts/chaos.sh` (`scripts/chaos/{backend-pod-kill,gateway-pod-kill,rolling-restart}.sh`), and `deploy/observability/docker-compose.yml`.

Fake-backend runs measure gateway proxying overhead and resilience behavior rather than real LLM inference performance.

## Reproduction

Run the non-Docker suite on the host and regenerate result tables:

```bash
HOST_LABEL=my-host make bench-all
```

Run chaos scenarios against a local `kind` cluster:

```bash
./scripts/kind-up.sh
./scripts/chaos.sh --scenario backend-pod-kill --runs 5 --seed 1
./scripts/chaos.sh --scenario gateway-pod-kill --runs 5 --seed 1
./scripts/chaos.sh --scenario rolling-restart --runs 5 --seed 1
```
