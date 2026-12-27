package loadgen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	TargetURL      string
	TargetRPS      float64
	Duration       time.Duration
	Warmup         time.Duration
	ConcurrencyCap int
	PromptTokens   int
	PromptText     string
	OutputTokens   int
	Model          string
	Priority       string
	RequestTimeout time.Duration
	Seed           int64
	Client         *http.Client
	Topology       Topology
}

type sample struct {
	second     int
	statusCode int
	errClass   string
	latency    time.Duration
	ttft       time.Duration
	hasTTFT    bool
	tokens     int
	dropped    bool
	delayed    bool
}

func (c Config) validate() error {
	if strings.TrimSpace(c.TargetURL) == "" {
		return errors.New("target_url must not be empty")
	}
	if c.TargetRPS <= 0 {
		return errors.New("target_rps must be positive")
	}
	if c.Duration <= 0 {
		return errors.New("duration must be positive")
	}
	if c.Warmup < 0 {
		return errors.New("warmup must be non-negative")
	}
	if c.ConcurrencyCap <= 0 {
		return errors.New("concurrency_cap must be positive")
	}
	if c.PromptTokens < 0 {
		return errors.New("prompt_tokens must be non-negative")
	}
	if c.OutputTokens < 0 {
		return errors.New("output_tokens must be non-negative")
	}
	return nil
}

func nextPoissonInterval(rps float64, rng *rand.Rand) time.Duration {
	u := rng.Float64()
	if u < 1e-12 {
		u = 1e-12
	}
	secs := -math.Log(u) / rps
	return time.Duration(secs * float64(time.Second))
}

func buildRequestBody(model, promptText string, promptTokens, outputTokens int) ([]byte, error) {
	if model == "" {
		model = "fake-model"
	}
	content := promptText
	if content == "" {
		words := make([]string, promptTokens)
		for i := range words {
			words[i] = "p"
		}
		content = strings.Join(words, " ")
	}
	payload := map[string]any{
		"model":  model,
		"stream": true,
		"messages": []map[string]string{
			{"role": "user", "content": content},
		},
	}
	if outputTokens > 0 {
		payload["max_tokens"] = outputTokens
	}
	return json.Marshal(payload)
}

func Run(ctx context.Context, cfg Config) (Report, error) {
	if err := cfg.validate(); err != nil {
		return Report{}, err
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 30 * time.Second
	}
	if cfg.Seed == 0 {
		cfg.Seed = 1
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:        cfg.ConcurrencyCap * 2,
				MaxIdleConnsPerHost: cfg.ConcurrencyCap * 2,
				MaxConnsPerHost:     cfg.ConcurrencyCap * 2,
			},
		}
	}
	body, err := buildRequestBody(cfg.Model, cfg.PromptText, cfg.PromptTokens, cfg.OutputTokens)
	if err != nil {
		return Report{}, err
	}

	rng := rand.New(rand.NewSource(cfg.Seed))
	sem := make(chan struct{}, cfg.ConcurrencyCap)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var samples []sample

	runStart := time.Now()
	measureStart := runStart.Add(cfg.Warmup)
	end := measureStart.Add(cfg.Duration)
	nextAt := runStart
	sendWindowEnd := end

	for {
		if ctx.Err() != nil {
			sendWindowEnd = time.Now()
			break
		}
		intended := nextAt
		wait := time.Until(intended)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				sendWindowEnd = time.Now()
				goto waitAll
			case <-timer.C:
			}
		}
		now := time.Now()
		if !intended.Before(end) {
			sendWindowEnd = end
			break
		}
		record := !intended.Before(measureStart)
		secIdx := int(intended.Sub(measureStart) / time.Second)
		if secIdx < 0 {
			secIdx = 0
		}
		nextAt = intended.Add(nextPoissonInterval(cfg.TargetRPS, rng))

		select {
		case sem <- struct{}{}:
			wg.Add(1)
			delayed := now.Sub(intended) > 5*time.Millisecond
			go func(record bool, sec int, intendedStart time.Time, delayed bool) {
				defer wg.Done()
				defer func() { <-sem }()
				s := sendOne(ctx, client, cfg, body, intendedStart)
				s.second = sec
				s.delayed = delayed
				if record {
					mu.Lock()
					samples = append(samples, s)
					mu.Unlock()
				}
			}(record, secIdx, intended, delayed)
		default:
			if record {
				mu.Lock()
				samples = append(samples, sample{
					second:   secIdx,
					dropped:  true,
					delayed:  true,
					errClass: "concurrency_cap",
				})
				mu.Unlock()
			}
		}
	}

