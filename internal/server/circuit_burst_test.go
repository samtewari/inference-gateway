package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestSingleLogicalBackendOpensCircuitBurst503(t *testing.T) {
	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if hits.Add(1) <= 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer upstream.Close()

	pool, err := router.NewPool(
		[]router.BackendConfig{{Name: "service-vip", URL: upstream.URL}},
		health.BreakerConfig{FailureThreshold: 3, OpenDuration: 500 * time.Millisecond, HalfOpenMaxProbes: 1},
		0.2,
	)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}

	gw, err := New(Config{
		Pool: pool,
		Retry: router.RetryConfig{
			MaxAttempts: 3,
			BaseBackoff: time.Millisecond,
			MaxBackoff:  2 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	srv := httptest.NewServer(gw)
	defer srv.Close()

	first, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	_, _ = io.Copy(io.Discard, first.Body)
	first.Body.Close()

	if pool.Backends()[0].State() != health.StateOpen {
		t.Fatalf("expected single service circuit to open after 3 failures, got %s", pool.Backends()[0].State())
	}

	burst503 := 0
	for i := 0; i < 10; i++ {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			burst503++
		}
	}
	if burst503 != 10 {
		t.Fatalf("expected burst of 10 HTTP 503 responses while circuit is open, got %d", burst503)
	}
	if hits.Load() != 3 {
		t.Fatalf("expected healthy backend requests to be shed while circuit open, got %d upstream hits", hits.Load())
	}
}
