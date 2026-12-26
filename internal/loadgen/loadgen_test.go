package loadgen

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
)

func TestValidationAndPoisson(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "empty url", cfg: Config{TargetRPS: 1, Duration: time.Second, ConcurrencyCap: 1}},
		{name: "zero rps", cfg: Config{TargetURL: "http://x", Duration: time.Second, ConcurrencyCap: 1}},
		{name: "zero duration", cfg: Config{TargetURL: "http://x", TargetRPS: 1, ConcurrencyCap: 1}},
		{name: "negative warmup", cfg: Config{TargetURL: "http://x", TargetRPS: 1, Duration: time.Second, Warmup: -1, ConcurrencyCap: 1}},
		{name: "zero cap", cfg: Config{TargetURL: "http://x", TargetRPS: 1, Duration: time.Second}},
		{name: "negative prompt", cfg: Config{TargetURL: "http://x", TargetRPS: 1, Duration: time.Second, ConcurrencyCap: 1, PromptTokens: -1}},
		{name: "negative output", cfg: Config{TargetURL: "http://x", TargetRPS: 1, Duration: time.Second, ConcurrencyCap: 1, OutputTokens: -1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Run(context.Background(), tc.cfg); err == nil {
				t.Fatalf("expected error")
			}
		})
	}

	rng := rand.New(rand.NewSource(7))
	var sum float64
	const n = 5000
	for i := 0; i < n; i++ {
		sum += nextPoissonInterval(10, rng).Seconds()
	}
	mean := sum / n
	if mean < 0.08 || mean > 0.12 {
		t.Fatalf("poisson mean = %v, expected ~0.1", mean)
	}
}

func TestPercentileMS(t *testing.T) {
	if got := percentileMS(nil, 50); got != 0 {
		t.Fatalf("empty percentile = %v", got)
	}
	samples := []time.Duration{
		50 * time.Millisecond,
		10 * time.Millisecond,
		30 * time.Millisecond,
		20 * time.Millisecond,
		40 * time.Millisecond,
	}
	if got := percentileMS(samples, 50); got != 30 {
		t.Fatalf("p50 = %v, want 30", got)
	}
	if got := percentileMS(samples, 99); got != 50 {
		t.Fatalf("p99 = %v, want 50", got)
	}
}

func TestRunAgainstFakeBackendAndWriteReports(t *testing.T) {
	srv := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            5 * time.Millisecond,
		InterTokenDelay: 5 * time.Millisecond,
		TokenCount:      4,
	}))
	defer srv.Close()

	report, err := Run(context.Background(), Config{
		TargetURL:      srv.URL + "/v1/chat/completions",
		TargetRPS:      20,
		Duration:       400 * time.Millisecond,
		Warmup:         100 * time.Millisecond,
		ConcurrencyCap: 16,
		PromptTokens:   8,
		OutputTokens:   4,
		Model:          "fake-model",
		Seed:           99,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.TotalRequests == 0 || report.Succeeded == 0 {
		t.Fatalf("expected successful requests: %+v", report)
	}
	if report.ErrorRate != 0 {
		t.Fatalf("unexpected errors: %+v", report)
	}
	if report.LatencyP50MS <= 0 || report.TTFTP50MS <= 0 || report.MeanTokensPerS <= 0 {
		t.Fatalf("expected positive latency and tps metrics: %+v", report)
	}
	if report.Machine.NumCPU <= 0 || report.Machine.GoVersion == "" {
		t.Fatalf("missing machine specs: %+v", report.Machine)
	}
	if summary := FormatSummary(report); !strings.Contains(summary, "achieved_rps=") {
		t.Fatalf("unexpected summary: %q", summary)
	}

	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "bench.json")
	csvPath := filepath.Join(dir, "bench.csv")
	if err := WriteJSON(jsonPath, report); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if err := WriteCSV(csvPath, report); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	var decoded Report
	rawJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read json: %v", err)
	}
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if decoded.Succeeded != report.Succeeded {
		t.Fatalf("json succeeded mismatch: %d != %d", decoded.Succeeded, report.Succeeded)
	}

	f, err := os.Open(csvPath)
	if err != nil {
		t.Fatalf("open csv: %v", err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[0]) != len(rows[1]) {
		t.Fatalf("unexpected csv rows=%d err=%v", len(rows), err)
	}
}

func TestRunConcurrencyCapAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	report, err := Run(context.Background(), Config{
		TargetURL:      srv.URL,
		TargetRPS:      100,
		Duration:       150 * time.Millisecond,
		ConcurrencyCap: 1,
		Seed:           3,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Dropped == 0 {
		t.Fatalf("expected dropped requests under concurrency cap=1, got %+v", report)
	}
	if report.ErrorByStatus["429"] == 0 {
		t.Fatalf("expected 429 errors recorded, got %+v", report.ErrorByStatus)
	}
	if report.ErrorRate != 1 {
		t.Fatalf("expected error_rate=1, got %v", report.ErrorRate)
	}
}
