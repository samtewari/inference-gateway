package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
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
	UpstreamURL         string
	MaxRequestBodyBytes int64
	RequestTimeout      time.Duration
	RequestIDHeader     string
	Transport           http.RoundTripper
	Limiter             *queue.Limiter
	Pool                *router.Pool
	Retry               router.RetryConfig
}

type Server struct {
	cfg    Config
	pool   *router.Pool
	client *http.Client
	mux    *http.ServeMux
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
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	s := &Server{
		cfg:    cfg,
		pool:   pool,
		client: &http.Client{Transport: transport},
		mux:    http.NewServeMux(),
	}
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqID := strings.TrimSpace(r.Header.Get(s.cfg.RequestIDHeader))
	if reqID == "" {
		reqID = generateRequestID()
	}
	w.Header().Set(s.cfg.RequestIDHeader, reqID)

	ctx := withRequestID(r.Context(), reqID)
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	limitedBody := http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBodyBytes)
	bodyBytes, err := io.ReadAll(limitedBody)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	if s.cfg.Limiter != nil {
		priority := queue.ParsePriority(r.Header.Get("X-Priority"))
		release, err := s.cfg.Limiter.Acquire(ctx, priority)
		if err != nil {
			if errors.Is(err, queue.ErrQueueFull) {
				secs := int(math.Ceil(s.cfg.Limiter.RetryAfter().Seconds()))
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				http.Error(w, "queue full", http.StatusTooManyRequests)
				return
			}
			if errors.Is(err, queue.ErrQueueTimeout) {
				http.Error(w, "queue wait timeout", http.StatusServiceUnavailable)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
				return
			}
			return
		}
		defer release()
	}

	tried := make(map[string]struct{})
	lastStatus := http.StatusServiceUnavailable
	lastMsg := "no healthy backend available"

	for attempt := 0; attempt < s.cfg.Retry.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && r.Context().Err() == nil {
				http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
			}
			return
		}
		if attempt > 0 {
			delay := router.BackoffDelay(attempt-1, s.cfg.Retry, nil)
			if !router.SleepWithContext(ctx, delay) {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) && r.Context().Err() == nil {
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
				http.Error(w, "no healthy backend available", http.StatusServiceUnavailable)
				return
			}
			break
		}
		tried[sel.Backend.Name] = struct{}{}

		wroteAny, status, msg, retryable := s.forwardAttempt(ctx, w, r, reqID, bodyBytes, sel)
		if wroteAny {
			return
		}
		if !retryable {
			if status > 0 && r.Context().Err() == nil {
				http.Error(w, msg, status)
			}
			return
		}
		lastStatus = status
		lastMsg = msg
	}

	if r.Context().Err() == nil {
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
) (bool, int, string, bool) {
	start := time.Now()
	target := *sel.Backend.URL
	target.Path = singleJoiningSlash(sel.Backend.URL.Path, r.URL.Path)
	target.RawQuery = r.URL.RawQuery

	upReq, err := http.NewRequestWithContext(ctx, r.Method, target.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		sel.ReleaseNeutral()
		return false, http.StatusInternalServerError, "failed to build upstream request", false
	}
	copyHeaders(upReq.Header, r.Header)
	upReq.Header.Set(s.cfg.RequestIDHeader, reqID)
	if upReq.Header.Get("Content-Type") == "" {
		upReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(upReq)
	if err != nil {
		if r.Context().Err() != nil {
			sel.ReleaseNeutral()
			return false, 0, "", false
		}
		sel.RecordFailure()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return false, http.StatusGatewayTimeout, "upstream timeout", false
		}
		return false, http.StatusBadGateway, "upstream error", true
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusInternalServerError {
		_, _ = io.Copy(io.Discard, resp.Body)
		sel.RecordFailure()
		return false, resp.StatusCode, "upstream error", true
	}

	copyHeaders(w.Header(), resp.Header)
	w.Header().Set(s.cfg.RequestIDHeader, reqID)
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	isSSE := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if isSSE && flusher != nil {
		flusher.Flush()
	}

	buf := make([]byte, streamBufferSize)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				sel.ReleaseNeutral()
				return true, resp.StatusCode, "", false
			}
			if isSSE && flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				sel.RecordSuccess(time.Since(start))
			} else if r.Context().Err() != nil {
				sel.ReleaseNeutral()
			} else {
				sel.RecordFailure()
			}
			return true, resp.StatusCode, "", false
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
