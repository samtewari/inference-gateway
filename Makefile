BINARY_GATEWAY := bin/gateway
BINARY_FAKEBACKEND := bin/fakebackend
IMAGE := inference-gateway:dev

.PHONY: build test lint run docker

build:
	go build -o $(BINARY_GATEWAY) ./cmd/gateway
	go build -o $(BINARY_FAKEBACKEND) ./cmd/fakebackend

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
