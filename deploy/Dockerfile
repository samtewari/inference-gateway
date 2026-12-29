FROM golang:1.27.5-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/fakebackend ./cmd/fakebackend

FROM gcr.io/distroless/static:nonroot AS fakebackend
COPY --from=builder /out/fakebackend /fakebackend
USER nonroot:nonroot
EXPOSE 9000
ENTRYPOINT ["/fakebackend"]

FROM gcr.io/distroless/static:nonroot AS gateway
COPY --from=builder /out/gateway /gateway
USER nonroot:nonroot
EXPOSE 8080 9091
ENTRYPOINT ["/gateway"]
