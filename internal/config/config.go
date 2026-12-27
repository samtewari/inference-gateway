package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type BackendConfig struct {
	Name       string `yaml:"name"`
	URL        string `yaml:"url"`
	HealthPath string `yaml:"health_path"`
}

type BackendsDNSConfig struct {
	Service         string        `yaml:"service"`
	Port            int           `yaml:"port"`
	Scheme          string        `yaml:"scheme"`
	HealthPath      string        `yaml:"health_path"`
	RefreshInterval time.Duration `yaml:"refresh_interval"`
}

type HealthConfig struct {
	CheckInterval      time.Duration `yaml:"check_interval"`
	CheckTimeout       time.Duration `yaml:"check_timeout"`
	FailureThreshold   int           `yaml:"failure_threshold"`
	OpenDuration       time.Duration `yaml:"open_duration"`
	HalfOpenMaxProbes  int           `yaml:"half_open_max_probes"`
	MaxEjectionPercent int           `yaml:"max_ejection_percent"`
}

type RetryConfig struct {
	MaxAttempts      int           `yaml:"max_attempts"`
	BaseBackoff      time.Duration `yaml:"base_backoff"`
	MaxBackoff       time.Duration `yaml:"max_backoff"`
	BudgetRatio      float64       `yaml:"budget_ratio"`
	BudgetWindow     time.Duration `yaml:"budget_window"`
	BudgetMinRetries *int          `yaml:"budget_min_retries"`
}

type QueueConfig struct {
	MaxInFlight int           `yaml:"max_in_flight"`
	MaxDepth    int           `yaml:"max_depth"`
	WaitTimeout time.Duration `yaml:"wait_timeout"`
	RetryAfter  time.Duration `yaml:"retry_after"`
}

type RoutingConfig struct {
	Policy string `yaml:"policy"`
}

type ReadinessConfig struct {
	RequireHealthyBackend bool `yaml:"require_healthy_backend"`
}

type ValidationConfig struct {
	Strict bool `yaml:"strict"`
}

type TCPConfig struct {
	ListenAddr      string        `yaml:"listen_addr"`
	MaxFrameSize    uint32        `yaml:"max_frame_size"`
	ReadTimeout     time.Duration `yaml:"read_timeout"`
	WriteTimeout    time.Duration `yaml:"write_timeout"`
	IdleTimeout     time.Duration `yaml:"idle_timeout"`
	KeepAlivePeriod time.Duration `yaml:"keepalive_period"`
	WriteBufferSize int           `yaml:"write_buffer_size"`
}

type Config struct {
	ListenAddr          string            `yaml:"listen_addr"`
	PprofAddr           string            `yaml:"pprof_addr"`
	UpstreamURL         string            `yaml:"upstream_url"`
	Backends            []BackendConfig   `yaml:"backends"`
	BackendsDNS         BackendsDNSConfig `yaml:"backends_dns"`
	MaxRequestBodyBytes int64             `yaml:"max_request_body_bytes"`
	RequestTimeout      time.Duration     `yaml:"request_timeout"`
	FirstByteTimeout    time.Duration     `yaml:"first_byte_timeout"`
	StreamIdleTimeout   time.Duration     `yaml:"stream_idle_timeout"`
	ShutdownTimeout     time.Duration     `yaml:"shutdown_timeout"`
	RequestIDHeader     string            `yaml:"request_id_header"`
	EWMAAlpha           float64           `yaml:"ewma_alpha"`
	Routing             RoutingConfig     `yaml:"routing"`
	Queue               QueueConfig       `yaml:"queue"`
	Health              HealthConfig      `yaml:"health"`
	Retry               RetryConfig       `yaml:"retry"`
	Readiness           ReadinessConfig   `yaml:"readiness"`
	Validation          ValidationConfig  `yaml:"validation"`
	TCP                 TCPConfig         `yaml:"tcp"`
}

