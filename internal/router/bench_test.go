package router

import (
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func BenchmarkPoolPickLOREWMA(b *testing.B) {
	pool, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
		{Name: "b3", URL: "http://127.0.0.1:8003"},
		{Name: "b4", URL: "http://127.0.0.1:8004"},
	}, health.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}, 0.2)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		sel, err := pool.Pick(nil)
		if err != nil {
			b.Fatal(err)
		}
		sel.RecordSuccess(10 * time.Millisecond)
	}
}

func BenchmarkPoolPickRoundRobin(b *testing.B) {
	pool, err := NewPool([]BackendConfig{
		{Name: "b1", URL: "http://127.0.0.1:8001"},
		{Name: "b2", URL: "http://127.0.0.1:8002"},
		{Name: "b3", URL: "http://127.0.0.1:8003"},
		{Name: "b4", URL: "http://127.0.0.1:8004"},
	}, health.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}, 0.2)
	if err != nil {
		b.Fatal(err)
	}
	if err := pool.SetPolicy(PolicyRoundRobin); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		sel, err := pool.Pick(nil)
		if err != nil {
			b.Fatal(err)
		}
		sel.ReleaseNeutral()
	}
}
