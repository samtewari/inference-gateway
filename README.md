# inference-gateway

Production-style LLM inference gateway written in Go.

## Status

Scaffolded (`v0.1.0`). See [docs/requirements.md](docs/requirements.md) and [docs/design.md](docs/design.md).

## Layout

- `cmd/gateway`: gateway server binary
- `cmd/fakebackend`: deterministic OpenAI-compatible streaming backend for tests
- `internal/config`: YAML and environment configuration loader
- `internal/server`: HTTP and SSE proxy handlers
- `internal/queue`: bounded priority queue and admission control
- `internal/router`: backend pool and load-aware routing
- `internal/health`: active/passive health checks and circuit breaker
- `docs`: requirements, design, and benchmark outputs

## Development

- `make build`: compile binaries
- `make test`: run tests with race detector and coverage
- `make lint`: run `gofmt`, `go vet`, and `golangci-lint`

## License

MIT. See [LICENSE](LICENSE).
