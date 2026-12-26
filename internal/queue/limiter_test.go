package queue

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "valid", cfg: Config{MaxInFlight: 1, MaxDepth: 0, WaitTimeout: time.Second}},
		{name: "bad in flight", cfg: Config{MaxInFlight: 0, WaitTimeout: time.Second}, wantErr: true},
		{name: "bad depth", cfg: Config{MaxInFlight: 1, MaxDepth: -1, WaitTimeout: time.Second}, wantErr: true},
		{name: "bad timeout", cfg: Config{MaxInFlight: 1, MaxDepth: 1, WaitTimeout: 0}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l, err := New(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("New() err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && l.RetryAfter() != time.Second {
				t.Fatalf("default RetryAfter = %v", l.RetryAfter())
			}
		})
	}
}

func TestParsePriority(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"  ", 0},
		{"invalid", 0},
		{"5", 5},
		{" -3 ", -3},
	}
	for _, tc := range tests {
		if got := ParsePriority(tc.in); got != tc.want {
			t.Fatalf("ParsePriority(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestPriorityOrderingAndFIFO(t *testing.T) {
	l, err := New(Config{
		MaxInFlight: 1,
		MaxDepth:    10,
		WaitTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	relHolder, err := l.Acquire(context.Background(), 0)
	if err != nil {
		t.Fatalf("Acquire holder: %v", err)
	}

	type item struct {
		name     string
		priority int
	}
	inputs := []item{
		{name: "low-1", priority: 1},
		{name: "high-1", priority: 10},
		{name: "mid-1", priority: 5},
		{name: "high-2", priority: 10},
		{name: "low-2", priority: 1},
	}

	order := make([]string, 0, len(inputs))
	var orderMu sync.Mutex
	var wg sync.WaitGroup
	for _, it := range inputs {
		wg.Add(1)
		before := l.Stats().QueueDepth
		go func(it item) {
			defer wg.Done()
			rel, err := l.Acquire(context.Background(), it.priority)
			if err != nil {
				t.Errorf("%s acquire: %v", it.name, err)
				return
			}
			orderMu.Lock()
			order = append(order, it.name)
			orderMu.Unlock()
			rel()
		}(it)
		waitForQueueDepth(t, l, before+1)
	}

	relHolder()
	wg.Wait()

	want := []string{"high-1", "high-2", "mid-1", "low-1", "low-2"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	if st := l.Stats(); st.InFlight != 0 || st.QueueDepth != 0 {
		t.Fatalf("expected empty limiter, got %+v", st)
	}
}

func TestQueueFullAndTimeout(t *testing.T) {
	l, err := New(Config{
		MaxInFlight: 1,
		MaxDepth:    1,
		WaitTimeout: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rel, err := l.Acquire(context.Background(), 0)
	if err != nil {
		t.Fatalf("Acquire holder: %v", err)
	}
	defer rel()

	done := make(chan error, 1)
	go func() {
		_, err := l.Acquire(context.Background(), 0)
		done <- err
	}()
	waitForQueueDepth(t, l, 1)

	if _, err := l.Acquire(context.Background(), 100); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}

	if err := <-done; !errors.Is(err, ErrQueueTimeout) {
		t.Fatalf("expected ErrQueueTimeout, got %v", err)
	}
	if st := l.Stats(); st.InFlight != 1 || st.QueueDepth != 0 {
		t.Fatalf("unexpected stats after timeout: %+v", st)
	}
}

func TestCancellationAndNoGoroutineLeak(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	l, err := New(Config{
		MaxInFlight: 1,
		MaxDepth:    64,
		WaitTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rel, err := l.Acquire(context.Background(), 0)
	if err != nil {
		t.Fatalf("Acquire holder: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(time.Duration(idx+1)*time.Millisecond, cancel)
			_, err := l.Acquire(ctx, idx%3)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("waiter %d err = %v, want context.Canceled", idx, err)
			}
		}(i)
	}
	wg.Wait()
	rel()
	rel()

	if st := l.Stats(); st.InFlight != 0 || st.QueueDepth != 0 {
		t.Fatalf("expected drained limiter, got %+v", st)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak detected: baseline=%d current=%d", baseline, runtime.NumGoroutine())
}

func TestFairnessUnderContention(t *testing.T) {
	l, err := New(Config{
		MaxInFlight: 4,
		MaxDepth:    128,
		WaitTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	const workers = 64
	var wg sync.WaitGroup
	completed := make(chan struct{}, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rel, err := l.Acquire(context.Background(), i%4)
			if err != nil {
				t.Errorf("worker %d acquire: %v", i, err)
				return
			}
			time.Sleep(2 * time.Millisecond)
			rel()
			completed <- struct{}{}
		}(i)
	}
	wg.Wait()
	if len(completed) != workers {
		t.Fatalf("completed %d/%d", len(completed), workers)
	}
	if st := l.Stats(); st.InFlight != 0 || st.QueueDepth != 0 {
		t.Fatalf("unexpected final stats: %+v", st)
	}
}

func waitForQueueDepth(t *testing.T, l *Limiter, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if l.Stats().QueueDepth == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for queue depth %d (got %d)", want, l.Stats().QueueDepth)
}
