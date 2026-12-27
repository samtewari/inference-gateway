package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestTwoBackendsKillOneMidLoadNever503(t *testing.T) {
	b1 := httptest.NewServer(fakebackend.New(fakebackend.Config{TokenCount: 2}))
	b2 := httptest.NewServer(fakebackend.New(fakebackend.Config{TokenCount: 2}))
	defer b2.Close()

	pool, err := router.NewPool([]router.BackendConfig{
		{Name: "b1", URL: b1.URL},
		{Name: "b2", URL: b2.URL},
	}, health.BreakerConfig{FailureThreshold: 2, OpenDuration: 5 * time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	pool.SetMaxEjectionPercent(50)

	minRetries := 10
	gw, err := New(Config{
		Pool: pool,
		Retry: router.RetryConfig{
			MaxAttempts:      2,
			BaseBackoff:      time.Millisecond,
			MaxBackoff:       2 * time.Millisecond,
			BudgetRatio:      0.5,
			BudgetWindow:     10 * time.Second,
			BudgetMinRetries: &minRetries,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	b1.Close()

	count503 := 0
	failuresAfterWarm := 0
	for i := 0; i < 30; i++ {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			count503++
		}
		if i >= 5 && resp.StatusCode != http.StatusOK {
			failuresAfterWarm++
		}
	}
	if count503 != 0 {
		t.Fatalf("expected 0 HTTP 503 responses while one backend is healthy, got %d", count503)
	}
	if failuresAfterWarm != 0 {
		t.Fatalf("expected 0 failures after initial ejection, got %d", failuresAfterWarm)
	}
	if pool.Backends()[0].State() != health.StateOpen {
		t.Fatalf("expected killed backend b1 circuit open, got %s", pool.Backends()[0].State())
	}
	if pool.Backends()[1].State() != health.StateClosed {
		t.Fatalf("expected healthy backend b2 circuit closed, got %s", pool.Backends()[1].State())
	}
}