func Default() Config {
	return Config{
		ListenAddr:          ":8080",
		MaxRequestBodyBytes: 1 << 20,
		RequestTimeout:      60 * time.Second,
		FirstByteTimeout:    30 * time.Second,
		StreamIdleTimeout:   30 * time.Second,
		ShutdownTimeout:     15 * time.Second,
		RequestIDHeader:     "X-Request-ID",
		EWMAAlpha:           0.2,
		Routing: RoutingConfig{
			Policy: "lor_ewma",
		},
		BackendsDNS: BackendsDNSConfig{
			Scheme:          "http",
			HealthPath:      "/health",
			RefreshInterval: 2 * time.Second,
		},
		Queue: QueueConfig{
			MaxInFlight: 64,
			MaxDepth:    256,
			WaitTimeout: 5 * time.Second,
			RetryAfter:  1 * time.Second,
		},
		Health: HealthConfig{
			CheckInterval:      5 * time.Second,
			CheckTimeout:       2 * time.Second,
			FailureThreshold:   5,
			OpenDuration:       10 * time.Second,
			HalfOpenMaxProbes:  1,
			MaxEjectionPercent: 50,
		},
		Retry: RetryConfig{
			MaxAttempts:      3,
			BaseBackoff:      50 * time.Millisecond,
			MaxBackoff:       1 * time.Second,
			BudgetRatio:      0.10,
			BudgetWindow:     10 * time.Second,
			BudgetMinRetries: intPtr(3),
		},
		Validation: ValidationConfig{
			Strict: true,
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
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for i := range cfg.Backends {
		if cfg.Backends[i].HealthPath == "" {
			cfg.Backends[i].HealthPath = "/health"
		}
	}
	if cfg.Routing.Policy == "" {
		cfg.Routing.Policy = "lor_ewma"
	}
	if cfg.BackendsDNS.Scheme == "" {
		cfg.BackendsDNS.Scheme = "http"
	}
	if cfg.BackendsDNS.HealthPath == "" {
		cfg.BackendsDNS.HealthPath = "/health"
	}
	if cfg.BackendsDNS.RefreshInterval == 0 {
		cfg.BackendsDNS.RefreshInterval = 2 * time.Second
	}
	return nil
}

func applyEnv(cfg *Config, lookup func(string) (string, bool)) error {
	if v, ok := lookup("GATEWAY_LISTEN_ADDR"); ok {
		cfg.ListenAddr = v
	}
	if v, ok := lookup("GATEWAY_PPROF_ADDR"); ok {
		cfg.PprofAddr = strings.TrimSpace(v)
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
	if v, ok := lookup("GATEWAY_BACKENDS_DNS_SERVICE"); ok {
		cfg.BackendsDNS.Service = strings.TrimSpace(v)
	}
	if v, ok := lookup("GATEWAY_BACKENDS_DNS_PORT"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_BACKENDS_DNS_PORT: %w", err)
		}
		cfg.BackendsDNS.Port = n
	}
	if v, ok := lookup("GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("GATEWAY_BACKENDS_DNS_REFRESH_INTERVAL: %w", err)
		}
		cfg.BackendsDNS.RefreshInterval = d
	}
	if v, ok := lookup("GATEWAY_ROUTING_POLICY"); ok {
		cfg.Routing.Policy = strings.TrimSpace(v)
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
	hasStatic := len(c.Backends) > 0 || strings.TrimSpace(c.UpstreamURL) != ""
	hasDNS := strings.TrimSpace(c.BackendsDNS.Service) != ""
	if hasStatic && hasDNS {
		return fmt.Errorf("configure exactly one of backends/upstream_url or backends_dns")
	}
	if !hasStatic && !hasDNS {
		return fmt.Errorf("upstream_url or backends or backends_dns must be configured")
	}
	if hasDNS {
		if c.BackendsDNS.Port < 1 || c.BackendsDNS.Port > 65535 {
			return fmt.Errorf("backends_dns.port must be in [1, 65535]")
		}
		if c.BackendsDNS.Scheme != "http" && c.BackendsDNS.Scheme != "https" {
			return fmt.Errorf("backends_dns.scheme must be http or https")
		}
		if c.BackendsDNS.RefreshInterval <= 0 {
			return fmt.Errorf("backends_dns.refresh_interval must be positive")
		}
	} else if len(c.Backends) == 0 {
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
	if c.FirstByteTimeout <= 0 {
		return fmt.Errorf("first_byte_timeout must be positive")
	}
	if c.StreamIdleTimeout <= 0 {
		return fmt.Errorf("stream_idle_timeout must be positive")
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
	if c.Routing.Policy != "lor_ewma" && c.Routing.Policy != "round_robin" {
		return fmt.Errorf("routing.policy must be lor_ewma or round_robin")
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
	if c.Health.MaxEjectionPercent < 0 || c.Health.MaxEjectionPercent > 100 {
		return fmt.Errorf("health.max_ejection_percent must be in [0, 100]")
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
	if c.Retry.BudgetRatio <= 0 || c.Retry.BudgetRatio > 1 {
		return fmt.Errorf("retry.budget_ratio must be in (0, 1]")
	}
	if c.Retry.BudgetWindow <= 0 {
		return fmt.Errorf("retry.budget_window must be positive")
	}
	if c.Retry.BudgetMinRetries != nil && *c.Retry.BudgetMinRetries < 0 {
		return fmt.Errorf("retry.budget_min_retries must be non-negative")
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

func intPtr(v int) *int {
	return &v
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
