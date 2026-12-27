package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/router"
)

const streamBufferSize = 4096

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailers":            {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

type Config struct {
	UpstreamURL           string
	MaxRequestBodyBytes   int64
	RequestTimeout        time.Duration
	FirstByteTimeout      time.Duration
	StreamIdleTimeout     time.Duration
	ValidateRequests      bool
	RequestIDHeader       string
	Transport             http.RoundTripper
	Limiter               *queue.Limiter
	Pool                  *router.Pool
	Retry                 router.RetryConfig
	Metrics               *metrics.Metrics
	Logger                *slog.Logger
	RequireHealthyBackend bool
}

type Server struct {
	cfg      Config
	pool     *router.Pool
	budget   *router.RetryBudget
	client   *http.Client
	mux      *http.ServeMux
	logger   *slog.Logger
	draining atomic.Bool
}

func (s *Server) SetDraining(draining bool) {
	s.draining.Store(draining)
}

func (s *Server) IsDraining() bool {
	return s.draining.Load()
}

func New(cfg Config) (*Server, error) {
	pool := cfg.Pool
	if pool == nil {
		p, err := router.NewPool(
			[]router.BackendConfig{{Name: "default", URL: cfg.UpstreamURL, HealthPath: "/health"}},
			health.BreakerConfig{},
			0.2,
		)
		if err != nil {
			return nil, errors.New("invalid upstream URL")
		}
		pool = p
	}
	if cfg.MaxRequestBodyBytes <= 0 {
		cfg.MaxRequestBodyBytes = 1 << 20
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 60 * time.Second
	}
	if cfg.RequestIDHeader == "" {
		cfg.RequestIDHeader = "X-Request-ID"
	}
	if cfg.Retry.MaxAttempts <= 0 {
		cfg.Retry = router.DefaultRetryConfig()
	}
	minRetries := 3
	if cfg.Retry.BudgetMinRetries != nil {
		minRetries = *cfg.Retry.BudgetMinRetries
	}
	budget := router.NewRetryBudget(router.RetryBudgetConfig{
		Ratio:      cfg.Retry.BudgetRatio,
		Window:     cfg.Retry.BudgetWindow,
		MinRetries: minRetries,
	})
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	s := &Server{
		cfg:    cfg,
		pool:   pool,
		budget: budget,
		client: &http.Client{Transport: transport},
		mux:    http.NewServeMux(),
		logger: logger,
	}
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	if cfg.Metrics != nil {
		s.mux.Handle("GET /metrics", http.HandlerFunc(s.handleMetrics))
	}
	return s, nil
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"draining"}`))
		return
	}
	if !s.cfg.RequireHealthyBackend || s.pool.HasHealthy() {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"status":"not_ready"}`))
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	s.syncGauges()
	s.cfg.Metrics.Handler().ServeHTTP(w, r)
}

