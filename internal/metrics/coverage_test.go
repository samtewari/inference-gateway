package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPhase3MetricHelpers(t *testing.T) {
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
