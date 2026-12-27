package queue

import (
	"container/heap"
	"context"
	"math/rand"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestPriorityQueuePropertyOrderingAndFIFO(t *testing.T) {
	rng := rand.New(rand.NewSource(1337))
	for trial := 0; trial < 25; trial++ {
		var pq priorityQueue
		type item struct {
			priority int
			seq      uint64
		}
		var pushed []item
		var popped []item
		var seq uint64

		ops := 50 + rng.Intn(100)
		for i := 0; i < ops; i++ {
			if len(pq) == 0 || rng.Intn(3) != 0 {
				seq++
				p := rng.Intn(7) - 3
				w := &waiter{priority: p, seq: seq, ready: make(chan struct{})}
				heap.Push(&pq, w)
				pushed = append(pushed, item{priority: p, seq: seq})
			} else {
				w := heap.Pop(&pq).(*waiter)
				popped = append(popped, item{priority: w.priority, seq: w.seq})
			}
		}
		for len(pq) > 0 {
			w := heap.Pop(&pq).(*waiter)
			popped = append(popped, item{priority: w.priority, seq: w.seq})
		}

		if len(popped) != len(pushed) {
			t.Fatalf("trial %d: popped %d != pushed %d", trial, len(popped), len(pushed))
		}
		seen := make(map[uint64]bool, len(popped))
		for _, it := range popped {
			if seen[it.seq] {
				t.Fatalf("trial %d: duplicate seq %d", trial, it.seq)
			}
			seen[it.seq] = true
		}

		var batchPQ priorityQueue
		expected := make([]item, len(pushed))
		copy(expected, pushed)
		for _, it := range pushed {
			heap.Push(&batchPQ, &waiter{priority: it.priority, seq: it.seq, ready: make(chan struct{})})
		}
		sort.Slice(expected, func(i, j int) bool {
			if expected[i].priority != expected[j].priority {
				return expected[i].priority > expected[j].priority
			}
			return expected[i].seq < expected[j].seq
		})
		for i, want := range expected {
			got := heap.Pop(&batchPQ).(*waiter)
			if got.priority != want.priority || got.seq != want.seq {
				t.Fatalf("trial %d pos %d: got (%d,%d), want (%d,%d)", trial, i, got.priority, got.seq, want.priority, want.seq)
			}
		}
	}
}

func TestLimiterPropertyNoLossOrDuplication(t *testing.T) {
	lim, err := New(Config{
		MaxInFlight: 3,
		MaxDepth:    64,
		WaitTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rng := rand.New(rand.NewSource(42))
	const total = 40
	var mu sync.Mutex
	completed := 0
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		prio := rng.Intn(5)
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			rel, err := lim.Acquire(context.Background(), p)
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			time.Sleep(time.Millisecond)
			mu.Lock()
			completed++
			mu.Unlock()
			rel()
		}(prio)
	}
	wg.Wait()
	if completed != total {
		t.Fatalf("completed = %d, want %d", completed, total)
	}
	st := lim.Stats()
	if st.InFlight != 0 || st.QueueDepth != 0 {
		t.Fatalf("unexpected final stats: %+v", st)
	}
}
