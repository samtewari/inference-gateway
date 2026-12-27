package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/testutil"
)

func TestCheckerNoGoroutineLeakOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tr := &http.Transport{}
	defer tr.CloseIdleConnections()

	checked := make(chan struct{}, 1)
	onHealthy := func() {
		select {
		case checked <- struct{}{}:
		default:
		}
	}

	runtime.GC()
	baseline := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	c := NewChecker([]Target{{URL: srv.URL, OnHealthy: onHealthy}}, 10*time.Millisecond, 50*time.Millisecond, tr)
	c.SetTargets([]Target{{URL: srv.URL, OnHealthy: onHealthy}})
	c.Start(ctx)
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatalf("checker did not probe target")
	}
	cancel()
	c.Wait()
	tr.CloseIdleConnections()
	srv.CloseClientConnections()

	testutil.WaitForGoroutines(t, baseline, 2*time.Second)
}

func TestCheckerUnreachableAndReleaseProbe(t *testing.T) {
	unhealthy := 0
	c := NewChecker([]Target{{
		URL:         "http://127.0.0.1:1",
		OnUnhealthy: func() { unhealthy++ },
	}}, 50*time.Millisecond, 50*time.Millisecond, nil)
	c.CheckOnce(context.Background())
	if unhealthy != 1 {
		t.Fatalf("expected unhealthy=1, got %d", unhealthy)
	}

	now := time.Unix(100, 0)
	cb := NewCircuitBreaker(BreakerConfig{
		FailureThreshold:  1,
		OpenDuration:      5 * time.Second,
		HalfOpenMaxProbes: 1,
		Now:               func() time.Time { return now },
	})
	cb.RecordFailure(false)
	if cb.State() != StateOpen {
		t.Fatalf("expected open state")
	}
	now = now.Add(6 * time.Second)
	allowed, isProbe := cb.Allow()
	if !allowed || !isProbe || cb.State() != StateHalfOpen {
		t.Fatalf("expected half-open probe")
	}
	cb.ReleaseProbe()
	allowed2, isProbe2 := cb.Allow()
	if !allowed2 || !isProbe2 {
		t.Fatalf("expected probe slot released")
	}
	cb.RecordFailure(true)
	if cb.State() != StateOpen {
		t.Fatalf("expected re-open after failed probe")
	}
}
