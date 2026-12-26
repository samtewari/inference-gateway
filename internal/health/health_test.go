package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCircuitBreakerStateTransitions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cb := NewCircuitBreaker(BreakerConfig{
		FailureThreshold:  2,
		OpenDuration:      5 * time.Second,
		HalfOpenMaxProbes: 1,
		Now:               func() time.Time { return now },
	})

	if cb.State() != StateClosed || cb.State().String() != "closed" {
		t.Fatalf("initial state = %v", cb.State())
	}
	if !cb.CanAllow() {
		t.Fatalf("expected CanAllow in closed")
	}

	ok, probe := cb.Allow()
	if !ok || probe {
		t.Fatalf("Allow closed = (%v, %v)", ok, probe)
	}
	cb.RecordFailure(false)
	if cb.State() != StateClosed {
		t.Fatalf("expected still closed after 1 failure, got %v", cb.State())
	}
	cb.RecordSuccess(false)
	cb.RecordFailure(false)
	if cb.State() != StateClosed {
		t.Fatalf("expected reset after success, got %v", cb.State())
	}
	cb.RecordFailure(false)
	if cb.State() != StateOpen || cb.State().String() != "open" {
		t.Fatalf("expected open, got %v", cb.State())
	}
	if cb.CanAllow() {
		t.Fatalf("expected disallowed in open")
	}
	if ok, _ := cb.Allow(); ok {
		t.Fatalf("expected Allow=false in open")
	}

	now = now.Add(5 * time.Second)
	if !cb.CanAllow() {
		t.Fatalf("expected CanAllow after open duration")
	}
	ok, probe = cb.Allow()
	if !ok || !probe || cb.State() != StateHalfOpen || cb.State().String() != "half_open" {
		t.Fatalf("expected half_open probe, got ok=%v probe=%v state=%v", ok, probe, cb.State())
	}
	if cb.CanAllow() {
		t.Fatalf("expected probe limit enforced")
	}
	if ok, _ := cb.Allow(); ok {
		t.Fatalf("expected second probe rejected")
	}

	cb.RecordFailure(true)
	if cb.State() != StateOpen {
		t.Fatalf("expected reopen on probe failure, got %v", cb.State())
	}

	now = now.Add(5 * time.Second)
	ok, probe = cb.Allow()
	if !ok || !probe {
		t.Fatalf("expected half_open probe again")
	}
	cb.ReleaseProbe()
	if !cb.CanAllow() {
		t.Fatalf("expected probe slot released")
	}
	ok, probe = cb.Allow()
	if !ok || !probe {
		t.Fatalf("expected probe after release")
	}
	cb.RecordSuccess(true)
	if cb.State() != StateClosed {
		t.Fatalf("expected closed after probe success, got %v", cb.State())
	}
}

func TestCheckerActiveProbes(t *testing.T) {
	var code atomic.Int32
	code.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(code.Load()))
	}))
	defer srv.Close()

	var healthy atomic.Int32
	var unhealthy atomic.Int32
	checker := NewChecker([]Target{
		{
			URL:         srv.URL,
			OnHealthy:   func() { healthy.Add(1) },
			OnUnhealthy: func() { unhealthy.Add(1) },
		},
	}, 20*time.Millisecond, 500*time.Millisecond, nil)

	ctx, cancel := context.WithCancel(context.Background())
	checker.Start(ctx)

	deadline := time.Now().Add(time.Second)
	for healthy.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if healthy.Load() == 0 {
		cancel()
		checker.Wait()
		t.Fatalf("expected healthy callback")
	}

	code.Store(http.StatusServiceUnavailable)
	deadline = time.Now().Add(time.Second)
	for unhealthy.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	checker.Wait()

	if unhealthy.Load() == 0 {
		t.Fatalf("expected unhealthy callback")
	}
}
