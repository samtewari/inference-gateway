package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestProxyValidationAndRouting(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "valid http", url: "http://localhost:8000"},
		{name: "valid https", url: "https://example.com"},
		{name: "empty", url: "", wantErr: true},
		{name: "bad scheme", url: "ftp://localhost:8000", wantErr: true},
		{name: "missing host", url: "http://", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(Config{UpstreamURL: tc.url})
			if (err != nil) != tc.wantErr {
				t.Fatalf("New() err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestProxySSEStreamingWithFakeBackend(t *testing.T) {
	backend := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            10 * time.Millisecond,
		InterTokenDelay: 15 * time.Millisecond,
		TokenCount:      4,
		Model:           "fake-1",
	}))
	defer backend.Close()

	gwHandler, err := New(Config{
		UpstreamURL:         backend.URL,
		MaxRequestBodyBytes: 4096,
		RequestTimeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gw := httptest.NewServer(gwHandler)
	defer gw.Close()

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Fatalf("missing X-Request-ID")
	}

	scanner := bufio.NewScanner(resp.Body)
	var arrivals []time.Time
	var events []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			arrivals = append(arrivals, time.Now())
			events = append(events, strings.TrimPrefix(line, "data: "))
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(events) != 6 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("unexpected events (%d): %v", len(events), events)
	}
	if arrivals[3].Sub(arrivals[0]) < 25*time.Millisecond {
		t.Fatalf("expected incremental streaming flush, got span %v", arrivals[3].Sub(arrivals[0]))
	}
}

