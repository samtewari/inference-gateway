package router

import (
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestDNSDiscoveryAndPoolEdgeCases(t *testing.T) {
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
