package config

import "testing"

func FuzzParseConfig(f *testing.F) {
	f.Add([]byte("upstream_url: http://127.0.0.1:9000\n"))
	f.Add([]byte("backends_dns:\n  service: fb\n  port: 9000\n"))
	f.Add([]byte("unknown: true\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		cfg := Default()
		if err := applyYAML(&cfg, data); err != nil {
			return
		}
		_ = cfg.Validate()
	})
}