func (s *Server) syncGauges() {
	if s.cfg.Metrics == nil {
		return
	}
	if s.cfg.Limiter != nil {
		st := s.cfg.Limiter.Stats()
		s.cfg.Metrics.QueueDepth.Set(float64(st.QueueDepth))
		s.cfg.Metrics.InFlight.Set(float64(st.InFlight))
	}
	for _, b := range s.pool.Backends() {
		s.cfg.Metrics.SetCircuitState(b.Name, b.State())
		s.cfg.Metrics.SetBackendInFlight(b.Name, b.Outstanding())
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := strings.TrimSpace(r.Header.Get(s.cfg.RequestIDHeader))
	if reqID == "" {
		reqID = generateRequestID()
	}
	w.Header().Set(s.cfg.RequestIDHeader, reqID)
	log := s.logger.With("request_id", reqID)
	defer func() {
		if s.cfg.Metrics != nil {
			s.cfg.Metrics.ObserveRequestDuration(time.Since(reqStart))
		}
	}()

	ctx := withRequestID(r.Context(), reqID)
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	limitedBody := http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBodyBytes)
	bodyBytes, err := io.ReadAll(limitedBody)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			log.Warn("request rejected", "status", http.StatusRequestEntityTooLarge, "reason", "body_too_large")
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		log.Warn("request rejected", "status", http.StatusBadRequest, "reason", "body_read_error")
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	if s.cfg.ValidateRequests {
		if err := validateChatRequest(r, bodyBytes); err != nil {
			log.Warn("request rejected", "status", http.StatusBadRequest, "reason", "invalid_request")
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	if s.cfg.Limiter != nil {
		priority := queue.ParsePriority(r.Header.Get("X-Priority"))
		waitStart := time.Now()
		release, err := s.cfg.Limiter.Acquire(ctx, priority)
		waitDur := time.Since(waitStart)
		if s.cfg.Metrics != nil {
			s.cfg.Metrics.ObserveQueueWait(waitDur)
			s.syncGauges()
		}
		if err != nil {
			if errors.Is(err, queue.ErrQueueFull) {
				secs := int(math.Ceil(s.cfg.Limiter.RetryAfter().Seconds()))
				if secs < 1 {
					secs = 1
				}
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncQueueRejection("queue_full")
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				log.Warn("request rejected", "status", http.StatusTooManyRequests, "reason", "queue_full")
				http.Error(w, "queue full", http.StatusTooManyRequests)
				return
			}
			if errors.Is(err, queue.ErrQueueTimeout) {
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncQueueRejection("queue_timeout")
				}
				log.Warn("request rejected", "status", http.StatusServiceUnavailable, "reason", "queue_timeout")
				http.Error(w, "queue wait timeout", http.StatusServiceUnavailable)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				log.Warn("request rejected", "status", http.StatusGatewayTimeout, "reason", "deadline_exceeded")
				http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
				return
			}
			log.Info("request canceled while queued")
			return
		}
		defer func() {
			release()
			s.syncGauges()
		}()
	}

	tried := make(map[string]struct{})
	lastStatus := http.StatusServiceUnavailable
	lastMsg := "no healthy backend available"
	s.budget.RecordRequest()

	for attempt := 0; attempt < s.cfg.Retry.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && r.Context().Err() == nil {
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncUpstreamError("timeout")
				}
				log.Warn("request timed out", "status", http.StatusGatewayTimeout)
				http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
			}
			return
		}
		if attempt > 0 {
			if !s.budget.AllowRetry() {
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncRetryBudgetExhausted()
				}
				log.Warn("retry budget exhausted", "status", lastStatus, "attempt", attempt+1)
				break
			}
			if s.cfg.Metrics != nil {
				s.cfg.Metrics.IncRetry()
			}
			delay := router.BackoffDelay(attempt-1, s.cfg.Retry, nil)
			if !router.SleepWithContext(ctx, delay) {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) && r.Context().Err() == nil {
					if s.cfg.Metrics != nil {
						s.cfg.Metrics.IncUpstreamError("timeout")
					}
					log.Warn("request timed out during backoff", "status", http.StatusGatewayTimeout)
					http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
				}
				return
			}
		}

		exclude := tried
		if s.pool.Len() == 1 {
			exclude = nil
		}
		sel, err := s.pool.Pick(exclude)
		if err != nil {
			if attempt == 0 {
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncUpstreamError("no_healthy")
				}
				log.Warn("no healthy backend", "status", http.StatusServiceUnavailable)
				http.Error(w, "no healthy backend available", http.StatusServiceUnavailable)
				return
			}
			break
		}
		tried[sel.Backend.Name] = struct{}{}

		wroteAny, status, msg, retryable, ttft := s.forwardAttempt(ctx, w, r, reqID, bodyBytes, sel, log)
		s.syncGauges()
		if wroteAny {
			log.Info("request completed", "backend", sel.Backend.Name, "status", status, "attempt", attempt+1, "ttft_ms", float64(ttft)/float64(time.Millisecond))
			return
		}
		if !retryable {
			if status > 0 && r.Context().Err() == nil {
				log.Warn("request failed", "backend", sel.Backend.Name, "status", status, "attempt", attempt+1, "ttft_ms", float64(ttft)/float64(time.Millisecond))
				http.Error(w, msg, status)
			}
			return
		}
		lastStatus = status
		lastMsg = msg
	}

	if r.Context().Err() == nil {
		log.Warn("request exhausted retries", "status", lastStatus)
		http.Error(w, lastMsg, lastStatus)
	}
}

