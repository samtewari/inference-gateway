package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type BackendConfig struct {
	Name       string
	URL        string
	HealthPath string
}

type HealthConfig struct {
	CheckInterval     time.Duration
	CheckTimeout      time.Duration
	FailureThreshold  int
	OpenDuration      time.Duration
	HalfOpenMaxProbes int
}

type RetryConfig struct {
	MaxAttempts int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

type QueueConfig struct {
	MaxInFlight int
	MaxDepth    int
	WaitTimeout time.Duration
	RetryAfter  time.Duration
}

type TCPConfig struct {
	ListenAddr      string
	MaxFrameSize    uint32
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	KeepAlivePeriod time.Duration
	WriteBufferSize int
}

type Config struct {
	ListenAddr          string
	UpstreamURL         string
	Backends            []BackendConfig
	MaxRequestBodyBytes int64
	RequestTimeout      time.Duration
	ShutdownTimeout     time.Duration
	RequestIDHeader     string
	EWMAAlpha           float64
	Queue               QueueConfig
	Health              HealthConfig
	Retry               RetryConfig
	TCP                 TCPConfig
}

func Default() Config {
	return Config{
		ListenAddr:          ":8080",
		MaxRequestBodyBytes: 1 << 20,
		RequestTimeout:      60 * time.Second,
		ShutdownTimeout:     15 * time.Second,
		RequestIDHeader:     "X-Request-ID",
		EWMAAlpha:           0.2,
		Queue: QueueConfig{
			MaxInFlight: 64,
			MaxDepth:    256,
			WaitTimeout: 5 * time.Second,
			RetryAfter:  1 * time.Second,
		},
		Health: HealthConfig{
			CheckInterval:     5 * time.Second,
			CheckTimeout:      2 * time.Second,
			FailureThreshold:  5,
			OpenDuration:      10 * time.Second,
			HalfOpenMaxProbes: 1,
		},
		Retry: RetryConfig{
			MaxAttempts: 3,
			BaseBackoff: 50 * time.Millisecond,
			MaxBackoff:  1 * time.Second,
		},
		TCP: TCPConfig{
			MaxFrameSize:    1 << 20,
			ReadTimeout:     10 * time.Second,
			WriteTimeout:    10 * time.Second,
			IdleTimeout:     60 * time.Second,
			KeepAlivePeriod: 30 * time.Second,
			WriteBufferSize: 32,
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
		case "ewma_alpha":
			f, err := asFloat64(k, v)
			if err != nil {
				return err
			}
			cfg.EWMAAlpha = f
		case "backends":
			bs, err := parseBackendsYAML(v)
			if err != nil {
				return err
			}
			cfg.Backends = bs
		case "queue":
			if err := applyQueueYAML(&cfg.Queue, v); err != nil {
				return err
			}
		case "health":
			if err := applyHealthYAML(&cfg.Health, v); err != nil {
				return err
			}
		case "retry":
			if err := applyRetryYAML(&cfg.Retry, v); err != nil {
				return err
			}
		case "tcp":
			if err := applyTCPYAML(&cfg.TCP, v); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

func applyTCPYAML(t *TCPConfig, v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("tcp must be a mapping")
	}
	for k, val := range m {
		switch k {
		case "listen_addr":
			s, err := asString("tcp."+k, val)
			if err != nil {
				return err
			}
			t.ListenAddr = s
		case "max_frame_size":
			n, err := asInt64("tcp."+k, val)
			if err != nil {
				return err
			}
			if n <= 0 {
				return fmt.Errorf("tcp.max_frame_size must be positive")
			}
			t.MaxFrameSize = uint32(n)
		case "read_timeout":
			d, err := asDuration("tcp."+k, val)
			if err != nil {
				return err
			}
			t.ReadTimeout = d
		case "write_timeout":
			d, err := asDuration("tcp."+k, val)
			if err != nil {
				return err
			}
			t.WriteTimeout = d
		case "idle_timeout":
			d, err := asDuration("tcp."+k, val)
			if err != nil {
				return err
			}
			t.IdleTimeout = d
		case "keepalive_period":
			d, err := asDuration("tcp."+k, val)
			if err != nil {
				return err
			}
			t.KeepAlivePeriod = d
		case "write_buffer_size":
			n, err := asInt64("tcp."+k, val)
			if err != nil {
				return err
			}
			t.WriteBufferSize = int(n)
		default:
			return fmt.Errorf("unknown field %q", "tcp."+k)
		}
	}
	return nil
}

func parseBackendsYAML(v any) ([]BackendConfig, error) {
	seq, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("backends must be a sequence")
	}
	out := make([]BackendConfig, 0, len(seq))
	for _, entry := range seq {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("each backend entry must be a mapping")
		}
		var b BackendConfig
		for k, val := range m {
			s, err := asString("backends."+k, val)
			if err != nil {
				return nil, err
			}
			switch k {
			case "name":
				b.Name = s
			case "url":
				b.URL = s
			case "health_path":
				b.HealthPath = s
			default:
				return nil, fmt.Errorf("unknown field %q", "backends."+k)
			}
		}
		if b.HealthPath == "" {
			b.HealthPath = "/health"
		}
		out = append(out, b)
	}
	return out, nil
}

func applyHealthYAML(h *HealthConfig, v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("health must be a mapping")
	}
	for k, val := range m {
		switch k {
		case "check_interval":
			d, err := asDuration("health."+k, val)
			if err != nil {
				return err
			}
			h.CheckInterval = d
		case "check_timeout":
			d, err := asDuration("health."+k, val)
			if err != nil {
				return err
			}
			h.CheckTimeout = d
		case "failure_threshold":
			n, err := asInt64("health."+k, val)
			if err != nil {
				return err
			}
			h.FailureThreshold = int(n)
		case "open_duration":
			d, err := asDuration("health."+k, val)
			if err != nil {
				return err
			}
			h.OpenDuration = d
		case "half_open_max_probes":
			n, err := asInt64("health."+k, val)
			if err != nil {
				return err
			}
			h.HalfOpenMaxProbes = int(n)
		default:
			return fmt.Errorf("unknown field %q", "health."+k)
		}
	}
	return nil
}

