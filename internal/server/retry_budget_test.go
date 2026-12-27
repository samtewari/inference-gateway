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
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestRetryPicksDifferentBackendAndRespectsBudgetMetrics(t *testing.T) {
	var b1Hits, b2Hits atomic.Int64
	b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		b1Hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer b1.Close()

	b2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		b2Hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer b2.Close()

	pool, err := router.NewPool([]router.BackendConfig{
		{Name: "b1", URL: b1.URL},
		{Name: "b2", URL: b2.URL},
	}, health.BreakerConfig{FailureThreshold: 10, OpenDuration: time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}

	m := metrics.New(nil)
	zero := 0
	gw, err := New(Config{
		Pool:    pool,
		Metrics: m,
		Retry: router.RetryConfig{
			MaxAttempts:      2,
			BaseBackoff:      time.Millisecond,
			MaxBackoff:       2 * time.Millisecond,
			BudgetRatio:      0.10,
			BudgetWindow:     10 * time.Second,
			BudgetMinRetries: &zero,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
		gw.ServeHTTP(rec, req)
	}

	mRec := httptest.NewRecorder()
	gw.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := mRec.Body.String()
	if !strings.Contains(body, "inference_gateway_retries_total") {
		t.Fatalf("missing inference_gateway_retries_total metric")
	}
	if !strings.Contains(body, "inference_gateway_retry_budget_exhausted_total") {
		t.Fatalf("missing inference_gateway_retry_budget_exhausted_total metric")
	}
	if b2Hits.Load() == 0 {
		t.Fatalf("expected retry to route to second backend")
	}

	var b2OnlyFail atomic.Int64
	failAll := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		b2OnlyFail.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer failAll.Close()

	pool2, err := router.NewPool([]router.BackendConfig{
		{Name: "f1", URL: failAll.URL},
		{Name: "f2", URL: failAll.URL},
	}, health.BreakerConfig{FailureThreshold: 100, OpenDuration: time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool 2: %v", err)
	}
	m2 := metrics.New(nil)
	one := 1
	gw2, err := New(Config{
		Pool:    pool2,
		Metrics: m2,
		Retry: router.RetryConfig{
			MaxAttempts:      2,
			BaseBackoff:      time.Millisecond,
			MaxBackoff:       2 * time.Millisecond,
			BudgetRatio:      0.10,
			BudgetWindow:     10 * time.Second,
			BudgetMinRetries: &one,
		},
	})
	if err != nil {
		t.Fatalf("New 2: %v", err)
	}
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		gw2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`)))
	}
	if b2OnlyFail.Load() != 6 {
		t.Fatalf("expected 5 primary + 1 budgeted retry = 6 attempts, got %d", b2OnlyFail.Load())
	}
	m2Rec := httptest.NewRecorder()
	gw2.ServeHTTP(m2Rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	m2Body := m2Rec.Body.String()
	if !strings.Contains(m2Body, "inference_gateway_retries_total 1") {
		t.Fatalf("expected retries_total 1, got metrics:\n%s", m2Body)
	}
	if !strings.Contains(m2Body, "inference_gateway_retry_budget_exhausted_total 4") {
		t.Fatalf("expected retry_budget_exhausted_total 4, got metrics:\n%s", m2Body)
	}
}
