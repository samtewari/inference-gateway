package server

import (
	"testing"
	"time"
)

func TestSSEObserverSplitsAndTimings(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := base
	var ttft time.Duration
	var itls []time.Duration

	obs := newSSEObserver(
		base,
		func() time.Time { return now },
		func(d time.Duration) { ttft = d },
		func(d time.Duration) { itls = append(itls, d) },
	)

	now = base.Add(100 * time.Millisecond)
	obs.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hel"))
	obs.Write([]byte("lo\"}}]}\n\n"))

	now = base.Add(130 * time.Millisecond)
	obs.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"world\"}}]}\n\n"))

	now = base.Add(160 * time.Millisecond)
	obs.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\ndata: {bad"))
	obs.Flush()

	if ttft != 100*time.Millisecond {
		t.Fatalf("ttft = %v, want 100ms", ttft)
	}
	if len(itls) != 1 || itls[0] != 30*time.Millisecond {
		t.Fatalf("itls = %v, want [30ms]", itls)
	}
	if obs.Tokens() != 2 {
		t.Fatalf("tokens = %d, want 2", obs.Tokens())
	}
	tps := obs.TokensPerSecond(base.Add(200 * time.Millisecond))
	if tps != 10 {
		t.Fatalf("tps = %v, want 10", tps)
	}
	if obs.TokensPerSecond(base) != 0 {
		t.Fatalf("expected 0 tps for zero elapsed")
	}
}
