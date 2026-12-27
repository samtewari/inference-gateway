package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/samtewari/inference-gateway/internal/loadgen"
)

func main() {
	target := flag.String("url", "http://127.0.0.1:8080/v1/chat/completions", "target chat completions URL")
	rps := flag.Float64("rps", 10, "target requests per second")
	duration := flag.Duration("duration", 10*time.Second, "measurement duration")
	warmup := flag.Duration("warmup", 2*time.Second, "warmup duration")
	concurrency := flag.Int("concurrency", 64, "maximum concurrent in-flight requests")
	promptTokens := flag.Int("prompt-tokens", 32, "synthetic prompt length in words")
	promptFile := flag.String("prompt-file", "", "optional path to a file containing the prompt text")
	outputTokens := flag.Int("output-tokens", 16, "requested max_tokens")
	maxTokens := flag.Int("max-tokens", 0, "alias for -output-tokens when > 0")
	model := flag.String("model", "fake-model", "model name")
	priority := flag.String("priority", "", "optional X-Priority header value")
	timeout := flag.Duration("timeout", 30*time.Second, "per-request timeout")
	seed := flag.Int64("seed", 1, "RNG seed")
	outDir := flag.String("out-dir", "docs/benchmarks", "directory for JSON and CSV output")
	name := flag.String("name", "", "output file base name (defaults to loadgen-<timestamp>)")
	targetProcess := flag.String("target-process", "gateway", "process targeted by loadgen (gateway or backend)")
	gatewayAddr := flag.String("gateway-addr", "", "gateway listen address and port")
	backendAddrs := flag.String("backend-addrs", "", "comma-separated backend addresses and ports")
	configHash := flag.String("config-hash", "", "optional sha256 hash of active gateway config")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var backends []string
	for _, raw := range strings.Split(*backendAddrs, ",") {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			backends = append(backends, trimmed)
		}
	}

	var promptText string
	if *promptFile != "" {
		rawPrompt, err := os.ReadFile(*promptFile)
		if err != nil {
			log.Fatalf("read prompt-file: %v", err)
		}
		promptText = string(rawPrompt)
	}
	effectiveOutputTokens := *outputTokens
	if *maxTokens > 0 {
		effectiveOutputTokens = *maxTokens
	}

	report, err := loadgen.Run(ctx, loadgen.Config{
		TargetURL:      *target,
		TargetRPS:      *rps,
		Duration:       *duration,
		Warmup:         *warmup,
		ConcurrencyCap: *concurrency,
		PromptTokens:   *promptTokens,
		PromptText:     promptText,
		OutputTokens:   effectiveOutputTokens,
		Model:          *model,
		Priority:       *priority,
		RequestTimeout: *timeout,
		Seed:           *seed,
		Topology: loadgen.Topology{
			TargetProcess: *targetProcess,
			GatewayAddr:   *gatewayAddr,
			BackendAddrs:  backends,
			ConfigHash:    *configHash,
		},
	})
	if err != nil {
		log.Fatalf("loadgen: %v", err)
	}

	base := *name
	if base == "" {
		base = "loadgen-" + report.Timestamp.UTC().Format("20060102T150405Z")
	}
	jsonPath := filepath.Join(*outDir, base+".json")
	csvPath := filepath.Join(*outDir, base+".csv")
	tsPath := filepath.Join(*outDir, base+"-timeseries.csv")
	if err := loadgen.WriteJSON(jsonPath, report); err != nil {
		log.Fatalf("write json: %v", err)
	}
	if err := loadgen.WriteCSV(csvPath, report); err != nil {
		log.Fatalf("write csv: %v", err)
	}
	if err := loadgen.WriteTimeSeriesCSV(tsPath, report); err != nil {
		log.Fatalf("write timeseries csv: %v", err)
	}
	fmt.Println(loadgen.FormatSummary(report))
	fmt.Printf("json=%s csv=%s timeseries=%s\n", jsonPath, csvPath, tsPath)
}
