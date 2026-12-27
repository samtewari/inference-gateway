package router

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

type fakeResolver struct {
	mu    sync.Mutex
	addrs []string
	err   error
}

func (f *fakeResolver) LookupHost(_ context.Context, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make([]string, len(f.addrs))
	copy(out, f.addrs)
	return out, nil
}

func (f *fakeResolver) set(addrs []string, err error) {
	f.mu.Lock()
	f.addrs = addrs
	f.err = err
	f.mu.Unlock()
}

func TestDNSDiscoveryReconcileLifecycle(t *testing.T) {
	pool := NewEmptyPool(health.BreakerConfig{FailureThreshold: 2, OpenDuration: time.Second}, 0.5)
	res := &fakeResolver{addrs: []string{"10.0.0.1", "10.0.0.2", "10.0.0.1", "::1"}}

	reconcileCalls := 0
	disc, err := NewDNSDiscovery(pool, DNSConfig{
		Service:         "fakebackend",
		Port:            9000,
		RefreshInterval: 20 * time.Millisecond,
		Resolver:        res,
		OnReconcile: func(_ []*Backend) {
			reconcileCalls++
		},
	})
	if err != nil {
		t.Fatalf("NewDNSDiscovery: %v", err)
	}

	if err := disc.RefreshOnce(context.Background()); err != nil {
		t.Fatalf("initial RefreshOnce: %v", err)
	}
	bs := pool.Backends()
	if len(bs) != 2 || bs[0].Name != "10.0.0.1:9000" || bs[1].Name != "10.0.0.2:9000" {
		t.Fatalf("unexpected initial backends: %+v", bs)
	}
	if reconcileCalls != 1 {
		t.Fatalf("reconcileCalls = %d, want 1", reconcileCalls)
	}

	bs[0].RecordLatency(40 * time.Millisecond)
	sel, err := pool.Pick(map[string]struct{}{"10.0.0.2:9000": {}})
	if err != nil {
		t.Fatalf("Pick 10.0.0.1: %v", err)
	}
	if sel.Backend.Name != "10.0.0.1:9000" {
		t.Fatalf("picked %q", sel.Backend.Name)
	}

	res.set([]string{"10.0.0.2", "10.0.0.3"}, nil)
	if err := disc.RefreshOnce(context.Background()); err != nil {
		t.Fatalf("remove+add RefreshOnce: %v", err)
	}

	foundDraining := false
	foundAdded := false
	for _, b := range pool.Backends() {
		if b.Name == "10.0.0.1:9000" {
			foundDraining = b.IsDraining()
			if b.LatencyEWMA() != 40*time.Millisecond {
				t.Fatalf("expected EWMA preserved on draining backend")
			}
		}
		if b.Name == "10.0.0.3:9000" {
			foundAdded = true
		}
	}
	if !foundDraining || !foundAdded {
		t.Fatalf("foundDraining=%v foundAdded=%v", foundDraining, foundAdded)
	}

	if _, err := pool.Pick(map[string]struct{}{"10.0.0.2:9000": {}, "10.0.0.3:9000": {}}); !errors.Is(err, ErrNoHealthyBackend) {
		t.Fatalf("expected draining backend not to be picked, got %v", err)
	}

	sel.RecordSuccess(40 * time.Millisecond)
	if err := disc.RefreshOnce(context.Background()); err != nil {
		t.Fatalf("prune RefreshOnce: %v", err)
	}
	for _, b := range pool.Backends() {
		if b.Name == "10.0.0.1:9000" {
			t.Fatalf("expected drained backend to be removed")
		}
	}

	res.set(nil, nil)
	if err := disc.RefreshOnce(context.Background()); err == nil {
		t.Fatalf("expected error on empty DNS answer")
	}
	if pool.Len() != 2 {
		t.Fatalf("expected pool preserved on empty answer, got %d", pool.Len())
	}

	res.set(nil, errors.New("dns down"))
	if err := disc.RefreshOnce(context.Background()); err == nil {
		t.Fatalf("expected error on resolver failure")
	}
	if pool.Len() != 2 {
		t.Fatalf("expected pool preserved on resolver failure, got %d", pool.Len())
	}
}
