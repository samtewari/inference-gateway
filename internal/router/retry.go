package router

import (
	"context"
	"math"
	"math/rand"
	"time"
)

type RetryConfig struct {
	MaxAttempts      int
	BaseBackoff      time.Duration
	MaxBackoff       time.Duration
	BudgetRatio      float64
	BudgetWindow     time.Duration
	BudgetMinRetries *int
}

func DefaultRetryConfig() RetryConfig {
	minRetries := 3
	return RetryConfig{
		MaxAttempts:      3,
		BaseBackoff:      50 * time.Millisecond,
		MaxBackoff:       1 * time.Second,
		BudgetRatio:      0.10,
		BudgetWindow:     10 * time.Second,
		BudgetMinRetries: &minRetries,
	}
}

func BackoffDelay(attempt int, cfg RetryConfig, randFloat func() float64) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 50 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = time.Second
	}
	if randFloat == nil {
		randFloat = rand.Float64
	}
	mult := math.Pow(2, float64(attempt))
	ceiling := float64(cfg.BaseBackoff) * mult
	if ceiling > float64(cfg.MaxBackoff) {
		ceiling = float64(cfg.MaxBackoff)
	}
	r := randFloat()
	if r < 0 {
		r = 0
	}
	if r > 1 {
		r = 1
	}
	return time.Duration(r * ceiling)
}

func SleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
