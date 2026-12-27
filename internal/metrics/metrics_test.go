package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestMetricsRecordingAndScrape(t *testing.T) {
	m := New(nil)
	m.QueueDepth.Set(3)
	m.InFlight.Set(2)
	m.ObserveQueueWait(50 * time.Millisecond)
	m.ObserveTTFT(100 * time.Millisecond)
	m.ObserveInterToken(20 * time.Millisecond)
	m.ObserveRequestDuration(500 * time.Millisecond)
	m.ObserveTokensPerSecond(42.5)
	m.IncUpstreamError("timeout")
	m.SetCircuitState("b1", health.StateClosed)
	m.SetCircuitState("b2", health.StateHalfOpen)
	m.SetCircuitState("b3", health.StateOpen)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	bodyBytes, _ := io.ReadAll(rec.Body)
	body := string(bodyBytes)

	expected := []string{
		"inference_gateway_queue_depth 3",
		"inference_gateway_in_flight 2",
		"inference_gateway_queue_wait_seconds_count 1",
		"inference_gateway_ttft_seconds_count 1",
		"inference_gateway_inter_token_seconds_count 1",
		"inference_gateway_request_duration_seconds_count 1",
		"inference_gateway_tokens_per_second_count 1",
		`inference_gateway_upstream_errors_total{class="timeout"} 1`,
		`inference_gateway_circuit_state{backend="b1"} 0`,
		`inference_gateway_circuit_state{backend="b2"} 1`,
		`inference_gateway_circuit_state{backend="b3"} 2`,
	}
	for _, want := range expected {
		if !strings.Contains(body, want) {
			t.Fatalf("missing metric line %q in:\n%s", want, body)
		}
	}
	if m.Registry() == nil {
		t.Fatalf("Registry() returned nil")
	}
}

func TestRetryBackendEjectionAndQueueRejectionMetrics(t *testing.T) {
	m := New(nil)
	m.IncRetry()
	m.IncRetryBudgetExhausted()
	m.SetBackendInFlight("b1", 3)
	m.ObserveBackendRequest("b1", http.StatusOK, 25*time.Millisecond)
	m.IncEjection("b1")
	m.IncQueueRejection("queue_full")

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		"inference_gateway_retries_total 1",
		"inference_gateway_retry_budget_exhausted_total 1",
		`inference_gateway_backend_in_flight{backend="b1"} 3`,
		`inference_gateway_backend_requests_total{backend="b1",status="200"} 1`,
		`inference_gateway_backend_latency_seconds_count{backend="b1"} 1`,
		`inference_gateway_ejections_total{backend="b1"} 1`,
		`inference_gateway_queue_rejections_total{reason="queue_full"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in /metrics", want)
		}
	}
}
