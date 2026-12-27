package health

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

type Target struct {
	URL         string
	OnHealthy   func()
	OnUnhealthy func()
}

type Checker struct {
	mu       sync.RWMutex
	targets  []Target
	interval time.Duration
	timeout  time.Duration
	client   *http.Client
	wg       sync.WaitGroup
}

func (c *Checker) SetTargets(targets []Target) {
	cp := make([]Target, len(targets))
	copy(cp, targets)
	c.mu.Lock()
	c.targets = cp
	c.mu.Unlock()
}

func (c *Checker) snapshotTargets() []Target {
	c.mu.RLock()
	cp := make([]Target, len(c.targets))
	copy(cp, c.targets)
	c.mu.RUnlock()
	return cp
}

func NewChecker(targets []Target, interval, timeout time.Duration, transport http.RoundTripper) *Checker {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Checker{
		targets:  targets,
		interval: interval,
		timeout:  timeout,
		client:   &http.Client{Transport: transport},
	}
}

func (c *Checker) Start(ctx context.Context) {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.checkAll(ctx)
		ticker := time.NewTicker(c.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.checkAll(ctx)
			}
		}
	}()
}

func (c *Checker) Wait() {
	c.wg.Wait()
}

func (c *Checker) CheckOnce(ctx context.Context) {
	c.checkAll(ctx)
}

func (c *Checker) checkAll(ctx context.Context) {
	for _, t := range c.snapshotTargets() {
		if ctx.Err() != nil {
			return
		}
		if c.probe(ctx, t.URL) {
			if t.OnHealthy != nil {
				t.OnHealthy()
			}
		} else {
			if t.OnUnhealthy != nil {
				t.OnUnhealthy()
			}
		}
	}
}

func (c *Checker) probe(ctx context.Context, url string) bool {
	pctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
