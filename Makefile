BINARY_GATEWAY := bin/gateway
BINARY_FAKEBACKEND := bin/fakebackend
BINARY_LOADGEN := bin/loadgen
IMAGE := inference-gateway:dev

.PHONY: build test lint run docker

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
