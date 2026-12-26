package queue

import (
	"container/heap"
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrQueueFull    = errors.New("admission queue full")
	ErrQueueTimeout = errors.New("admission queue wait timeout")
)

type Config struct {
	MaxInFlight int
	MaxDepth    int
	WaitTimeout time.Duration
	RetryAfter  time.Duration
}

type Stats struct {
	InFlight   int
	QueueDepth int
}

type waiter struct {
	priority int
	seq      uint64
	ready    chan struct{}
	index    int
}

type priorityQueue []*waiter

func (pq priorityQueue) Len() int { return len(pq) }

func (pq priorityQueue) Less(i, j int) bool {
	if pq[i].priority != pq[j].priority {
		return pq[i].priority > pq[j].priority
	}
	return pq[i].seq < pq[j].seq
}

func (pq priorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}

func (pq *priorityQueue) Push(x any) {
	w := x.(*waiter)
	w.index = len(*pq)
	*pq = append(*pq, w)
}

func (pq *priorityQueue) Pop() any {
	old := *pq
	n := len(old)
	w := old[n-1]
	old[n-1] = nil
	w.index = -1
	*pq = old[:n-1]
	return w
}

type Limiter struct {
	cfg      Config
	mu       sync.Mutex
	inFlight int
	seq      uint64
	pq       priorityQueue
}

func New(cfg Config) (*Limiter, error) {
	if cfg.MaxInFlight <= 0 {
		return nil, errors.New("max_in_flight must be positive")
	}
	if cfg.MaxDepth < 0 {
		return nil, errors.New("max_depth must be non-negative")
	}
	if cfg.WaitTimeout <= 0 {
		return nil, errors.New("wait_timeout must be positive")
	}
	if cfg.RetryAfter <= 0 {
		cfg.RetryAfter = time.Second
	}
	return &Limiter{cfg: cfg}, nil
}

func (l *Limiter) RetryAfter() time.Duration {
	return l.cfg.RetryAfter
}

func (l *Limiter) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Stats{
		InFlight:   l.inFlight,
		QueueDepth: len(l.pq),
	}
}

func (l *Limiter) makeRelease() func() {
	var once sync.Once
	return func() {
		once.Do(l.release)
	}
}

func (l *Limiter) release() {
	l.mu.Lock()
	if len(l.pq) > 0 {
		w := heap.Pop(&l.pq).(*waiter)
		close(w.ready)
		l.mu.Unlock()
		return
	}
	l.inFlight--
	l.mu.Unlock()
}

func (l *Limiter) Acquire(ctx context.Context, priority int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.inFlight < l.cfg.MaxInFlight {
		l.inFlight++
		l.mu.Unlock()
		return l.makeRelease(), nil
	}
	if len(l.pq) >= l.cfg.MaxDepth {
		l.mu.Unlock()
		return nil, ErrQueueFull
	}
	l.seq++
	w := &waiter{
		priority: priority,
		seq:      l.seq,
		ready:    make(chan struct{}),
	}
	heap.Push(&l.pq, w)
	l.mu.Unlock()

	waitCtx, cancel := context.WithTimeout(ctx, l.cfg.WaitTimeout)
	defer cancel()

	select {
	case <-w.ready:
		return l.makeRelease(), nil
	case <-waitCtx.Done():
		l.mu.Lock()
		select {
		case <-w.ready:
			l.mu.Unlock()
			return l.makeRelease(), nil
		default:
			heap.Remove(&l.pq, w.index)
			l.mu.Unlock()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrQueueTimeout
	}
}

func ParsePriority(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	p, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0
	}
	return p
}
