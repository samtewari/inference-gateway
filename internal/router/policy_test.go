package router

import (
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestRoundRobinPolicy(t *testing.T) {
	pool, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
		{Name: "b3", URL: "http://127.0.0.1:8003"},
	}, health.BreakerConfig{FailureThreshold: 2, OpenDuration: time.Second}, 0.2)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	if err := pool.SetPolicy("bogus"); err == nil {
		t.Fatalf("expected error for unknown policy")
	}
	if err := pool.SetPolicy(PolicyRoundRobin); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	if got := pool.Policy(); got != PolicyRoundRobin {
		t.Fatalf("Policy = %q", got)
	}
	pool.Backends()[0].RecordLatency(500 * time.Millisecond)

	order := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		sel, err := pool.Pick(nil)
		if err != nil {
			t.Fatalf("Pick %d: %v", i, err)
		}
		order = append(order, sel.Backend.Name)
		sel.ReleaseNeutral()
	}
	want := []string{"b1", "b2", "b3", "b1"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order[%d] = %q, want %q (all=%v)", i, order[i], want[i], order)
		}
	}
}
