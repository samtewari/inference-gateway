package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/samtewari/inference-gateway/internal/config"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/server"
)

func main() {
	cfgPath := flag.String("config", "", "path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	limiter, err := queue.New(queue.Config{
		MaxInFlight: cfg.Queue.MaxInFlight,
		MaxDepth:    cfg.Queue.MaxDepth,
		WaitTimeout: cfg.Queue.WaitTimeout,
		RetryAfter:  cfg.Queue.RetryAfter,
	})
	if err != nil {
		log.Fatalf("init queue limiter: %v", err)
	}

	handler, err := server.New(server.Config{
		UpstreamURL:         cfg.UpstreamURL,
		MaxRequestBodyBytes: cfg.MaxRequestBodyBytes,
		RequestTimeout:      cfg.RequestTimeout,
		RequestIDHeader:     cfg.RequestIDHeader,
		Limiter:             limiter,
	})
	if err != nil {
		log.Fatalf("init server: %v", err)
	}

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: handler,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown error: %v", err)
		}
	}()

	log.Printf("inference-gateway listening on %s", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("listen: %v", err)
	}
}