waitAll:
	wg.Wait()
	sendWindow := sendWindowEnd.Sub(measureStart)
	if sendWindow < 0 {
		sendWindow = 0
	}
	return aggregate(cfg, samples, sendWindow, time.Now()), nil
}

func sendOne(ctx context.Context, client *http.Client, cfg Config, body []byte, intendedStart time.Time) sample {
	reqCtx, cancel := context.WithTimeout(ctx, cfg.RequestTimeout)
	defer cancel()

	start := intendedStart
	if start.IsZero() {
		start = time.Now()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.TargetURL, bytes.NewReader(body))
	if err != nil {
		return sample{errClass: "request_build", latency: time.Since(start)}
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Priority != "" {
		req.Header.Set("X-Priority", cfg.Priority)
	}

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return sample{errClass: "timeout", latency: time.Since(start)}
		}
		return sample{errClass: "transport_error", latency: time.Since(start)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return sample{statusCode: resp.StatusCode, latency: time.Since(start)}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	var hasTTFT bool
	var ttft time.Duration
	tokens := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		if hasDeltaContent(payload) {
			if !hasTTFT {
				hasTTFT = true
				ttft = time.Since(start)
			}
			tokens++
		}
	}
	if err := scanner.Err(); err != nil {
		return sample{
			statusCode: resp.StatusCode,
			errClass:   "stream_error",
			latency:    time.Since(start),
			ttft:       ttft,
			hasTTFT:    hasTTFT,
			tokens:     tokens,
		}
	}
	return sample{
		statusCode: resp.StatusCode,
		latency:    time.Since(start),
		ttft:       ttft,
		hasTTFT:    hasTTFT,
		tokens:     tokens,
	}
}

func hasDeltaContent(payload string) bool {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return false
	}
	for _, c := range chunk.Choices {
		if c.Delta.Content != "" {
			return true
		}
	}
	return false
}

