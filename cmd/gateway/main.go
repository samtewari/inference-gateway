package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/samtewari/inference-gateway/internal/config"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/router"
	"github.com/samtewari/inference-gateway/internal/server"
	"github.com/samtewari/inference-gateway/internal/wire"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfgPath := flag.String("config", "", "path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		logger.Error("load config failed", "error", err)
		os.Exit(1)
	}

	eff := cfg.EffectiveBackends()
	backendCfgs := make([]router.BackendConfig, len(eff))
	for i, b := range eff {
		backendCfgs[i] = router.BackendConfig{
			Name:       b.Name,
			URL:        b.URL,
			HealthPath: b.HealthPath,
		}
	}

	pool, err := router.NewPool(backendCfgs, health.BreakerConfig{
		FailureThreshold:  cfg.Health.FailureThreshold,
		OpenDuration:      cfg.Health.OpenDuration,
		HalfOpenMaxProbes: cfg.Health.HalfOpenMaxProbes,
	}, cfg.EWMAAlpha)
	if err != nil {
		logger.Error("init backend pool failed", "error", err)
		os.Exit(1)
	}

	m := metrics.New(nil)
	targets := make([]health.Target, 0, pool.Len())
	for _, b := range pool.Backends() {
		backend := b
		m.SetCircuitState(backend.Name, backend.State())
		targets = append(targets, health.Target{
			URL:         backend.HealthURL,
			OnHealthy:   func() { backend.SetActiveHealthy(true) },
			OnUnhealthy: func() { backend.SetActiveHealthy(false) },
		})
	}
	checker := health.NewChecker(targets, cfg.Health.CheckInterval, cfg.Health.CheckTimeout, nil)

	limiter, err := queue.New(queue.Config{
		MaxInFlight: cfg.Queue.MaxInFlight,
		MaxDepth:    cfg.Queue.MaxDepth,
		WaitTimeout: cfg.Queue.WaitTimeout,
		RetryAfter:  cfg.Queue.RetryAfter,
	})
	if err != nil {
		logger.Error("init queue limiter failed", "error", err)
		os.Exit(1)
	}

	handler, err := server.New(server.Config{
		MaxRequestBodyBytes: cfg.MaxRequestBodyBytes,
		RequestTimeout:      cfg.RequestTimeout,
		RequestIDHeader:     cfg.RequestIDHeader,
		Limiter:             limiter,
		Pool:                pool,
		Retry: router.RetryConfig{
			MaxAttempts: cfg.Retry.MaxAttempts,
			BaseBackoff: cfg.Retry.BaseBackoff,
			MaxBackoff:  cfg.Retry.MaxBackoff,
		},
		Metrics: m,
		Logger:  logger,
	})
	if err != nil {
		logger.Error("init server failed", "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: handler,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	checkerCtx, stopChecker := context.WithCancel(context.Background())
	checker.Start(checkerCtx)

	tcpCtx, stopTCP := context.WithCancel(context.Background())
	tcpDone := make(chan struct{})
	if cfg.TCP.ListenAddr != "" {
		ln, err := net.Listen("tcp", cfg.TCP.ListenAddr)
		if err != nil {
			stopTCP()
			stopChecker()
			checker.Wait()
			logger.Error("tcp listen failed", "addr", cfg.TCP.ListenAddr, "error", err)
			os.Exit(1)
		}
		tcpSrv := wire.NewServer(wire.ServerConfig{
			MaxFrameSize:    cfg.TCP.MaxFrameSize,
			ReadTimeout:     cfg.TCP.ReadTimeout,
			WriteTimeout:    cfg.TCP.WriteTimeout,
			IdleTimeout:     cfg.TCP.IdleTimeout,
			KeepAlivePeriod: cfg.TCP.KeepAlivePeriod,
			WriteBufferSize: cfg.TCP.WriteBufferSize,
			Logger:          logger,
		}, newWireHandler(handler))
		logger.Info("tcp wire listener started", "addr", cfg.TCP.ListenAddr)
		go func() {
			defer close(tcpDone)
			if err := tcpSrv.Serve(tcpCtx, ln); err != nil {
				logger.Error("tcp server error", "error", err)
			}
		}()
	} else {
		close(tcpDone)
	}

	go func() {
		<-ctx.Done()
		stopTCP()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown error", "error", err)
		}
		<-tcpDone
		stopChecker()
		checker.Wait()
	}()

	logger.Info("inference-gateway listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		stopTCP()
		<-tcpDone
		stopChecker()
		checker.Wait()
		logger.Error("listen failed", "error", err)
		os.Exit(1)
	}
	stopTCP()
	<-tcpDone
	stopChecker()
	checker.Wait()
}
