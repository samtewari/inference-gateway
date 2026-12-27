package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPprofAddrConfigAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("upstream_url: http://127.0.0.1:9000\npprof_addr: 127.0.0.1:6060\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PprofAddr != "127.0.0.1:6060" {
		t.Fatalf("PprofAddr = %q", cfg.PprofAddr)
	}
	t.Setenv("GATEWAY_PPROF_ADDR", "127.0.0.1:6061")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if cfg.PprofAddr != "127.0.0.1:6061" {
		t.Fatalf("PprofAddr env = %q", cfg.PprofAddr)
	}
}