func aggregate(cfg Config, samples []sample, sendWindow time.Duration, ts time.Time) Report {
	windowSecs := sendWindow.Seconds()
	if windowSecs <= 0 {
		windowSecs = cfg.Duration.Seconds()
	}
	r := Report{
		SchemaVersion:     2,
		Seed:              cfg.Seed,
		Timestamp:         ts.UTC(),
		TargetURL:         cfg.TargetURL,
		Topology:          cfg.Topology,
		TargetRPS:         cfg.TargetRPS,
		DurationSeconds:   cfg.Duration.Seconds(),
		SendWindowSeconds: windowSecs,
		WarmupSeconds:     cfg.Warmup.Seconds(),
		ConcurrencyCap:    cfg.ConcurrencyCap,
		PromptTokens:      cfg.PromptTokens,
		OutputTokens:      cfg.OutputTokens,
		TotalRequests:     len(samples),
		ErrorByStatus:     make(map[string]int),
		ErrorRateByStat:   make(map[string]float64),
		Machine:           CollectMachineSpecs(),
	}

	var latencies []time.Duration
	var failedLatencies []time.Duration
	var ttfts []time.Duration
	var tpsSum float64
	var tpsCount int
	maxSec := -1
	secSent := make(map[int]int)
	secOK := make(map[int]int)
	secErrs := make(map[int]map[string]int)
	secLats := make(map[int][]time.Duration)

	for _, s := range samples {
		if s.second > maxSec {
			maxSec = s.second
		}
		secSent[s.second]++
		if s.delayed {
			r.DelayedByCap++
		}
		if s.dropped {
			r.Dropped++
			r.Failed++
			r.ErrorByStatus[s.errClass]++
			if secErrs[s.second] == nil {
				secErrs[s.second] = make(map[string]int)
			}
			secErrs[s.second][s.errClass]++
			continue
		}
		if s.errClass != "" {
			r.Failed++
			r.ErrorByStatus[s.errClass]++
			if s.latency > 0 {
				failedLatencies = append(failedLatencies, s.latency)
			}
			if secErrs[s.second] == nil {
				secErrs[s.second] = make(map[string]int)
			}
			secErrs[s.second][s.errClass]++
			continue
		}
		if s.statusCode != http.StatusOK {
			r.Failed++
			key := strconv.Itoa(s.statusCode)
			r.ErrorByStatus[key]++
			if s.latency > 0 {
				failedLatencies = append(failedLatencies, s.latency)
			}
			if secErrs[s.second] == nil {
				secErrs[s.second] = make(map[string]int)
			}
			secErrs[s.second][key]++
			continue
		}
		r.Succeeded++
		r.TotalContentChunks += s.tokens
		secOK[s.second]++
		latencies = append(latencies, s.latency)
		secLats[s.second] = append(secLats[s.second], s.latency)
		if s.hasTTFT {
			ttfts = append(ttfts, s.ttft)
		}
		if s.tokens > 0 && s.latency > 0 {
			tpsSum += float64(s.tokens) / s.latency.Seconds()
			tpsCount++
		}
	}

	if r.SendWindowSeconds > 0 {
		r.AchievedRPS = float64(r.Succeeded) / r.SendWindowSeconds
	}
	if r.TotalRequests > 0 {
		r.ErrorRate = float64(r.Failed) / float64(r.TotalRequests)
		for k, v := range r.ErrorByStatus {
			r.ErrorRateByStat[k] = float64(v) / float64(r.TotalRequests)
		}
	}
	r.LatencyP50MS = percentileMS(latencies, 50)
	r.LatencyP90MS = percentileMS(latencies, 90)
	r.LatencyP95MS = percentileMS(latencies, 95)
	r.LatencyP99MS = percentileMS(latencies, 99)
	r.FailedLatencyP50MS = percentileMS(failedLatencies, 50)
	r.FailedLatencyP90MS = percentileMS(failedLatencies, 90)
	r.FailedLatencyP95MS = percentileMS(failedLatencies, 95)
	r.FailedLatencyP99MS = percentileMS(failedLatencies, 99)
	r.TTFTP50MS = percentileMS(ttfts, 50)
	r.TTFTP99MS = percentileMS(ttfts, 99)
	if tpsCount > 0 {
		r.MeanTokensPerS = tpsSum / float64(tpsCount)
	}
	if maxSec >= 0 {
		r.TimeSeries = make([]SecondBucket, 0, maxSec+1)
		for sec := 0; sec <= maxSec; sec++ {
			errs := secErrs[sec]
			if errs == nil {
				errs = make(map[string]int)
			}
			r.TimeSeries = append(r.TimeSeries, SecondBucket{
				Second:         sec,
				Sent:           secSent[sec],
				OK:             secOK[sec],
				ErrorsByStatus: errs,
				P50MS:          percentileMS(secLats[sec], 50),
				P99MS:          percentileMS(secLats[sec], 99),
			})
		}
	}
	return r
}

func FormatSummary(r Report) string {
	return fmt.Sprintf(
		"total=%d ok=%d failed=%d dropped=%d achieved_rps=%.2f err_rate=%.4f p50=%.2fms p90=%.2fms p95=%.2fms p99=%.2fms ttft_p50=%.2fms ttft_p99=%.2fms mean_tps=%.2f",
		r.TotalRequests,
		r.Succeeded,
		r.Failed,
		r.Dropped,
		r.AchievedRPS,
		r.ErrorRate,
		r.LatencyP50MS,
		r.LatencyP90MS,
		r.LatencyP95MS,
		r.LatencyP99MS,
		r.TTFTP50MS,
		r.TTFTP99MS,
		r.MeanTokensPerS,
	)
}
