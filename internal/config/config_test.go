package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := strings.Join([]string{
		"# gateway config",
		"listen_addr: \"127.0.0.1:9090\"",
		"upstream_url: 'http://localhost:8000' # inline comment",
		"max_request_body_bytes: 2048",
		"request_timeout: 30s",
		"shutdown_timeout: 5s",
		"request_id_header: X-Trace-ID",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9090" {
		t.Fatalf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.UpstreamURL != "http://localhost:8000" {
		t.Fatalf("UpstreamURL = %q", cfg.UpstreamURL)
	}
	if cfg.MaxRequestBodyBytes != 2048 {
		t.Fatalf("MaxRequestBodyBytes = %d", cfg.MaxRequestBodyBytes)
	}
	if cfg.RequestTimeout != 30*time.Second {
		t.Fatalf("RequestTimeout = %v", cfg.RequestTimeout)
	}
	if cfg.ShutdownTimeout != 5*time.Second {
		t.Fatalf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
	if cfg.RequestIDHeader != "X-Trace-ID" {
		t.Fatalf("RequestIDHeader = %q", cfg.RequestIDHeader)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("upstream_url: http://localhost:8000\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("GATEWAY_LISTEN_ADDR", ":7070")
	t.Setenv("GATEWAY_UPSTREAM_URL", "https://example.com:8443")
	t.Setenv("GATEWAY_MAX_REQUEST_BODY_BYTES", "4096")
	t.Setenv("GATEWAY_REQUEST_TIMEOUT", "10s")
	t.Setenv("GATEWAY_SHUTDOWN_TIMEOUT", "3s")
	t.Setenv("GATEWAY_REQUEST_ID_HEADER", "X-Custom-ID")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.ListenAddr != ":7070" || cfg.UpstreamURL != "https://example.com:8443" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.MaxRequestBodyBytes != 4096 || cfg.RequestTimeout != 10*time.Second || cfg.ShutdownTimeout != 3*time.Second {
		t.Fatalf("unexpected numeric overrides: %+v", cfg)
	}
	if cfg.RequestIDHeader != "X-Custom-ID" {
		t.Fatalf("RequestIDHeader = %q", cfg.RequestIDHeader)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		env  map[string]string
	}{
		{name: "missing upstream", yaml: "listen_addr: :8080\n"},
		{name: "invalid scheme", yaml: "upstream_url: ftp://localhost:8000\n"},
		{name: "unknown field", yaml: "upstream_url: http://localhost:8000\nfoo: bar\n"},
		{name: "bad body limit", yaml: "upstream_url: http://localhost:8000\nmax_request_body_bytes: 0\n"},
		{name: "bad duration", yaml: "upstream_url: http://localhost:8000\nrequest_timeout: nope\n"},
		{name: "bad int", yaml: "upstream_url: http://localhost:8000\nmax_request_body_bytes: abc\n"},
		{name: "empty listen addr", yaml: "listen_addr: \"\"\nupstream_url: http://localhost:8000\n"},
		{name: "empty header", yaml: "request_id_header: \"\"\nupstream_url: http://localhost:8000\n"},
		{name: "tab indent", yaml: "\tupstream_url: http://localhost:8000\n"},
		{name: "missing colon", yaml: "upstream_url\n"},
		{name: "top level seq", yaml: "- a\n"},
		{name: "bad env int", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_MAX_REQUEST_BODY_BYTES": "x"}},
		{name: "bad env timeout", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_REQUEST_TIMEOUT": "x"}},
		{name: "bad env shutdown", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_SHUTDOWN_TIMEOUT": "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("expected error, got nil")
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatalf("expected error for missing file")
	}
}

func TestLoadQueueConfigAndOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := strings.Join([]string{
		"upstream_url: http://localhost:8000",
		"queue:",
		"  max_in_flight: 12",
		"  max_depth: 24",
		"  wait_timeout: 2s",
		"  retry_after: 3s",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Queue.MaxInFlight != 12 || cfg.Queue.MaxDepth != 24 || cfg.Queue.WaitTimeout != 2*time.Second || cfg.Queue.RetryAfter != 3*time.Second {
		t.Fatalf("unexpected queue config: %+v", cfg.Queue)
	}
	t.Setenv("GATEWAY_QUEUE_MAX_IN_FLIGHT", "32")
	t.Setenv("GATEWAY_QUEUE_MAX_DEPTH", "0")
	t.Setenv("GATEWAY_QUEUE_WAIT_TIMEOUT", "500ms")
	t.Setenv("GATEWAY_QUEUE_RETRY_AFTER", "2s")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	if cfg.Queue.MaxInFlight != 32 || cfg.Queue.MaxDepth != 0 || cfg.Queue.WaitTimeout != 500*time.Millisecond || cfg.Queue.RetryAfter != 2*time.Second {
		t.Fatalf("unexpected queue env overrides: %+v", cfg.Queue)
	}
}

func TestLoadQueueErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		env  map[string]string
	}{
		{name: "queue not map", yaml: "upstream_url: http://localhost:8000\nqueue: bad\n"},
		{name: "unknown queue field", yaml: "upstream_url: http://localhost:8000\nqueue:\n  nope: 1\n"},
		{name: "zero max_in_flight", yaml: "upstream_url: http://localhost:8000\nqueue:\n  max_in_flight: 0\n"},
		{name: "negative max_depth", yaml: "upstream_url: http://localhost:8000\nqueue:\n  max_depth: -1\n"},
		{name: "zero wait_timeout", yaml: "upstream_url: http://localhost:8000\nqueue:\n  wait_timeout: 0s\n"},
		{name: "zero retry_after", yaml: "upstream_url: http://localhost:8000\nqueue:\n  retry_after: 0s\n"},
		{name: "bad env in flight", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_QUEUE_MAX_IN_FLIGHT": "x"}},
		{name: "bad env depth", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_QUEUE_MAX_DEPTH": "x"}},
		{name: "bad env wait", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_QUEUE_WAIT_TIMEOUT": "x"}},
		{name: "bad env retry", yaml: "upstream_url: http://localhost:8000\n", env: map[string]string{"GATEWAY_QUEUE_RETRY_AFTER": "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("expected error, got nil")
			}
		})
	}
}

func TestLoadBackendsHealthRetryConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := strings.Join([]string{
		"ewma_alpha: 0.3",
		"backends:",
		"  - name: b1",
		"    url: http://127.0.0.1:8001",
		"    health_path: /ready",
		"  - name: b2",
		"    url: http://127.0.0.1:8002",
		"health:",
		"  check_interval: 2s",
		"  check_timeout: 500ms",
		"  failure_threshold: 3",
		"  open_duration: 15s",
		"  half_open_max_probes: 2",
		"retry:",
		"  max_attempts: 4",
		"  base_backoff: 25ms",
		"  max_backoff: 200ms",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	bs := cfg.EffectiveBackends()
	if len(bs) != 2 || bs[0].HealthPath != "/ready" || bs[1].HealthPath != "/health" {
		t.Fatalf("unexpected backends: %+v", bs)
	}
	if cfg.EWMAAlpha != 0.3 || cfg.Health.FailureThreshold != 3 || cfg.Retry.MaxAttempts != 4 {
		t.Fatalf("unexpected config values: %+v", cfg)
	}
	if cfg.Health.CheckInterval != 2*time.Second || cfg.Retry.MaxBackoff != 200*time.Millisecond {
		t.Fatalf("unexpected durations: %+v", cfg)
	}

	t.Setenv("GATEWAY_BACKENDS", "http://a:8000, http://b:8000")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load with GATEWAY_BACKENDS: %v", err)
	}
	if len(cfg.Backends) != 2 || cfg.Backends[0].URL != "http://a:8000" {
		t.Fatalf("unexpected GATEWAY_BACKENDS: %+v", cfg.Backends)
	}
}

func TestLoadTCPConfigAndOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := strings.Join([]string{
		"upstream_url: http://127.0.0.1:8000",
		"tcp:",
		"  listen_addr: :9091",
		"  max_frame_size: 4096",
		"  read_timeout: 5s",
		"  write_timeout: 6s",
		"  idle_timeout: 20s",
		"  keepalive_period: 15s",
		"  write_buffer_size: 16",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TCP.ListenAddr != ":9091" || cfg.TCP.MaxFrameSize != 4096 || cfg.TCP.WriteBufferSize != 16 {
		t.Fatalf("unexpected TCP config: %+v", cfg.TCP)
	}
	t.Setenv("GATEWAY_TCP_LISTEN_ADDR", ":9092")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load env override: %v", err)
	}
	if cfg.TCP.ListenAddr != ":9092" {
		t.Fatalf("TCP.ListenAddr = %q", cfg.TCP.ListenAddr)
	}
}

func TestLoadBackendsHealthRetryErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "bad ewma", yaml: "upstream_url: http://a:8000\newma_alpha: 1.5\n"},
		{name: "bad backend url", yaml: "backends:\n  - url: ftp://a:8000\n"},
		{name: "unknown backend field", yaml: "backends:\n  - foo: bar\n"},
		{name: "backends not seq", yaml: "backends: nope\n"},
		{name: "bad health threshold", yaml: "upstream_url: http://a:8000\nhealth:\n  failure_threshold: 0\n"},
		{name: "unknown health field", yaml: "upstream_url: http://a:8000\nhealth:\n  foo: 1\n"},
		{name: "bad retry attempts", yaml: "upstream_url: http://a:8000\nretry:\n  max_attempts: 0\n"},
		{name: "retry max lt base", yaml: "upstream_url: http://a:8000\nretry:\n  base_backoff: 100ms\n  max_backoff: 10ms\n"},
		{name: "unknown retry field", yaml: "upstream_url: http://a:8000\nretry:\n  foo: 1\n"},
		{name: "tcp not map", yaml: "upstream_url: http://a:8000\ntcp: bad\n"},
		{name: "unknown tcp field", yaml: "upstream_url: http://a:8000\ntcp:\n  foo: 1\n"},
		{name: "zero tcp frame size", yaml: "upstream_url: http://a:8000\ntcp:\n  max_frame_size: 0\n"},
		{name: "zero tcp write buffer", yaml: "upstream_url: http://a:8000\ntcp:\n  write_buffer_size: 0\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("expected error, got nil")
			}
		})
	}
}

func TestLoadTimeoutRoutingBudgetValidationAndEnvOverride(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		env  map[string]string
	}{
		{name: "zero first_byte_timeout", yaml: "upstream_url: http://127.0.0.1:8000\nfirst_byte_timeout: 0s\n"},
		{name: "zero stream_idle_timeout", yaml: "upstream_url: http://127.0.0.1:8000\nstream_idle_timeout: 0s\n"},
		{name: "unknown routing policy", yaml: "upstream_url: http://127.0.0.1:8000\nrouting:\n  policy: bogus\n"},
		{name: "max_ejection_percent above 100", yaml: "upstream_url: http://127.0.0.1:8000\nhealth:\n  max_ejection_percent: 101\n"},
		{name: "budget_ratio above 1", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_ratio: 1.5\n"},
		{name: "zero budget_window", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_window: 0s\n"},
		{name: "negative budget_min_retries", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_min_retries: -1\n"},
		{name: "invalid env dns port", yaml: "backends_dns:\n  service: fb\n  port: 9000\n", env: map[string]string{"GATEWAY_BACKENDS_DNS_PORT": "x"}},
		{name: "invalid env dns refresh", yaml: "backends_dns:\n  service: fb\n  port: 9000\n", env: map[string]string{"GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL": "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("expected error, got nil")
			}
		})
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "ok.yaml")
	if err := os.WriteFile(path, []byte("upstream_url: http://127.0.0.1:8000\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("GATEWAY_ROUTING_POLICY", "round_robin")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Routing.Policy != "round_robin" {
		t.Fatalf("policy = %q, want round_robin", cfg.Routing.Policy)
	}
}
