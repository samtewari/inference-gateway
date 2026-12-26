package router

import (
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samtewari/inference-gateway/internal/health"
)

var ErrNoHealthyBackend = errors.New("no healthy backend available")

type BackendConfig struct {
	Name       string
	URL        string
	HealthPath string
}

type Backend struct {
	Name          string
	URL           *url.URL
	HealthURL     string
	outstanding   atomic.Int64
	activeHealthy atomic.Bool
	breaker       *health.CircuitBreaker

	ewmaMu   sync.Mutex
	ewma     float64
	ewmaInit bool
	alpha    float64
}

func (b *Backend) Outstanding() int64 {
	return b.outstanding.Load()
}

func (b *Backend) IsActiveHealthy() bool {
	return b.activeHealthy.Load()
}

func (b *Backend) SetActiveHealthy(healthy bool) {
	b.activeHealthy.Store(healthy)
}

func (b *Backend) State() health.State {
	return b.breaker.State()
}

func (b *Backend) LatencyEWMA() time.Duration {
	b.ewmaMu.Lock()
	defer b.ewmaMu.Unlock()
	if !b.ewmaInit {
		return 0
	}
	return time.Duration(b.ewma)
}

func (b *Backend) RecordLatency(d time.Duration) {
	if d < 0 {
		return
	}
	b.ewmaMu.Lock()
	defer b.ewmaMu.Unlock()
	sample := float64(d)
	if !b.ewmaInit {
		b.ewma = sample
		b.ewmaInit = true
		return
	}
	b.ewma = b.alpha*sample + (1-b.alpha)*b.ewma
}

type Selection struct {
	Backend  *Backend
	IsProbe  bool
	finished atomic.Bool
}

func (s *Selection) RecordSuccess(latency time.Duration) {
	if !s.finished.CompareAndSwap(false, true) {
		return
	}
	s.Backend.outstanding.Add(-1)
	s.Backend.RecordLatency(latency)
	s.Backend.breaker.RecordSuccess(s.IsProbe)
}

func (s *Selection) RecordFailure() {
	if !s.finished.CompareAndSwap(false, true) {
		return
	}
	s.Backend.outstanding.Add(-1)
	s.Backend.breaker.RecordFailure(s.IsProbe)
}

func (s *Selection) ReleaseNeutral() {
	if !s.finished.CompareAndSwap(false, true) {
		return
	}
	s.Backend.outstanding.Add(-1)
	if s.IsProbe {
		s.Backend.breaker.ReleaseProbe()
	}
}

type Pool struct {
	mu       sync.Mutex
	backends []*Backend
}

func NewPool(cfgs []BackendConfig, breakerCfg health.BreakerConfig, ewmaAlpha float64) (*Pool, error) {
	if len(cfgs) == 0 {
		return nil, errors.New("at least one backend is required")
	}
	if ewmaAlpha <= 0 || ewmaAlpha > 1 {
		ewmaAlpha = 0.2
	}
	backends := make([]*Backend, 0, len(cfgs))
	seen := make(map[string]struct{}, len(cfgs))
	for _, cfg := range cfgs {
		u, err := url.Parse(cfg.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, errors.New("invalid backend URL: " + cfg.URL)
		}
		name := strings.TrimSpace(cfg.Name)
		if name == "" {
			name = u.Host
		}
		if _, dup := seen[name]; dup {
			return nil, errors.New("duplicate backend name: " + name)
		}
		seen[name] = struct{}{}
		healthPath := strings.TrimSpace(cfg.HealthPath)
		if healthPath == "" {
			healthPath = "/health"
		}
		healthURL := *u
		healthURL.Path = joinPath(u.Path, healthPath)
		healthURL.RawQuery = ""
		b := &Backend{
			Name:      name,
			URL:       u,
			HealthURL: healthURL.String(),
			breaker:   health.NewCircuitBreaker(breakerCfg),
			alpha:     ewmaAlpha,
		}
		b.activeHealthy.Store(true)
		backends = append(backends, b)
	}
	return &Pool{backends: backends}, nil
}

func (p *Pool) Backends() []*Backend {
	out := make([]*Backend, len(p.backends))
	copy(out, p.backends)
	return out
}

func (p *Pool) Len() int {
	return len(p.backends)
}

func (p *Pool) HasHealthy() bool {
	for _, b := range p.backends {
		if b.IsActiveHealthy() && b.breaker.CanAllow() {
			return true
		}
	}
	return false
}

func (p *Pool) Pick(exclude map[string]struct{}) (*Selection, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var best *Backend
	var bestOut int64
	var bestEWMA time.Duration

	for _, b := range p.backends {
		if exclude != nil {
			if _, skip := exclude[b.Name]; skip {
				continue
			}
		}
		if !b.IsActiveHealthy() {
			continue
		}
		if !b.breaker.CanAllow() {
			continue
		}
		out := b.outstanding.Load()
		ewma := b.LatencyEWMA()
		if best == nil || out < bestOut || (out == bestOut && ewma < bestEWMA) {
			best = b
			bestOut = out
			bestEWMA = ewma
		}
	}
	if best == nil {
		return nil, ErrNoHealthyBackend
	}
	allowed, isProbe := best.breaker.Allow()
	if !allowed {
		return nil, ErrNoHealthyBackend
	}
	best.outstanding.Add(1)
	return &Selection{Backend: best, IsProbe: isProbe}, nil
}

func joinPath(base, rel string) string {
	b := strings.HasSuffix(base, "/")
	r := strings.HasPrefix(rel, "/")
	switch {
	case b && r:
		return base + rel[1:]
	case !b && !r:
		return base + "/" + rel
	default:
		return base + rel
	}
}
