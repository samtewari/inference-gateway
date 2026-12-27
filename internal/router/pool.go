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
	draining      atomic.Bool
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

func (b *Backend) IsDraining() bool {
	return b.draining.Load()
}

func (b *Backend) SetDraining(draining bool) {
	b.draining.Store(draining)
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

const (
	PolicyLOREWMA    = "lor_ewma"
	PolicyRoundRobin = "round_robin"
)

type Pool struct {
	mu                 sync.Mutex
	backends           []*Backend
	breakerCfg         health.BreakerConfig
	ewmaAlpha          float64
	maxEjectionPercent int
	policy             string
	rrCursor           int
}

func (p *Pool) SetPolicy(policy string) error {
	if policy == "" {
		policy = PolicyLOREWMA
	}
	if policy != PolicyLOREWMA && policy != PolicyRoundRobin {
		return errors.New("unknown routing policy: " + policy)
	}
	p.mu.Lock()
	p.policy = policy
	p.mu.Unlock()
	return nil
}

func (p *Pool) Policy() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.policy == "" {
		return PolicyLOREWMA
	}
	return p.policy
}

func (p *Pool) SetMaxEjectionPercent(pct int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	p.maxEjectionPercent = pct
}

func (p *Pool) MaxEjectionPercent() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxEjectionPercent
}

func (p *Pool) ejectedCountLocked() int {
	n := 0
	for _, b := range p.backends {
		if b.IsDraining() {
			continue
		}
		if !b.breaker.CanAllow() {
			n++
		}
	}
	return n
}

func (p *Pool) activeTotalLocked() int {
	n := 0
	for _, b := range p.backends {
		if !b.IsDraining() {
			n++
		}
	}
	return n
}

func (p *Pool) ejectionCappedLocked() bool {
	if p.maxEjectionPercent <= 0 {
		return false
	}
	total := p.activeTotalLocked()
	if total <= 1 {
		return false
	}
	maxEjected := (total * p.maxEjectionPercent) / 100
	if maxEjected >= total {
		maxEjected = total - 1
	}
	return p.ejectedCountLocked() >= maxEjected
}

func NewEmptyPool(breakerCfg health.BreakerConfig, ewmaAlpha float64) *Pool {
	if ewmaAlpha <= 0 || ewmaAlpha > 1 {
		ewmaAlpha = 0.2
	}
	return &Pool{
		breakerCfg: breakerCfg,
		ewmaAlpha:  ewmaAlpha,
	}
}

func newBackend(cfg BackendConfig, breakerCfg health.BreakerConfig, ewmaAlpha float64) (*Backend, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("invalid backend URL: " + cfg.URL)
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = u.Host
	}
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
	return b, nil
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
		b, err := newBackend(cfg, breakerCfg, ewmaAlpha)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[b.Name]; dup {
			return nil, errors.New("duplicate backend name: " + b.Name)
		}
		seen[b.Name] = struct{}{}
		backends = append(backends, b)
	}
	return &Pool{
		backends:   backends,
		breakerCfg: breakerCfg,
		ewmaAlpha:  ewmaAlpha,
	}, nil
}

func (p *Pool) Reconcile(cfgs []BackendConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]*Backend, len(p.backends))
	for _, b := range p.backends {
		existing[b.Name] = b
	}

	desired := make(map[string]struct{}, len(cfgs))
	next := make([]*Backend, 0, len(cfgs))
	for _, cfg := range cfgs {
		candidate, err := newBackend(cfg, p.breakerCfg, p.ewmaAlpha)
		if err != nil {
			return err
		}
		if _, dup := desired[candidate.Name]; dup {
			return errors.New("duplicate backend name: " + candidate.Name)
		}
		desired[candidate.Name] = struct{}{}
		if cur, ok := existing[candidate.Name]; ok {
			cur.SetDraining(false)
			next = append(next, cur)
			continue
		}
		next = append(next, candidate)
	}

	for _, b := range p.backends {
		if _, keep := desired[b.Name]; keep {
			continue
		}
		if b.outstanding.Load() > 0 {
			b.SetDraining(true)
			next = append(next, b)
		}
	}

	p.backends = next
	return nil
}

func (p *Pool) Backends() []*Backend {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*Backend, len(p.backends))
	copy(out, p.backends)
	return out
}

func (p *Pool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.backends)
}

func (p *Pool) HasHealthy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, b := range p.backends {
		if !b.IsDraining() && b.IsActiveHealthy() && b.breaker.CanAllow() {
			return true
		}
	}
	if p.maxEjectionPercent > 0 && p.activeTotalLocked() > 1 {
		for _, b := range p.backends {
			if !b.IsDraining() && b.IsActiveHealthy() {
				return true
			}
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

	pickBest := func(allowOpen bool) {
		if p.policy == PolicyRoundRobin && len(p.backends) > 0 {
			n := len(p.backends)
			for off := 0; off < n; off++ {
				idx := (p.rrCursor + off) % n
				b := p.backends[idx]
				if b.IsDraining() {
					continue
				}
				if exclude != nil {
					if _, skip := exclude[b.Name]; skip {
						continue
					}
				}
				if !b.IsActiveHealthy() {
					continue
				}
				if !allowOpen && !b.breaker.CanAllow() {
					continue
				}
				best = b
				p.rrCursor = (idx + 1) % n
				return
			}
			return
		}
		for _, b := range p.backends {
			if b.IsDraining() {
				continue
			}
			if exclude != nil {
				if _, skip := exclude[b.Name]; skip {
					continue
				}
			}
			if !b.IsActiveHealthy() {
				continue
			}
			if !allowOpen && !b.breaker.CanAllow() {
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
	}

	pickBest(false)
	if best == nil && p.maxEjectionPercent > 0 && p.activeTotalLocked() > 1 {
		pickBest(true)
	}
	if best == nil {
		return nil, ErrNoHealthyBackend
	}
	allowed, isProbe := best.breaker.Allow()
	if !allowed {
		if p.ejectionCappedLocked() {
			best.outstanding.Add(1)
			return &Selection{Backend: best, IsProbe: false}, nil
		}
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
