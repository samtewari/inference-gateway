package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type QueueConfig struct {
	MaxInFlight int
	MaxDepth    int
	WaitTimeout time.Duration
	RetryAfter  time.Duration
}

type Config struct {
	ListenAddr          string
	UpstreamURL         string
	MaxRequestBodyBytes int64
	RequestTimeout      time.Duration
	ShutdownTimeout     time.Duration
	RequestIDHeader     string
	Queue               QueueConfig
}

func Default() Config {
	return Config{
		ListenAddr:          ":8080",
		MaxRequestBodyBytes: 1 << 20,
		RequestTimeout:      60 * time.Second,
		ShutdownTimeout:     15 * time.Second,
		RequestIDHeader:     "X-Request-ID",
		Queue: QueueConfig{
			MaxInFlight: 64,
			MaxDepth:    256,
			WaitTimeout: 5 * time.Second,
			RetryAfter:  1 * time.Second,
		},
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
		case "queue":
			if err := applyQueueYAML(&cfg.Queue, v); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

func applyQueueYAML(q *QueueConfig, v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("queue must be a mapping")
	}
	for k, val := range m {
		switch k {
		case "max_in_flight":
			n, err := asInt64("queue."+k, val)
			if err != nil {
				return err
			}
			q.MaxInFlight = int(n)
		case "max_depth":
			n, err := asInt64("queue."+k, val)
			if err != nil {
				return err
			}
			q.MaxDepth = int(n)
		case "wait_timeout":
			d, err := asDuration("queue."+k, val)
			if err != nil {
				return err
			}
			q.WaitTimeout = d
		case "retry_after":
			d, err := asDuration("queue."+k, val)
			if err != nil {
				return err
			}
			q.RetryAfter = d
		default:
			return fmt.Errorf("unknown field %q", "queue."+k)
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
	if v, ok := lookup("GATEWAY_QUEUE_MAX_IN_FLIGHT"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_QUEUE_MAX_IN_FLIGHT: %w", err)
		}
		cfg.Queue.MaxInFlight = n
	}
	if v, ok := lookup("GATEWAY_QUEUE_MAX_DEPTH"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_QUEUE_MAX_DEPTH: %w", err)
		}
		cfg.Queue.MaxDepth = n
	}
	if v, ok := lookup("GATEWAY_QUEUE_WAIT_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_QUEUE_WAIT_TIMEOUT: %w", err)
		}
		cfg.Queue.WaitTimeout = d
	}
	if v, ok := lookup("GATEWAY_QUEUE_RETRY_AFTER"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_QUEUE_RETRY_AFTER: %w", err)
		}
		cfg.Queue.RetryAfter = d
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
	if c.Queue.MaxInFlight <= 0 {
		return fmt.Errorf("queue.max_in_flight must be positive")
	}
	if c.Queue.MaxDepth < 0 {
		return fmt.Errorf("queue.max_depth must be non-negative")
	}
	if c.Queue.WaitTimeout <= 0 {
		return fmt.Errorf("queue.wait_timeout must be positive")
	}
	if c.Queue.RetryAfter <= 0 {
		return fmt.Errorf("queue.retry_after must be positive")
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
