package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

func TestCheckerNoGoroutineLeakOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tr := &http.Transport{}
	defer tr.CloseIdleConnections()

	runtime.GC()
	baseline := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	c := NewChecker([]Target{{URL: srv.URL}}, 10*time.Millisecond, 50*time.Millisecond, tr)
	c.SetTargets([]Target{{URL: srv.URL}})
	c.Start(ctx)
	time.Sleep(25 * time.Millisecond)
	cancel()
	c.Wait()
	tr.CloseIdleConnections()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: baseline=%d current=%d", baseline, runtime.NumGoroutine())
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