func TestProxyRequestIDPropagation(t *testing.T) {
	var seenID atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenID.Store(r.Header.Get("X-Request-ID"))
		if r.Header.Get("Connection") != "" {
			t.Errorf("hop-by-hop Connection header leaked")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	gw, err := New(Config{UpstreamURL: upstream.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("X-Request-ID", "client-req-123")
	req.Header.Set("Connection", "X-Hop-Secret")
	req.Header.Set("X-Hop-Secret", "drop-me")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("X-Request-ID"); got != "client-req-123" {
		t.Fatalf("response X-Request-ID = %q", got)
	}
	if got, _ := seenID.Load().(string); got != "client-req-123" {
		t.Fatalf("upstream X-Request-ID = %q", got)
	}
}

func TestProxyBodyLimitAndTimeouts(t *testing.T) {
	slowBackend := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:       300 * time.Millisecond,
		TokenCount: 2,
	}))
	defer slowBackend.Close()

	tests := []struct {
		name       string
		upstream   string
		maxBody    int64
		timeout    time.Duration
		body       string
		wantStatus int
	}{
		{
			name:       "body too large",
			upstream:   slowBackend.URL,
			maxBody:    8,
			timeout:    time.Second,
			body:       `{"content":"too long"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "upstream timeout",
			upstream:   slowBackend.URL,
			maxBody:    1024,
			timeout:    40 * time.Millisecond,
			body:       `{}`,
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name:       "upstream unreachable",
			upstream:   "http://127.0.0.1:1",
			maxBody:    1024,
			timeout:    500 * time.Millisecond,
			body:       `{}`,
			wantStatus: http.StatusBadGateway,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gw, err := New(Config{
				UpstreamURL:         tc.upstream,
				MaxRequestBodyBytes: tc.maxBody,
				RequestTimeout:      tc.timeout,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestProxyClientCancellationPropagates(t *testing.T) {
	canceled := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			canceled <- struct{}{}
		case <-time.After(2 * time.Second):
		}
	}))
	defer upstream.Close()

	gwHandler, err := New(Config{
		UpstreamURL:    upstream.URL,
		RequestTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gw := httptest.NewServer(gwHandler)
	defer gw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()

	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
	}

	select {
	case <-canceled:
	case <-time.After(1 * time.Second):
		t.Fatalf("upstream context was not canceled")
	}
}

func TestRequestIDContextHelpers(t *testing.T) {
	ctx := withRequestID(context.Background(), "abc")
	if got := RequestIDFromContext(ctx); got != "abc" {
		t.Fatalf("RequestIDFromContext = %q", got)
	}
	id := generateRequestID()
	if len(id) != 36 {
		t.Fatalf("unexpected uuid length: %q", id)
	}
}

func TestProxyAdmissionControlResponses(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-block
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	lim, err := queue.New(queue.Config{
		MaxInFlight: 1,
		MaxDepth:    1,
		WaitTimeout: 60 * time.Millisecond,
		RetryAfter:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("queue.New: %v", err)
	}

	gw, err := New(Config{
		UpstreamURL: upstream.URL,
		Limiter:     lim,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	firstDone := make(chan int, 1)
	go func() {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
		if err != nil {
			firstDone <- 0
			return
		}
		resp.Body.Close()
		firstDone <- resp.StatusCode
	}()
	<-started

	timeoutDone := make(chan int, 1)
	go func() {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
		if err != nil {
			timeoutDone <- 0
			return
		}
		resp.Body.Close()
		timeoutDone <- resp.StatusCode
	}()

	deadline := time.Now().Add(time.Second)
	for lim.Stats().QueueDepth < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	fullResp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("full request: %v", err)
	}
	fullResp.Body.Close()
	if fullResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("full status = %d, want 429", fullResp.StatusCode)
	}
	if fullResp.Header.Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", fullResp.Header.Get("Retry-After"))
	}

	if code := <-timeoutDone; code != http.StatusServiceUnavailable {
		t.Fatalf("timeout status = %d, want 503", code)
	}

	close(block)
	if code := <-firstDone; code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", code)
	}
}

func TestProxyRetryBeforeFirstByteAndNoRetryAfterStreamStarts(t *testing.T) {
	failing := fakebackend.New(fakebackend.Config{
		FailFirst:   1,
		ErrorStatus: http.StatusBadGateway,
		TokenCount:  2,
	})
	failSrv := httptest.NewServer(failing)
	defer failSrv.Close()

	healthy := fakebackend.New(fakebackend.Config{TokenCount: 2})
	healthySrv := httptest.NewServer(healthy)
	defer healthySrv.Close()

	pool, err := router.NewPool([]router.BackendConfig{
		{Name: "b1", URL: failSrv.URL},
		{Name: "b2", URL: healthySrv.URL},
	}, health.BreakerConfig{FailureThreshold: 3, OpenDuration: time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}

	gw, err := New(Config{
		Pool: pool,
		Retry: router.RetryConfig{
			MaxAttempts: 2,
			BaseBackoff: 5 * time.Millisecond,
			MaxBackoff:  10 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected retry to succeed on healthy backend, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "[DONE]") {
		t.Fatalf("expected complete SSE stream")
	}

	midFail := fakebackend.New(fakebackend.Config{
		TokenCount:      5,
		DisconnectAfter: 2,
	})
	midSrv := httptest.NewServer(midFail)
	defer midSrv.Close()

	midPool, err := router.NewPool(
		[]router.BackendConfig{{Name: "mid", URL: midSrv.URL}},
		health.BreakerConfig{FailureThreshold: 1, OpenDuration: 5 * time.Second},
		0.2,
	)
	if err != nil {
		t.Fatalf("mid NewPool: %v", err)
	}
	midGW, err := New(Config{
		Pool: midPool,
		Retry: router.RetryConfig{
			MaxAttempts: 3,
			BaseBackoff: 5 * time.Millisecond,
			MaxBackoff:  10 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("mid New: %v", err)
	}
	midHTTP := httptest.NewServer(midGW)
	defer midHTTP.Close()

	resp, err := http.Post(midHTTP.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("mid stream post: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if midFail.RequestCount() != 1 {
		t.Fatalf("expected no retry after stream started, got %d attempts", midFail.RequestCount())
	}
	if strings.Contains(string(body), "[DONE]") {
		t.Fatalf("expected truncated stream")
	}
	if midPool.Backends()[0].State() != health.StateOpen {
		t.Fatalf("expected breaker to open after mid-stream disconnect")
	}
}

func TestProxyGracefulShutdownDrainsStream(t *testing.T) {
	backend := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            20 * time.Millisecond,
		InterTokenDelay: 30 * time.Millisecond,
		TokenCount:      4,
	}))
	defer backend.Close()

	gwHandler, err := New(Config{UpstreamURL: backend.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(gwHandler)
	defer srv.Close()

	respCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
		if err != nil {
			errCh <- err
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- string(b)
	}()

	time.Sleep(45 * time.Millisecond)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Config.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	select {
	case err := <-errCh:
		t.Fatalf("in-flight stream failed during shutdown: %v", err)
	case body := <-respCh:
		if !strings.Contains(body, "[DONE]") {
			t.Fatalf("in-flight stream was truncated during shutdown: %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for stream drain")
	}
}
