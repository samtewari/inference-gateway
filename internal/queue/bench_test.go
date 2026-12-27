package queue

import (
	"context"
	"testing"
	"time"
)

func BenchmarkLimiterAcquireRelease(b *testing.B) {
	lim, err := New(Config{
		MaxInFlight: 64,
		MaxDepth:    256,
		WaitTimeout: time.Second,
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rel, err := lim.Acquire(ctx, i%4)
		if err != nil {
			b.Fatal(err)
		}
		rel()
	}
}
