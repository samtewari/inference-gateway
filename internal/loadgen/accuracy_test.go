package loadgen

import (
	"context"
	"encoding/csv"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAggregateAccuracyAndTimeSeries(t *testing.T) {
	cfg := Config{
		TargetURL:      "http://example/v1/chat/completions",
		TargetRPS:      10,
		Duration:       10 * time.Second,
		Warmup:         2 * time.Second,
		ConcurrencyCap: 4,
		Seed:           42,
	}
	samples := []sample{
		{second: 0, statusCode: http.StatusOK, latency: 100 * time.Millisecond, hasTTFT: true, ttft: 20 * time.Millisecond, tokens: 5},
		{second: 0, statusCode: http.StatusServiceUnavailable, latency: 10 * time.Millisecond},
		{second: 1, statusCode: http.StatusOK, latency: 200 * time.Millisecond, hasTTFT: true, ttft: 30 * time.Millisecond, tokens: 5},
		{second: 1, statusCode: http.StatusBadGateway, latency: 50 * time.Millisecond},
		{second: 1, dropped: true, delayed: true, errClass: "concurrency_cap"},
	}

	r := aggregate(cfg, samples, 2*time.Second, time.Unix(1000, 0))
	if r.SchemaVersion != 2 {
		t.Fatalf("schema_version = %d, want 2", r.SchemaVersion)
	}
	if r.Seed != 42 {
		t.Fatalf("seed = %d, want 42", r.Seed)
	}
	if r.SendWindowSeconds != 2 {
		t.Fatalf("send_window_seconds = %v, want 2", r.SendWindowSeconds)
	}
	if r.AchievedRPS != 1.0 {
		t.Fatalf("achieved_rps = %v, want 1.0 over 2s send window", r.AchievedRPS)
	}
	if r.LatencyP50MS != 100 || r.LatencyP99MS != 200 {
		t.Fatalf("ok latency p50/p99 = %v/%v, want 100/200", r.LatencyP50MS, r.LatencyP99MS)
	}
	if r.FailedLatencyP50MS != 10 || r.FailedLatencyP99MS != 50 {
		t.Fatalf("failed latency p50/p99 = %v/%v, want 10/50", r.FailedLatencyP50MS, r.FailedLatencyP99MS)
	}
	if r.DelayedByCap != 1 {
		t.Fatalf("delayed_by_cap = %d, want 1", r.DelayedByCap)
	}
	if len(r.TimeSeries) != 2 {
		t.Fatalf("time_series len = %d, want 2", len(r.TimeSeries))
	}
	if r.TimeSeries[0].Sent != 2 || r.TimeSeries[0].OK != 1 || r.TimeSeries[0].ErrorsByStatus["503"] != 1 {
		t.Fatalf("unexpected bucket 0: %+v", r.TimeSeries[0])
	}
	if r.TimeSeries[1].Sent != 3 || r.TimeSeries[1].OK != 1 || r.TimeSeries[1].ErrorsByStatus["502"] != 1 || r.TimeSeries[1].ErrorsByStatus["concurrency_cap"] != 1 {
		t.Fatalf("unexpected bucket 1: %+v", r.TimeSeries[1])
	}

	tsPath := filepath.Join(t.TempDir(), "ts.csv")
	if err := WriteTimeSeriesCSV(tsPath, r); err != nil {
		t.Fatalf("WriteTimeSeriesCSV: %v", err)
	}
	f, err := os.Open(tsPath)
	if err != nil {
		t.Fatalf("open ts csv: %v", err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("unexpected ts rows=%d err=%v", len(rows), err)
	}
	if rows[0][0] != "second" || rows[0][1] != "sent" || rows[0][2] != "ok" {
		t.Fatalf("unexpected ts header: %v", rows[0])
	}
}

func TestHostLabelOverridesHostname(t *testing.T) {
	t.Setenv("HOST_LABEL", "bench-host-a")
	specs := CollectMachineSpecs()
	if specs.HostLabel != "bench-host-a" || specs.Hostname != "" {
		t.Fatalf("unexpected specs: %+v", specs)
	}
}

func TestIntendedSendTimeIncludesSchedulingLag(t *testing.T) {
	past := time.Now().Add(-50 * time.Millisecond)
	s := sendOne(context.Background(), http.DefaultClient, Config{
		TargetURL:      "http://127.0.0.1:1",
		RequestTimeout: 200 * time.Millisecond,
	}, []byte(`{}`), past)
	if s.latency < 50*time.Millisecond {
		t.Fatalf("expected latency measured from intended send time >= 50ms, got %v", s.latency)
	}
}
