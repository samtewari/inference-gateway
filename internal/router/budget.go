package router

import (
	"sync"
	"time"
)

type RetryBudgetConfig struct {
	Ratio      float64
	Window     time.Duration
	MinRetries int
	Buckets    int
	Now        func() time.Time
}

type budgetBucket struct {
	start    time.Time
	requests int64
	retries  int64
}

type RetryBudget struct {
	ratio      float64
	window     time.Duration
	bucketDur  time.Duration
	minRetries int64
	now        func() time.Time

	mu      sync.Mutex
	buckets []budgetBucket
}

func NewRetryBudget(cfg RetryBudgetConfig) *RetryBudget {
	if cfg.Ratio < 0 {
		cfg.Ratio = 0
	}
	if cfg.Ratio == 0 {
		cfg.Ratio = 0.10
	}
	if cfg.Ratio > 1 {
		cfg.Ratio = 1
	}
	if cfg.Window <= 0 {
		cfg.Window = 10 * time.Second
	}
	if cfg.MinRetries < 0 {
		cfg.MinRetries = 0
	}
	if cfg.Buckets <= 0 {
		cfg.Buckets = 10
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &RetryBudget{
		ratio:      cfg.Ratio,
		window:     cfg.Window,
		bucketDur:  cfg.Window / time.Duration(cfg.Buckets),
		minRetries: int64(cfg.MinRetries),
		now:        cfg.Now,
		buckets:    make([]budgetBucket, cfg.Buckets),
	}
}

func (b *RetryBudget) currentBucketLocked(now time.Time) *budgetBucket {
	slot := now.Truncate(b.bucketDur)
	idx := int((slot.UnixNano() / int64(b.bucketDur)) % int64(len(b.buckets)))
	if idx < 0 {
		idx += len(b.buckets)
	}
	bk := &b.buckets[idx]
	if !bk.start.Equal(slot) {
		bk.start = slot
		bk.requests = 0
		bk.retries = 0
	}
	return bk
}

func (b *RetryBudget) totalsLocked(now time.Time) (int64, int64) {
	cutoff := now.Add(-b.window)
	var reqs, retries int64
	for i := range b.buckets {
		if b.buckets[i].start.IsZero() || b.buckets[i].start.Before(cutoff) {
			continue
		}
		reqs += b.buckets[i].requests
		retries += b.buckets[i].retries
	}
	return reqs, retries
}

func (b *RetryBudget) RecordRequest() {
	b.mu.Lock()
	defer b.mu.Unlock()
	bk := b.currentBucketLocked(b.now())
	bk.requests++
}

func (b *RetryBudget) AllowRetry() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	reqs, retries := b.totalsLocked(now)
	limit := int64(float64(reqs) * b.ratio)
	if limit < b.minRetries {
		limit = b.minRetries
	}
	if retries >= limit {
		return false
	}
	bk := b.currentBucketLocked(now)
	bk.retries++
	return true
}

func (b *RetryBudget) Stats() (int64, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalsLocked(b.now())
}
