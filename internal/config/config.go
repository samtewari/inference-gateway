package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr          string
	UpstreamURL         string
	MaxRequestBodyBytes int64
	RequestTimeout      time.Duration
	ShutdownTimeout     time.Duration
	RequestIDHeader     string
}

func Default() Config {
	return Config{
		ListenAddr:          ":8080",
		MaxRequestBodyBytes: 1 << 20,
		RequestTimeout:      60 * time.Second,
		ShutdownTimeout:     15 * time.Second,
		RequestIDHeader:     "X-Request-ID",
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", path, err)
		}
		if err := applyYAML(&cfg, data); err != nil {
			return Config{}, fmt.Errorf("parse config %q: %w", path, err)
		}
	}
	if err := applyEnv(&cfg, os.LookupEnv); err != nil {
		return Config{}, fmt.Errorf("env config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyYAML(cfg *Config, data []byte) error {
	raw, err := parseSimpleYAML(data)
	if err != nil {
		return err
	}
	for k, v := range raw {
		switch k {
		case "listen_addr":
			s, err := asString(k, v)
			if err != nil {
				return err
			}
			cfg.ListenAddr = s
		case "upstream_url":
			s, err := asString(k, v)
			if err != nil {
				return err
			}
			cfg.UpstreamURL = s
		case "max_request_body_bytes":
			n, err := asInt64(k, v)
			if err != nil {
				return err
			}
			cfg.MaxRequestBodyBytes = n
		case "request_timeout":
			d, err := asDuration(k, v)
			if err != nil {
				return err
			}
			cfg.RequestTimeout = d
		case "shutdown_timeout":
			d, err := asDuration(k, v)
			if err != nil {
				return err
			}
			cfg.ShutdownTimeout = d
		case "request_id_header":
			s, err := asString(k, v)
			if err != nil {
				return err
			}
			cfg.RequestIDHeader = s
		default:
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

func applyEnv(cfg *Config, lookup func(string) (string, bool)) error {
	if v, ok := lookup("GATEWAY_LISTEN_ADDR"); ok {
		cfg.ListenAddr = v
	}
	if v, ok := lookup("GATEWAY_UPSTREAM_URL"); ok {
		cfg.UpstreamURL = v
	}
	if v, ok := lookup("GATEWAY_MAX_REQUEST_BODY_BYTES"); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("GATEWAY_MAX_REQUEST_BODY_BYTES: %w", err)
		}
		cfg.MaxRequestBodyBytes = n
	}
	if v, ok := lookup("GATEWAY_REQUEST_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_REQUEST_TIMEOUT: %w", err)
		}
		cfg.RequestTimeout = d
	}
	if v, ok := lookup("GATEWAY_SHUTDOWN_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_SHUTDOWN_TIMEOUT: %w", err)
		}
		cfg.ShutdownTimeout = d
	}
	if v, ok := lookup("GATEWAY_REQUEST_ID_HEADER"); ok {
		cfg.RequestIDHeader = v
	}
	return nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("listen_addr must not be empty")
	}
	if err := validateHTTPURL("upstream_url", c.UpstreamURL); err != nil {
		return err
	}
	if c.MaxRequestBodyBytes <= 0 {
		return fmt.Errorf("max_request_body_bytes must be positive")
	}
	if c.RequestTimeout <= 0 {
		return fmt.Errorf("request_timeout must be positive")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be positive")
	}
	if strings.TrimSpace(c.RequestIDHeader) == "" {
		return fmt.Errorf("request_id_header must not be empty")
	}
	return nil
}

func validateHTTPURL(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s invalid URL: %w", field, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an http or https URL with a host", field)
	}
	return nil
}

func asString(field string, v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", field)
	}
	return s, nil
}

func asInt64(field string, v any) (int64, error) {
	s, err := asString(field, v)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", field, err)
	}
	return n, nil
}

func asDuration(field string, v any) (time.Duration, error) {
	s, err := asString(field, v)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration: %w", field, err)
	}
	return d, nil
}
