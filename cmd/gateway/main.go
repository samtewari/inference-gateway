package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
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

	breakerCfg := health.BreakerConfig{
		FailureThreshold:  cfg.Health.FailureThreshold,
		OpenDuration:      cfg.Health.OpenDuration,
		HalfOpenMaxProbes: cfg.Health.HalfOpenMaxProbes,
	}

	var pool *router.Pool
	if cfg.BackendsDNS.Service != "" {
		pool = router.NewEmptyPool(breakerCfg, cfg.EWMAAlpha)
	} else {
		eff := cfg.EffectiveBackends()
		backendCfgs := make([]router.BackendConfig, len(eff))
		for i, b := range eff {
			backendCfgs[i] = router.BackendConfig{
				Name:       b.Name,
				URL:        b.URL,
				HealthPath: b.HealthPath,
			}
		}
		var err error
		pool, err = router.NewPool(backendCfgs, breakerCfg, cfg.EWMAAlpha)
		if err != nil {
			logger.Error("init backend pool failed", "error", err)
			os.Exit(1)
		}
	}

	pool.SetMaxEjectionPercent(cfg.Health.MaxEjectionPercent)
	if err := pool.SetPolicy(cfg.Routing.Policy); err != nil {
		logger.Error("init routing policy failed", "error", err)
		os.Exit(1)
	}

	m := metrics.New(nil)
	buildTargets := func(backends []*router.Backend) []health.Target {
		targets := make([]health.Target, 0, len(backends))
		for _, b := range backends {
			if b.IsDraining() {
				continue
			}
			backend := b
			m.SetCircuitState(backend.Name, backend.State())
			targets = append(targets, health.Target{
				URL:         backend.HealthURL,
				OnHealthy:   func() { backend.SetActiveHealthy(true) },
				OnUnhealthy: func() { backend.SetActiveHealthy(false) },
			})
		}
		return targets
	}
	checker := health.NewChecker(buildTargets(pool.Backends()), cfg.Health.CheckInterval, cfg.Health.CheckTimeout, nil)

	var discovery *router.DNSDiscovery
	if cfg.BackendsDNS.Service != "" {
		var err error
		discovery, err = router.NewDNSDiscovery(pool, router.DNSConfig{
			Service:         cfg.BackendsDNS.Service,
			Port:            cfg.BackendsDNS.Port,
			Scheme:          cfg.BackendsDNS.Scheme,
			HealthPath:      cfg.BackendsDNS.HealthPath,
			RefreshInterval: cfg.BackendsDNS.RefreshInterval,
			OnReconcile: func(backends []*router.Backend) {
				checker.SetTargets(buildTargets(backends))
			},
		})
		if err != nil {
			logger.Error("init dns discovery failed", "error", err)
			os.Exit(1)
		}
		if err := discovery.RefreshOnce(context.Background()); err != nil {
			logger.Warn("initial dns discovery failed", "error", err)
		}
	}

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
		FirstByteTimeout:    cfg.FirstByteTimeout,
		StreamIdleTimeout:   cfg.StreamIdleTimeout,
		ValidateRequests:    cfg.Validation.Strict,
		RequestIDHeader:     cfg.RequestIDHeader,
		Limiter:             limiter,
		Pool:                pool,
		Retry: router.RetryConfig{
			MaxAttempts:      cfg.Retry.MaxAttempts,
			BaseBackoff:      cfg.Retry.BaseBackoff,
			MaxBackoff:       cfg.Retry.MaxBackoff,
			BudgetRatio:      cfg.Retry.BudgetRatio,
			BudgetWindow:     cfg.Retry.BudgetWindow,
			BudgetMinRetries: cfg.Retry.BudgetMinRetries,
		},
		Metrics:               m,
		Logger:                logger,
		RequireHealthyBackend: cfg.Readiness.RequireHealthyBackend,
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
	if discovery != nil {
		discovery.Start(checkerCtx)
	}

	tcpCtx, stopTCP := context.WithCancel(context.Background())
	tcpDone := make(chan struct{})
	if cfg.TCP.ListenAddr != "" {
		ln, err := net.Listen("tcp", cfg.TCP.ListenAddr)
		if err != nil {
			stopTCP()
			stopChecker()
			if discovery != nil {
				discovery.Wait()
			}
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

	var pprofSrv *http.Server
	if cfg.PprofAddr != "" {
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		pprofSrv = &http.Server{
			Addr:    cfg.PprofAddr,
			Handler: pprofMux,
		}
		logger.Info("pprof listener started", "addr", cfg.PprofAddr)
		go func() {
			if err := pprofSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("pprof server error", "error", err)
			}
		}()
	}

	go func() {
		<-ctx.Done()
		handler.SetDraining(true)
		stopTCP()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if pprofSrv != nil {
			_ = pprofSrv.Shutdown(shutdownCtx)
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown error", "error", err)
		}
		<-tcpDone
		stopChecker()
		if discovery != nil {
			discovery.Wait()
		}
		checker.Wait()
	}()

	logger.Info("inference-gateway listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		stopTCP()
		<-tcpDone
		stopChecker()
		if discovery != nil {
			discovery.Wait()
		}
		checker.Wait()
		logger.Error("listen failed", "error", err)
		os.Exit(1)
	}
	stopTCP()
	<-tcpDone
	stopChecker()
	if discovery != nil {
		discovery.Wait()
	}
	checker.Wait()
}
