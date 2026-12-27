package router

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/testutil"
)

func TestDNSDiscoveryNoGoroutineLeakOnCancel(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	reconciled := make(chan struct{}, 1)
	pool := NewEmptyPool(health.BreakerConfig{FailureThreshold: 2, OpenDuration: time.Second}, 0.2)
	res := &fakeResolver{addrs: []string{"10.0.0.1"}}
	disc, err := NewDNSDiscovery(pool, DNSConfig{
		Service:         "svc",
		Port:            9000,
		RefreshInterval: 10 * time.Millisecond,
		Resolver:        res,
		OnReconcile: func(_ []*Backend) {
			select {
			case reconciled <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDiscovery: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	disc.Start(ctx)
	select {
	case <-reconciled:
	case <-time.After(time.Second):
		t.Fatalf("dns discovery did not reconcile")
	}
	cancel()
	disc.Wait()

	testutil.WaitForGoroutines(t, baseline, 2*time.Second)
}
