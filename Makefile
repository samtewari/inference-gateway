BINARY_GATEWAY := bin/gateway
BINARY_FAKEBACKEND := bin/fakebackend
BINARY_LOADGEN := bin/loadgen
IMAGE := inference-gateway:dev
FUZZTIME ?= 15s
SCENARIO ?= backend-pod-kill

.PHONY: help build test cover lint fuzz vuln run docker bench-all chaos

help:
	@echo "Targets:"
	@echo "  build      Compile gateway, fakebackend, and loadgen binaries"
	@echo "  test       Run tests with -race, -shuffle=on, and coverage"
	@echo "  cover      Generate coverage.out and print per-function summary"
	@echo "  lint       Run gofmt, go vet, and golangci-lint"
	@echo "  fuzz       Run all fuzz targets for FUZZTIME (default 15s)"
	@echo "  vuln       Run govulncheck against the module"
	@echo "  run        Run gateway with go run"
	@echo "  docker     Build gateway Docker image"
	@echo "  bench-all  Run local non-Docker benchmark scripts"
	@echo "  chaos      Run kind chaos scenario SCENARIO (default backend-pod-kill)"

build:
	go build -o $(BINARY_GATEWAY) ./cmd/gateway
	go build -o $(BINARY_FAKEBACKEND) ./cmd/fakebackend
	go build -o $(BINARY_LOADGEN) ./cmd/loadgen

test:
	go test -race -count=1 -shuffle=on -cover ./...

cover:
	go test -race -count=1 -coverprofile=coverage.out ./internal/...
	go tool cover -func=coverage.out

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...
	golangci-lint run ./...

fuzz:
	go test -fuzz=FuzzDecodeFrame -fuzztime=$(FUZZTIME) ./internal/wire
	go test -fuzz=FuzzParseConfig -fuzztime=$(FUZZTIME) ./internal/config
	go test -fuzz=FuzzValidateChatRequest -fuzztime=$(FUZZTIME) ./internal/server
	go test -fuzz=FuzzSSEObserver -fuzztime=$(FUZZTIME) ./internal/server

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...

run:
	go run ./cmd/gateway

docker:
	docker build -t $(IMAGE) -f deploy/Dockerfile .

bench-all:
	@echo "Estimated total runtime: ~50 minutes (overhead ~35m, admission ~3.5m, priority ~0.6m, routing ~1.2m, failover ~0.6m, shutdown ~0.1m, wire-vs-http ~0.5m, micro ~0.5m; soak ~15m optional via RUN_SOAK=1)"
	./scripts/bench-overhead.sh
	./scripts/bench-admission.sh
	./scripts/bench-priority.sh
	./scripts/bench-routing.sh
	./scripts/bench-failover.sh
	./scripts/bench-shutdown.sh
	./scripts/bench-wire-vs-http.sh
	./scripts/bench-micro.sh
	@if [ "$${RUN_SOAK:-0}" = "1" ]; then ./scripts/bench-soak.sh; fi
	python3 scripts/render-benchmarks.py

chaos:
	./scripts/chaos.sh --scenario $(SCENARIO)
