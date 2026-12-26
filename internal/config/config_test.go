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

func TestParseSimpleYAMLNestedAndSeq(t *testing.T) {
	raw := []byte(strings.Join([]string{
		"queue:",
		"  max_depth: 16",
		"  timeout: 2s",
		"backends:",
		"  - url: http://b1:8000",
		"    weight: 1",
		"  - url: http://b2:8000",
		"tags:",
		"  - alpha",
		"  - 'beta''s'",
		"empty_section:",
	}, "\n"))
	m, err := parseSimpleYAML(raw)
	if err != nil {
		t.Fatalf("parseSimpleYAML: %v", err)
	}
	q, ok := m["queue"].(map[string]any)
	if !ok || q["max_depth"] != "16" || q["timeout"] != "2s" {
		t.Fatalf("unexpected queue: %#v", m["queue"])
	}
	bs, ok := m["backends"].([]any)
	if !ok || len(bs) != 2 {
		t.Fatalf("unexpected backends: %#v", m["backends"])
	}
	b0, ok := bs[0].(map[string]any)
	if !ok || b0["url"] != "http://b1:8000" || b0["weight"] != "1" {
		t.Fatalf("unexpected backend[0]: %#v", bs[0])
	}
	tags, ok := m["tags"].([]any)
	if !ok || len(tags) != 2 || tags[0] != "alpha" || tags[1] != "beta's" {
		t.Fatalf("unexpected tags: %#v", m["tags"])
	}
	if m["empty_section"] != "" {
		t.Fatalf("unexpected empty_section: %#v", m["empty_section"])
	}
}
