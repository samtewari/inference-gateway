package loadgen

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

type Topology struct {
	TargetProcess string   `json:"target_process"`
	GatewayAddr   string   `json:"gateway_addr,omitempty"`
	BackendAddrs  []string `json:"backend_addrs,omitempty"`
}

type Report struct {
	Timestamp       time.Time          `json:"timestamp"`
	TargetURL       string             `json:"target_url"`
	Topology        Topology           `json:"topology"`
	TargetRPS       float64            `json:"target_rps"`
	DurationSeconds float64            `json:"duration_seconds"`
	WarmupSeconds   float64            `json:"warmup_seconds"`
	ConcurrencyCap  int                `json:"concurrency_cap"`
	PromptTokens    int                `json:"prompt_tokens"`
	OutputTokens    int                `json:"output_tokens"`
	AchievedRPS     float64            `json:"achieved_rps"`
	TotalRequests   int                `json:"total_requests"`
	Succeeded       int                `json:"succeeded"`
	Failed          int                `json:"failed"`
	Dropped         int                `json:"dropped"`
	ErrorRate       float64            `json:"error_rate"`
	ErrorByStatus   map[string]int     `json:"error_by_status"`
	ErrorRateByStat map[string]float64 `json:"error_rate_by_status"`
	LatencyP50MS    float64            `json:"latency_p50_ms"`
	LatencyP90MS    float64            `json:"latency_p90_ms"`
	LatencyP95MS    float64            `json:"latency_p95_ms"`
	LatencyP99MS    float64            `json:"latency_p99_ms"`
	TTFTP50MS       float64            `json:"ttft_p50_ms"`
	TTFTP99MS       float64            `json:"ttft_p99_ms"`
	MeanTokensPerS  float64            `json:"mean_tokens_per_sec"`
	Machine         MachineSpecs       `json:"machine"`
}

func percentileMS(samples []time.Duration, p float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	cp := make([]time.Duration, len(samples))
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	rank := int(math.Ceil((p / 100.0) * float64(len(cp))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(cp) {
		rank = len(cp)
	}
	return float64(cp[rank-1]) / float64(time.Millisecond)
}

func WriteJSON(path string, r Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func WriteCSV(path string, r Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	header := []string{
		"timestamp",
		"target_url",
		"target_process",
		"gateway_addr",
		"backend_addrs_json",
		"target_rps",
		"duration_seconds",
		"warmup_seconds",
		"concurrency_cap",
		"prompt_tokens",
		"output_tokens",
		"achieved_rps",
		"total_requests",
		"succeeded",
		"failed",
		"dropped",
		"error_rate",
		"latency_p50_ms",
		"latency_p90_ms",
		"latency_p95_ms",
		"latency_p99_ms",
		"ttft_p50_ms",
		"ttft_p99_ms",
		"mean_tokens_per_sec",
		"error_by_status_json",
		"os",
		"arch",
		"go_version",
		"num_cpu",
		"cpu_model",
		"mem_total_kb",
		"kernel",
	}
	if err := w.Write(header); err != nil {
		return err
	}
	errJSON, err := json.Marshal(r.ErrorByStatus)
	if err != nil {
		return err
	}
	backendsJSON, err := json.Marshal(r.Topology.BackendAddrs)
	if err != nil {
		return err
	}
	row := []string{
		r.Timestamp.UTC().Format(time.RFC3339),
		r.TargetURL,
		r.Topology.TargetProcess,
		r.Topology.GatewayAddr,
		string(backendsJSON),
		strconv.FormatFloat(r.TargetRPS, 'f', 2, 64),
		strconv.FormatFloat(r.DurationSeconds, 'f', 2, 64),
		strconv.FormatFloat(r.WarmupSeconds, 'f', 2, 64),
		strconv.Itoa(r.ConcurrencyCap),
		strconv.Itoa(r.PromptTokens),
		strconv.Itoa(r.OutputTokens),
		strconv.FormatFloat(r.AchievedRPS, 'f', 2, 64),
		strconv.Itoa(r.TotalRequests),
		strconv.Itoa(r.Succeeded),
		strconv.Itoa(r.Failed),
		strconv.Itoa(r.Dropped),
		strconv.FormatFloat(r.ErrorRate, 'f', 6, 64),
		strconv.FormatFloat(r.LatencyP50MS, 'f', 3, 64),
		strconv.FormatFloat(r.LatencyP90MS, 'f', 3, 64),
		strconv.FormatFloat(r.LatencyP95MS, 'f', 3, 64),
		strconv.FormatFloat(r.LatencyP99MS, 'f', 3, 64),
		strconv.FormatFloat(r.TTFTP50MS, 'f', 3, 64),
		strconv.FormatFloat(r.TTFTP99MS, 'f', 3, 64),
		strconv.FormatFloat(r.MeanTokensPerS, 'f', 3, 64),
		string(errJSON),
		r.Machine.OS,
		r.Machine.Arch,
		r.Machine.GoVersion,
		strconv.Itoa(r.Machine.NumCPU),
		r.Machine.CPUModel,
		r.Machine.MemTotalKB,
		r.Machine.Kernel,
	}
	if err := w.Write(row); err != nil {
		return err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return fmt.Errorf("csv flush: %w", err)
	}
	return nil
}
