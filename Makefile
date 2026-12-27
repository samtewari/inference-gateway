BINARY_GATEWAY := bin/gateway
BINARY_FAKEBACKEND := bin/fakebackend
BINARY_LOADGEN := bin/loadgen
IMAGE := inference-gateway:dev

.PHONY: build test lint run docker bench-all

build:
	go build -o $(BINARY_GATEWAY) ./cmd/gateway
	go build -o $(BINARY_FAKEBACKEND) ./cmd/fakebackend
	go build -o $(BINARY_LOADGEN) ./cmd/loadgen

test:
	go test -race -cover ./...

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...
	golangci-lint run ./...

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
