package server

import (
	"testing"
	"time"
)

func BenchmarkSSEObserver(b *testing.B) {
	chunk := []byte("data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tok\"}}]}\n\n")
	start := time.Now()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		obs := newSSEObserver(start, func() time.Time { return start }, nil, nil)
		obs.Write(chunk)
		obs.Write(chunk)
		obs.Flush()
	}
}
