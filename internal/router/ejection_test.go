package router

import (
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestMaxEjectionPercentKeepsOneBackendEligible(t *testing.T) {
	pool, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
	}, health.BreakerConfig{FailureThreshold: 1, OpenDuration: 30 * time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	pool.SetMaxEjectionPercent(50)

	s1, err := pool.Pick(nil)
	if err != nil {
		t.Fatalf("Pick 1: %v", err)
	}
	s1.RecordFailure()

	s2, err := pool.Pick(nil)
	if err != nil {
		t.Fatalf("Pick 2: %v", err)
	}
	if s2.Backend.Name == s1.Backend.Name {
		t.Fatalf("expected healthy backend to be chosen over open backend")
	}
	s2.RecordFailure()

	if !pool.HasHealthy() {
		t.Fatalf("expected HasHealthy true when ejection capped at 50%%")
	}
	s3, err := pool.Pick(nil)
	if err != nil {
		t.Fatalf("expected pool to keep at least one backend eligible under ejection cap, got %v", err)
	}
	s3.ReleaseNeutral()
}

func TestFailureOpensOnlyFailingBackendCircuit(t *testing.T) {
	pool, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
	}, health.BreakerConfig{FailureThreshold: 2, OpenDuration: 10 * time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	for i := 0; i < 2; i++ {
		s, err := pool.Pick(map[string]struct{}{"b2": {}})
		if err != nil {
			t.Fatalf("Pick b1 attempt %d: %v", i, err)
		}
		s.RecordFailure()
	}
	bs := pool.Backends()
	if bs[0].State() != health.StateOpen {
		t.Fatalf("expected b1 circuit open, got %s", bs[0].State())
	}
	if bs[1].State() != health.StateClosed {
		t.Fatalf("expected b2 circuit closed, got %s", bs[1].State())
	}
}
