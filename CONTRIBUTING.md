# Contributing

## Workflow

1. Create a branch from `main` using `feat/`, `fix/`, `perf/`, `test/`, `ci/`, `docs/`, or `chore/`.
2. Keep commits atomic and follow Conventional Commits (`feat:`, `fix:`, `test:`, `refactor:`, `perf:`, `ci:`, `build:`, `docs:`, `chore:`).
3. Include tests with code changes. For bug fixes, write a failing test first and commit it before the fix.
4. Keep code self-documenting without unnecessary comments; document public behavior in `docs/`.
5. Run checks before opening a PR or merging:

```bash
gofmt -l .
go mod tidy && git diff --exit-code go.mod go.sum
go vet ./...
golangci-lint run ./...
go test -race -count=1 -shuffle=on -cover ./internal/...
```

## Coverage and Dependencies

- Maintain at least 85% statement coverage on every package under `internal/`.
- Prefer the Go standard library. Approved direct third-party dependencies are `github.com/prometheus/client_golang` and `gopkg.in/yaml.v3`.
- Never commit fabricated benchmark figures; save raw outputs under `docs/benchmarks/` and regenerate tables with `scripts/render-benchmarks.py`.
