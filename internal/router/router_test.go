package router

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestNewPoolValidation(t *testing.T) {
	if _, err := NewPool(nil, health.BreakerConfig{}, 0.2); err == nil {
		t.Fatalf("expected error for empty pool")
	}
	if _, err := NewPool([]BackendConfig{{URL: "ftp://bad"}}, health.BreakerConfig{}, 0.2); err == nil {
		t.Fatalf("expected error for invalid URL")
	}
	if _, err := NewPool([]BackendConfig{
		{Name: "a", URL: "http://127.0.0.1:1"},
		{Name: "a", URL: "http://127.0.0.1:2"},
	}, health.BreakerConfig{}, 0.2); err == nil {
		t.Fatalf("expected error for duplicate name")
	}
}

func TestLeastOutstandingAndEWMATieBreak(t *testing.T) {
	p, err := NewPool([]BackendConfig{
		{Name: "slow", URL: "http://127.0.0.1:8001"},
		{Name: "fast", URL: "http://127.0.0.1:8002"},
	}, health.BreakerConfig{FailureThreshold: 2, OpenDuration: time.Second}, 0.5)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}

	bs := p.Backends()
	bs[0].RecordLatency(200 * time.Millisecond)
	bs[0].RecordLatency(100 * time.Millisecond)
	bs[1].RecordLatency(20 * time.Millisecond)
	if got := bs[0].LatencyEWMA(); got != 150*time.Millisecond {
		t.Fatalf("slow EWMA = %v, want 150ms", got)
	}

	sel1, err := p.Pick(nil)
	if err != nil {
		t.Fatalf("Pick 1: %v", err)
	}
	if sel1.Backend.Name != "fast" {
		t.Fatalf("expected fast on tie-break, got %s", sel1.Backend.Name)
	}

	sel2, err := p.Pick(nil)
	if err != nil {
		t.Fatalf("Pick 2: %v", err)
	}
	if sel2.Backend.Name != "slow" {
		t.Fatalf("expected slow with fewer outstanding, got %s", sel2.Backend.Name)
	}

	sel1.RecordSuccess(15 * time.Millisecond)
	sel1.RecordSuccess(15 * time.Millisecond)
	sel2.ReleaseNeutral()
	if bs[0].Outstanding() != 0 || bs[1].Outstanding() != 0 {
		t.Fatalf("expected zero outstanding after release")
	}
}

func TestPickExcludesUnhealthyAndOpenBreaker(t *testing.T) {
	p, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
	}, health.BreakerConfig{FailureThreshold: 1, OpenDuration: 10 * time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	if !p.HasHealthy() {
		t.Fatalf("expected healthy pool")
	}

	sel, err := p.Pick(map[string]struct{}{"b1": {}})
	if err != nil || sel.Backend.Name != "b2" {
		t.Fatalf("expected b2 when b1 excluded, got %v %v", sel, err)
	}
	sel.RecordFailure()
	if sel.Backend.State() != health.StateOpen {
		t.Fatalf("expected b2 breaker open")
	}

	p.Backends()[0].SetActiveHealthy(false)
	if p.HasHealthy() {
		t.Fatalf("expected no healthy backends")
	}
	if _, err := p.Pick(nil); !errors.Is(err, ErrNoHealthyBackend) {
		t.Fatalf("expected ErrNoHealthyBackend, got %v", err)
	}
}

func TestBackoffDelayAndSleep(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 3,
		BaseBackoff: 10 * time.Millisecond,
		MaxBackoff:  25 * time.Millisecond,
	}
	if got := BackoffDelay(0, cfg, func() float64 { return 1.0 }); got != 10*time.Millisecond {
		t.Fatalf("attempt 0 = %v", got)
	}
	if got := BackoffDelay(1, cfg, func() float64 { return 0.5 }); got != 10*time.Millisecond {
		t.Fatalf("attempt 1 = %v", got)
	}
	if got := BackoffDelay(5, cfg, func() float64 { return 1.0 }); got != 25*time.Millisecond {
		t.Fatalf("capped attempt 5 = %v", got)
	}
	if !SleepWithContext(context.Background(), time.Millisecond) {
		t.Fatalf("expected SleepWithContext to complete")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if SleepWithContext(ctx, time.Second) {
		t.Fatalf("expected SleepWithContext to abort on cancel")
	}
}

func TestPoolPolicyDefaultsEjectionClampingAndDNSValidation(t *testing.T) {
	if _, err := NewDNSDiscovery(nil, DNSConfig{Service: "s", Port: 9000}); err == nil {
		t.Fatalf("expected error for nil pool")
	}
	pool := NewEmptyPool(health.BreakerConfig{FailureThreshold: 1, OpenDuration: time.Second}, 0)
	if _, err := NewDNSDiscovery(pool, DNSConfig{Port: 9000}); err == nil {
		t.Fatalf("expected error for empty service")
	}
	if _, err := NewDNSDiscovery(pool, DNSConfig{Service: "s", Port: 0}); err == nil {
		t.Fatalf("expected error for invalid port")
	}

	if err := pool.Reconcile([]BackendConfig{{Name: "a", URL: "http://127.0.0.1:8001"}, {Name: "a", URL: "http://127.0.0.1:8002"}}); err == nil {
		t.Fatalf("expected error for duplicate name in reconcile")
	}
	if err := pool.Reconcile([]BackendConfig{{URL: "ftp://bad"}}); err == nil {
		t.Fatalf("expected error for bad URL in reconcile")
	}

	pool.SetMaxEjectionPercent(-10)
	if got := pool.MaxEjectionPercent(); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
	pool.SetMaxEjectionPercent(150)
	if got := pool.MaxEjectionPercent(); got != 100 {
		t.Fatalf("got %d, want 100", got)
	}
	if err := pool.SetPolicy(""); err != nil || pool.Policy() != PolicyLOREWMA {
		t.Fatalf("expected default policy lor_ewma, got %q err=%v", pool.Policy(), err)
	}
}
