package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/metrics"
	"github.com/samtewari/inference-gateway/internal/queue"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestHealthzReadyzMetricsAndStructuredLogs(t *testing.T) {
	fb := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            10 * time.Millisecond,
		InterTokenDelay: 10 * time.Millisecond,
		TokenCount:      3,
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
	lim, err := queue.New(queue.Config{
		MaxInFlight: 4,
		MaxDepth:    4,
		WaitTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("queue.New: %v", err)
	}
	m := metrics.New(nil)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	gw, err := New(Config{
		Pool:                  pool,
		Limiter:               lim,
		Metrics:               m,
		Logger:                logger,
		RequireHealthyBackend: true,
		Retry:                 router.RetryConfig{MaxAttempts: 1, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	hz := httptest.NewRecorder()
	gw.ServeHTTP(hz, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hz.Code != http.StatusOK {
		t.Fatalf("/healthz = %d", hz.Code)
	}

	rz := httptest.NewRecorder()
	gw.ServeHTTP(rz, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rz.Code != http.StatusOK {
		t.Fatalf("/readyz = %d", rz.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("X-Request-ID", "obs-req-1")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status = %d", rec.Code)
	}

	pool.Backends()[0].SetActiveHealthy(false)
	rzDown := httptest.NewRecorder()
	gw.ServeHTTP(rzDown, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rzDown.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz when unhealthy = %d, want 503", rzDown.Code)
	}

	failRec := httptest.NewRecorder()
	gw.ServeHTTP(failRec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)))
	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no healthy status = %d", failRec.Code)
	}

	mr := httptest.NewRecorder()
	gw.ServeHTTP(mr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	bodyBytes, _ := io.ReadAll(mr.Body)
	body := string(bodyBytes)
	for _, want := range []string{
		"inference_gateway_queue_wait_seconds_count 2",
		"inference_gateway_ttft_seconds_count 1",
		"inference_gateway_inter_token_seconds_count 2",
		"inference_gateway_request_duration_seconds_count 2",
		"inference_gateway_tokens_per_second_count 1",
		`inference_gateway_upstream_errors_total{class="no_healthy"} 1`,
		`inference_gateway_circuit_state{backend="b1"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in /metrics", want)
		}
	}

	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected structured log lines, got %q", logBuf.String())
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid json log line %q: %v", line, err)
		}
		if id, ok := entry["request_id"].(string); !ok || id == "" {
			t.Fatalf("missing request_id in log line: %s", line)
		}
	}
}
