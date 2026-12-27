package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadBackendsDNSConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := strings.Join([]string{
		"backends_dns:",
		"  service: fakebackend.default.svc.cluster.local",
		"  port: 9000",
		"  refresh_interval: 3s",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BackendsDNS.Service != "fakebackend.default.svc.cluster.local" {
		t.Fatalf("unexpected service: %q", cfg.BackendsDNS.Service)
	}
	if cfg.BackendsDNS.Port != 9000 {
		t.Fatalf("unexpected port: %d", cfg.BackendsDNS.Port)
	}
	if cfg.BackendsDNS.Scheme != "http" {
		t.Fatalf("unexpected scheme: %q", cfg.BackendsDNS.Scheme)
	}
	if cfg.BackendsDNS.HealthPath != "/health" {
		t.Fatalf("unexpected health path: %q", cfg.BackendsDNS.HealthPath)
	}
	if cfg.BackendsDNS.RefreshInterval != 3*time.Second {
		t.Fatalf("unexpected refresh interval: %v", cfg.BackendsDNS.RefreshInterval)
	}

	t.Setenv("GATEWAY_BACKENDS_DNS_PORT", "9001")
	t.Setenv("GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL", "1s")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	if cfg.BackendsDNS.Port != 9001 || cfg.BackendsDNS.RefreshInterval != time.Second {
		t.Fatalf("unexpected env overrides: %+v", cfg.BackendsDNS)
	}
}

func TestLoadBackendsDNSValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "both static and dns",
			yaml: "upstream_url: http://127.0.0.1:8000\nbackends_dns:\n  service: fb\n  port: 9000\n",
		},
		{
			name: "both backends list and dns",
			yaml: "backends:\n  - url: http://127.0.0.1:8000\nbackends_dns:\n  service: fb\n  port: 9000\n",
		},
		{
			name: "neither configured",
			yaml: "listen_addr: :8080\n",
		},
		{
			name: "missing port",
			yaml: "backends_dns:\n  service: fb\n",
		},
		{
			name: "invalid scheme",
			yaml: "backends_dns:\n  service: fb\n  port: 9000\n  scheme: ftp\n",
		},
		{
			name: "negative refresh",
			yaml: "backends_dns:\n  service: fb\n  port: 9000\n  refresh_interval: -1s\n",
		},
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
