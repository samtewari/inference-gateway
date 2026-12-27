package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/router"
	"github.com/samtewari/inference-gateway/internal/server"
	"github.com/samtewari/inference-gateway/internal/wire"
)

func TestE2EHTTPAndWire(t *testing.T) {
	midDie := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TokenCount:      5,
		DisconnectAfter: 2,
	}))
	defer midDie.Close()

	pool, err := router.NewPool(
		[]router.BackendConfig{{Name: "mid", URL: midDie.URL}},
		health.BreakerConfig{FailureThreshold: 10, OpenDuration: time.Second},
		0.2,
	)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	gw, err := server.New(server.Config{
		Pool:             pool,
		Metrics:          metrics.New(nil),
		ValidateRequests: true,
		Retry:            router.RetryConfig{MaxAttempts: 1, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	httpSrv := httptest.NewServer(gw)
	defer httpSrv.Close()

	resp, err := http.Post(httpSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("http post: %v", err)
	}
	httpBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(httpBody), `"upstream_error"`) {
		t.Fatalf("expected SSE error event on mid-stream death, got %q", string(httpBody))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ws := wire.NewServer(wire.ServerConfig{
		IdleTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		WriteTimeout:    2 * time.Second,
		WriteBufferSize: 16,
	}, newWireHandler(gw))
	done := make(chan error, 1)
	go func() { done <- ws.Serve(ctx, ln) }()
	defer func() {
		cancel()
		<-done
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	payload := []byte(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if err := wire.EncodeFrame(conn, wire.Frame{Type: wire.TypeRequest, Payload: payload}, wire.DefaultMaxFrameSize); err != nil {
		t.Fatalf("encode: %v", err)
	}
	var got bytesBuilder
	for {
		f, err := wire.DecodeFrame(conn, wire.DefaultMaxFrameSize)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if f.Type == wire.TypeEnd || f.Type == wire.TypeError {
			break
		}
		got.append(string(f.Payload))
	}
	if !strings.Contains(got.str(), `"upstream_error"`) {
		t.Fatalf("expected wire chunk to carry upstream_error SSE event, got %q", got.str())
	}
}

type bytesBuilder struct {
	b strings.Builder
}

func (b *bytesBuilder) append(s string) { b.b.WriteString(s) }
func (b *bytesBuilder) str() string     { return b.b.String() }

func TestE2EQueueOverflowTimeoutSlowAndDrain(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 2)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-block:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer slow.Close()

	lim, err := queue.New(queue.Config{
		MaxInFlight: 1,
		MaxDepth:    1,
		WaitTimeout: 150 * time.Millisecond,
		RetryAfter:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("queue.New: %v", err)
	}
	gw, err := server.New(server.Config{
		UpstreamURL:      slow.URL,
		Limiter:          lim,
		ValidateRequests: true,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	wctx, wcancel := context.WithCancel(context.Background())
	ws := wire.NewServer(wire.ServerConfig{IdleTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second}, newWireHandler(gw))
	wdone := make(chan error, 1)
	go func() { wdone <- ws.Serve(wctx, ln) }()

	var wg sync.WaitGroup
	firstBody := make(chan string, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"1"}]}`))
		if err != nil {
			firstBody <- ""
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		firstBody <- string(b)
	}()
	<-started

	timeoutCode := make(chan int, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"2"}]}`))
		if err != nil {
			timeoutCode <- 0
			return
		}
		resp.Body.Close()
		timeoutCode <- resp.StatusCode
	}()

	deadline := time.Now().Add(time.Second)
	for lim.Stats().QueueDepth < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	overflowResp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"3"}]}`))
	if err != nil {
		t.Fatalf("overflow post: %v", err)
	}
	overflowResp.Body.Close()
	if overflowResp.StatusCode != http.StatusTooManyRequests || overflowResp.Header.Get("Retry-After") != "2" {
		t.Fatalf("overflow = %d Retry-After=%q, want 429/2", overflowResp.StatusCode, overflowResp.Header.Get("Retry-After"))
	}

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial wire overflow: %v", err)
	}
	_ = wire.EncodeFrame(conn, wire.Frame{Type: wire.TypeRequest, Payload: []byte(`{"messages":[{"role":"user","content":"w"}]}`)}, wire.DefaultMaxFrameSize)
	wf, err := wire.DecodeFrame(conn, wire.DefaultMaxFrameSize)
	conn.Close()
	if err != nil || wf.Type != wire.TypeError || !strings.Contains(string(wf.Payload), "queue full") {
		t.Fatalf("wire overflow frame = %+v err=%v", wf, err)
	}

	if code := <-timeoutCode; code != http.StatusServiceUnavailable {
		t.Fatalf("timeout = %d, want 503", code)
	}

	gw.SetDraining(true)
	close(block)
	wcancel()
	<-wdone
	sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer scancel()
	if err := srv.Config.Shutdown(sctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	wg.Wait()
	if body := <-firstBody; !strings.Contains(body, "[DONE]") {
		t.Fatalf("expected active stream drained cleanly, got %q", body)
	}
}
