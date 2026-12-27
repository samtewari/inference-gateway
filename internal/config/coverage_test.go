package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadRemainingValidationAndEnvErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		env  map[string]string
	}{
		{name: "bad first_byte_timeout", yaml: "upstream_url: http://127.0.0.1:8000\nfirst_byte_timeout: 0s\n"},
		{name: "bad stream_idle_timeout", yaml: "upstream_url: http://127.0.0.1:8000\nstream_idle_timeout: 0s\n"},
		{name: "bad routing policy", yaml: "upstream_url: http://127.0.0.1:8000\nrouting:\n  policy: bogus\n"},
		{name: "bad max_ejection_percent", yaml: "upstream_url: http://127.0.0.1:8000\nhealth:\n  max_ejection_percent: 101\n"},
		{name: "bad budget_ratio", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_ratio: 1.5\n"},
		{name: "bad budget_window", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_window: 0s\n"},
		{name: "bad budget_min_retries", yaml: "upstream_url: http://127.0.0.1:8000\nretry:\n  budget_min_retries: -1\n"},
		{name: "bad env dns port", yaml: "backends_dns:\n  service: fb\n  port: 9000\n", env: map[string]string{"GATEWAY_BACKENDS_DNS_PORT": "x"}},
		{name: "bad env dns refresh", yaml: "backends_dns:\n  service: fb\n  port: 9000\n", env: map[string]string{"GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL": "x"}},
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
		t.Fatalf("policy = %q", cfg.Routing.Policy)
	}
}
