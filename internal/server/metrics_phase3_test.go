package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestPhase3MetricsAndStructuredLogFields(t *testing.T) {
	fb := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            5 * time.Millisecond,
		InterTokenDelay: 5 * time.Millisecond,
		TokenCount:      2,
	}))
	defer fb.Close()

	pool, err := router.NewPool(
		[]router.BackendConfig{{Name: "b1", URL: fb.URL}},
		health.BreakerConfig{FailureThreshold: 1, OpenDuration: 5 * time.Second},
		0.2,
	)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	m := metrics.New(nil)
	var logBuf bytes.Buffer
	gw, err := New(Config{
		Pool:    pool,
		Metrics: m,
		Logger:  slog.New(slog.NewJSONHandler(&logBuf, nil)),
		Retry:   router.RetryConfig{MaxAttempts: 1, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}

	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &entry); err != nil {
		t.Fatalf("unmarshal log: %v", err)
	}
	for _, field := range []string{"request_id", "backend", "attempt", "status", "ttft_ms"} {
		if _, ok := entry[field]; !ok {
			t.Fatalf("missing log field %q in %s", field, logBuf.String())
		}
	}

	mr := httptest.NewRecorder()
	gw.ServeHTTP(mr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := mr.Body.String()
	for _, want := range []string{
		`inference_gateway_backend_in_flight{backend="b1"} 0`,
		`inference_gateway_backend_requests_total{backend="b1",status="200"} 1`,
		`inference_gateway_backend_latency_seconds_count{backend="b1"} 1`,
		`inference_gateway_build_info{`,
		`go_goroutines`,
		`process_cpu_seconds_total`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in /metrics", want)
		}
	}
}
