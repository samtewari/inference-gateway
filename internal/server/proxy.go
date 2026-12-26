package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/samtewari/inference-gateway/internal/queue"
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
}

type Server struct {
	cfg      Config
	upstream *url.URL
	client   *http.Client
	mux      *http.ServeMux
}

func New(cfg Config) (*Server, error) {
	u, err := url.Parse(cfg.UpstreamURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("invalid upstream URL")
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
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	s := &Server{
		cfg:      cfg,
		upstream: u,
		client:   &http.Client{Transport: transport},
		mux:      http.NewServeMux(),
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

	target := *s.upstream
	target.Path = singleJoiningSlash(s.upstream.Path, r.URL.Path)
	target.RawQuery = r.URL.RawQuery

	upReq, err := http.NewRequestWithContext(ctx, r.Method, target.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		http.Error(w, "failed to build upstream request", http.StatusInternalServerError)
		return
	}
	copyHeaders(upReq.Header, r.Header)
	upReq.Header.Set(s.cfg.RequestIDHeader, reqID)
	if upReq.Header.Get("Content-Type") == "" {
		upReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(upReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "upstream error", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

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
				return
			}
			if isSSE && flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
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
