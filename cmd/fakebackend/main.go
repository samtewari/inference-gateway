package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
)

func main() {
	addr := flag.String("addr", ":9000", "listen address")
	ttft := flag.Duration("ttft", 50*time.Millisecond, "time to first token")
	interToken := flag.Duration("inter-token", 20*time.Millisecond, "inter-token delay")
	tokens := flag.Int("tokens", 16, "default token count")
	errRate := flag.Float64("error-rate", 0, "error injection rate [0,1]")
	errStatus := flag.Int("error-status", http.StatusInternalServerError, "HTTP status for injected errors")
	model := flag.String("model", "fake-model", "model name")
	seed := flag.Int64("seed", 1, "RNG seed for error injection")
	flag.Parse()

	handler := fakebackend.New(fakebackend.Config{
		TTFT:            *ttft,
		InterTokenDelay: *interToken,
		TokenCount:      *tokens,
		ErrorRate:       *errRate,
		ErrorStatus:     *errStatus,
		Model:           *model,
		Seed:            *seed,
	})
	srv := &http.Server{
		Addr:    *addr,
		Handler: handler,
	}
	log.Printf("fakebackend listening on %s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("fakebackend: %v", err)
	}
}
