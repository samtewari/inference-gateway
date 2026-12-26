package health

import (
	"sync"
	"time"
)

type State int

const (
	StateClosed State = iota
	StateOpen
	StateHalfOpen
)

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "unknown"
	}
}

type BreakerConfig struct {
	FailureThreshold  int
	OpenDuration      time.Duration
	HalfOpenMaxProbes int
	Now               func() time.Time
}

type CircuitBreaker struct {
	cfg                 BreakerConfig
	mu                  sync.Mutex
	state               State
	consecutiveFailures int
	openedAt            time.Time
	probesInFlight      int
}

func NewCircuitBreaker(cfg BreakerConfig) *CircuitBreaker {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 5
	}
	if cfg.OpenDuration <= 0 {
		cfg.OpenDuration = 10 * time.Second
	}
	if cfg.HalfOpenMaxProbes <= 0 {
		cfg.HalfOpenMaxProbes = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CircuitBreaker{
		cfg:   cfg,
		state: StateClosed,
	}
}

func (cb *CircuitBreaker) State() State {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}

func (cb *CircuitBreaker) CanAllow() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	switch cb.state {
	case StateClosed:
		return true
	case StateOpen:
		return cb.cfg.Now().Sub(cb.openedAt) >= cb.cfg.OpenDuration
	case StateHalfOpen:
		return cb.probesInFlight < cb.cfg.HalfOpenMaxProbes
	default:
		return false
	}
}

func (cb *CircuitBreaker) Allow() (bool, bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	switch cb.state {
	case StateClosed:
		return true, false
	case StateOpen:
		if cb.cfg.Now().Sub(cb.openedAt) >= cb.cfg.OpenDuration {
			cb.state = StateHalfOpen
			cb.probesInFlight = 1
			return true, true
		}
		return false, false
	case StateHalfOpen:
		if cb.probesInFlight < cb.cfg.HalfOpenMaxProbes {
			cb.probesInFlight++
			return true, true
		}
		return false, false
	default:
		return false, false
	}
}

func (cb *CircuitBreaker) RecordSuccess(isProbe bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.consecutiveFailures = 0
	if cb.state == StateHalfOpen {
		if isProbe && cb.probesInFlight > 0 {
			cb.probesInFlight--
		}
		cb.state = StateClosed
		cb.probesInFlight = 0
	}
}

func (cb *CircuitBreaker) RecordFailure(isProbe bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == StateHalfOpen {
		if isProbe && cb.probesInFlight > 0 {
			cb.probesInFlight--
		}
		cb.state = StateOpen
		cb.openedAt = cb.cfg.Now()
		cb.probesInFlight = 0
		return
	}
	if cb.state == StateOpen {
		cb.openedAt = cb.cfg.Now()
		return
	}
	cb.consecutiveFailures++
	if cb.consecutiveFailures >= cb.cfg.FailureThreshold {
		cb.state = StateOpen
		cb.openedAt = cb.cfg.Now()
		cb.consecutiveFailures = 0
	}
}

func (cb *CircuitBreaker) ReleaseProbe() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == StateHalfOpen && cb.probesInFlight > 0 {
		cb.probesInFlight--
	}
}