func applyRetryYAML(r *RetryConfig, v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("retry must be a mapping")
	}
	for k, val := range m {
		switch k {
		case "max_attempts":
			n, err := asInt64("retry."+k, val)
			if err != nil {
				return err
			}
			r.MaxAttempts = int(n)
		case "base_backoff":
			d, err := asDuration("retry."+k, val)
			if err != nil {
				return err
			}
			r.BaseBackoff = d
		case "max_backoff":
			d, err := asDuration("retry."+k, val)
			if err != nil {
				return err
			}
			r.MaxBackoff = d
		default:
			return fmt.Errorf("unknown field %q", "retry."+k)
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
	if v, ok := lookup("GATEWAY_BACKENDS"); ok && strings.TrimSpace(v) != "" {
		parts := strings.Split(v, ",")
		bs := make([]BackendConfig, 0, len(parts))
		for _, p := range parts {
			u := strings.TrimSpace(p)
			if u != "" {
				bs = append(bs, BackendConfig{URL: u, HealthPath: "/health"})
			}
		}
		cfg.Backends = bs
	}
	if v, ok := lookup("GATEWAY_TCP_LISTEN_ADDR"); ok {
		cfg.TCP.ListenAddr = v
	}
	return nil
}

func (c Config) EffectiveBackends() []BackendConfig {
	if len(c.Backends) > 0 {
		return c.Backends
	}
	if strings.TrimSpace(c.UpstreamURL) != "" {
		return []BackendConfig{{Name: "default", URL: c.UpstreamURL, HealthPath: "/health"}}
	}
	return nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("listen_addr must not be empty")
	}
	if len(c.Backends) == 0 {
		if err := validateHTTPURL("upstream_url", c.UpstreamURL); err != nil {
			return err
		}
	} else {
		for i, b := range c.Backends {
			if err := validateHTTPURL(fmt.Sprintf("backends[%d].url", i), b.URL); err != nil {
				return err
			}
		}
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
	if c.EWMAAlpha <= 0 || c.EWMAAlpha > 1 {
		return fmt.Errorf("ewma_alpha must be in (0, 1]")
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
	if c.Health.CheckInterval <= 0 {
		return fmt.Errorf("health.check_interval must be positive")
	}
	if c.Health.CheckTimeout <= 0 {
		return fmt.Errorf("health.check_timeout must be positive")
	}
	if c.Health.FailureThreshold <= 0 {
		return fmt.Errorf("health.failure_threshold must be positive")
	}
	if c.Health.OpenDuration <= 0 {
		return fmt.Errorf("health.open_duration must be positive")
	}
	if c.Health.HalfOpenMaxProbes <= 0 {
		return fmt.Errorf("health.half_open_max_probes must be positive")
	}
	if c.Retry.MaxAttempts <= 0 {
		return fmt.Errorf("retry.max_attempts must be positive")
	}
	if c.Retry.BaseBackoff <= 0 {
		return fmt.Errorf("retry.base_backoff must be positive")
	}
	if c.Retry.MaxBackoff < c.Retry.BaseBackoff {
		return fmt.Errorf("retry.max_backoff must be >= retry.base_backoff")
	}
	if c.TCP.MaxFrameSize == 0 {
		return fmt.Errorf("tcp.max_frame_size must be positive")
	}
	if c.TCP.ReadTimeout <= 0 {
		return fmt.Errorf("tcp.read_timeout must be positive")
	}
	if c.TCP.WriteTimeout <= 0 {
		return fmt.Errorf("tcp.write_timeout must be positive")
	}
	if c.TCP.IdleTimeout <= 0 {
		return fmt.Errorf("tcp.idle_timeout must be positive")
	}
	if c.TCP.KeepAlivePeriod <= 0 {
		return fmt.Errorf("tcp.keepalive_period must be positive")
	}
	if c.TCP.WriteBufferSize <= 0 {
		return fmt.Errorf("tcp.write_buffer_size must be positive")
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

func asFloat64(field string, v any) (float64, error) {
	s, err := asString(field, v)
	if err != nil {
		return 0, err
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a float: %w", field, err)
	}
	return f, nil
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