func (s *Server) forwardAttempt(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	bodyBytes []byte,
	sel *router.Selection,
	log *slog.Logger,
) (bool, int, string, bool, time.Duration) {
	start := time.Now()
	prevState := sel.Backend.State()
	target := *sel.Backend.URL
	target.Path = singleJoiningSlash(sel.Backend.URL.Path, r.URL.Path)
	target.RawQuery = r.URL.RawQuery

	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	defer cancelAttempt()

	var firstByteTimedOut atomic.Bool
	var fbTimer *time.Timer
	if s.cfg.FirstByteTimeout > 0 {
		fbTimer = time.AfterFunc(s.cfg.FirstByteTimeout, func() {
			firstByteTimedOut.Store(true)
			cancelAttempt()
		})
	}

	upReq, err := http.NewRequestWithContext(attemptCtx, r.Method, target.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		if fbTimer != nil {
			fbTimer.Stop()
		}
		sel.ReleaseNeutral()
		return false, http.StatusInternalServerError, "failed to build upstream request", false, 0
	}
	copyHeaders(upReq.Header, r.Header)
	upReq.Header.Set(s.cfg.RequestIDHeader, reqID)
	if upReq.Header.Get("Content-Type") == "" {
		upReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(upReq)
	if fbTimer != nil {
		fbTimer.Stop()
	}
	if err != nil {
		if r.Context().Err() != nil {
			sel.ReleaseNeutral()
			log.Info("client canceled request", "backend", sel.Backend.Name)
			return false, 0, "", false, 0
		}
		sel.RecordFailure()
		if s.cfg.Metrics != nil && prevState != health.StateOpen && sel.Backend.State() == health.StateOpen {
			s.cfg.Metrics.IncEjection(sel.Backend.Name)
		}
		if firstByteTimedOut.Load() || errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if s.cfg.Metrics != nil {
				s.cfg.Metrics.IncUpstreamError("timeout")
				s.cfg.Metrics.ObserveBackendRequest(sel.Backend.Name, http.StatusGatewayTimeout, time.Since(start))
			}
			log.Warn("upstream timeout", "backend", sel.Backend.Name, "error", err)
			return false, http.StatusGatewayTimeout, "upstream timeout", false, 0
		}
		if s.cfg.Metrics != nil {
			s.cfg.Metrics.IncUpstreamError("connect")
			s.cfg.Metrics.ObserveBackendRequest(sel.Backend.Name, http.StatusBadGateway, time.Since(start))
		}
		log.Warn("upstream connect error", "backend", sel.Backend.Name, "error", err)
		return false, http.StatusBadGateway, "upstream error", true, 0
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusInternalServerError {
		_, _ = io.Copy(io.Discard, resp.Body)
		sel.RecordFailure()
		if s.cfg.Metrics != nil {
			s.cfg.Metrics.IncUpstreamError("status_5xx")
			s.cfg.Metrics.ObserveBackendRequest(sel.Backend.Name, resp.StatusCode, time.Since(start))
			if prevState != health.StateOpen && sel.Backend.State() == health.StateOpen {
				s.cfg.Metrics.IncEjection(sel.Backend.Name)
			}
		}
		log.Warn("upstream 5xx", "backend", sel.Backend.Name, "status", resp.StatusCode)
		return false, resp.StatusCode, "upstream error", true, 0
	}

	copyHeaders(w.Header(), resp.Header)
	w.Header().Set(s.cfg.RequestIDHeader, reqID)
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	isSSE := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if isSSE && flusher != nil {
		flusher.Flush()
	}

	var obs *sseObserver
	if isSSE && s.cfg.Metrics != nil {
		obs = newSSEObserver(start, time.Now, s.cfg.Metrics.ObserveTTFT, s.cfg.Metrics.ObserveInterToken)
	}

	var idleTimedOut atomic.Bool
	var idleTimer *time.Timer
	if isSSE && s.cfg.StreamIdleTimeout > 0 {
		idleTimer = time.AfterFunc(s.cfg.StreamIdleTimeout, func() {
			idleTimedOut.Store(true)
			cancelAttempt()
		})
		defer idleTimer.Stop()
	}

	buf := make([]byte, streamBufferSize)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if idleTimer != nil {
				idleTimer.Reset(s.cfg.StreamIdleTimeout)
			}
			if obs != nil {
				obs.Write(buf[:n])
			}
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				sel.ReleaseNeutral()
				var ttft time.Duration
				if obs != nil {
					ttft = obs.TTFT()
				}
				return true, resp.StatusCode, "", false, ttft
			}
			if isSSE && flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			var ttft time.Duration
			if obs != nil {
				obs.Flush()
				ttft = obs.TTFT()
				if obs.Tokens() > 0 {
					s.cfg.Metrics.ObserveTokensPerSecond(obs.TokensPerSecond(time.Now()))
				}
			}
			dur := time.Since(start)
			if s.cfg.Metrics != nil {
				s.cfg.Metrics.ObserveBackendRequest(sel.Backend.Name, resp.StatusCode, dur)
			}
			if errors.Is(readErr, io.EOF) {
				sel.RecordSuccess(dur)
			} else if r.Context().Err() != nil {
				sel.ReleaseNeutral()
			} else {
				sel.RecordFailure()
				errClass := "mid_stream"
				errMsg := `data: {"error":{"message":"upstream stream error","type":"upstream_error"}}` + "\n\n"
				if idleTimedOut.Load() {
					errClass = "stream_idle_timeout"
					errMsg = `data: {"error":{"message":"upstream stream idle timeout","type":"timeout"}}` + "\n\n"
				}
				if s.cfg.Metrics != nil {
					s.cfg.Metrics.IncUpstreamError(errClass)
					if prevState != health.StateOpen && sel.Backend.State() == health.StateOpen {
						s.cfg.Metrics.IncEjection(sel.Backend.Name)
					}
				}
				if isSSE {
					_, _ = w.Write([]byte(errMsg))
					if flusher != nil {
						flusher.Flush()
					}
				}
				log.Warn("upstream mid-stream error", "backend", sel.Backend.Name, "error", readErr, "class", errClass)
			}
			return true, resp.StatusCode, "", false, ttft
		}
	}
}

func copyHeaders(dst, src http.Header) {
	skip := make(map[string]struct{})
	for _, conn := range src.Values("Connection") {
		for _, field := range strings.Split(conn, ",") {
			if trimmed := strings.TrimSpace(field); trimmed != "" {
				skip[http.CanonicalHeaderKey(trimmed)] = struct{}{}
			}
		}
	}
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if _, ok := hopByHopHeaders[ck]; ok {
			continue
		}
		if _, ok := skip[ck]; ok {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	default:
		return a + b
	}
}
