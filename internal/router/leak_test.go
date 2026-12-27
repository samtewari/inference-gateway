package router

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

func TestDNSDiscoveryNoGoroutineLeakOnCancel(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	pool := NewEmptyPool(health.BreakerConfig{FailureThreshold: 2, OpenDuration: time.Second}, 0.2)
	res := &fakeResolver{addrs: []string{"10.0.0.1"}}
	disc, err := NewDNSDiscovery(pool, DNSConfig{
		Service:         "svc",
		Port:            9000,
		RefreshInterval: 10 * time.Millisecond,
		Resolver:        res,
	})
	if err != nil {
		t.Fatalf("NewDNSDiscovery: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	disc.Start(ctx)
	time.Sleep(25 * time.Millisecond)
	cancel()
	disc.Wait()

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
