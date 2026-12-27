# Benchmark Results

Fake-backend runs measure gateway overhead and resilience behavior rather than real LLM inference performance.

| Artifact | Topology | Host / Machine | Target / Achieved RPS | Requests (ok / fail / drop) | Error Rate | Latency p50 / p99 (ms) | TTFT p50 / p99 (ms) | Mean Tok/s |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| [chaos-load-20261226T045741Z.json](docs/benchmarks/chaos-load-20261226T045741Z.json) | `gateway` (127.0.0.1:8080) -> fakebackend:9000 | Sam (linux/amd64, 16 CPU, go1.23.4) | 10.00 / 6.73 | 202 / 72 / 0 | 26.28% (1x 502, 71x 503) | 183.37 / 191.21 | 22.84 / 26.95 | 86.51 |
| [fakebackend-gateway-20rps.json](docs/benchmarks/fakebackend-gateway-20rps.json) | `gateway` (127.0.0.1:18081) -> 127.0.0.1:19001 | sandbox (linux/amd64, 16 CPU, go1.23.4) | 20.00 / 20.20 | 101 / 0 / 0 | 0.00% | 141.33 / 143.80 | 22.45 / 24.85 | 85.02 |
