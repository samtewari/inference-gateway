# Changelog

All notable changes to this project are documented in this file.

## [v0.2.0] - 2026-12-25

### Added
- `internal/config`: YAML subset parser, `GATEWAY_*` environment overrides, and startup validation.
- `internal/fakebackend` and `cmd/fakebackend`: deterministic OpenAI-compatible streaming server (`/v1/chat/completions`, `/v1/models`, `/health`).
- `internal/server`: `POST /v1/chat/completions` proxy with SSE chunk flushing, context cancellation propagation, body size limits, request timeouts, and request IDs.
- `cmd/gateway`: initial gateway entrypoint.

## [v0.1.0] - 2026-12-25

### Added
- Go module (`github.com/samtewari/inference-gateway`), `Makefile`, `.golangci.yml`, `.gitignore`, `.editorconfig`, and MIT `LICENSE`.
- Initial `README.md`, `docs/requirements.md`, and `docs/design.md`.
