package router

import (
	"testing"
	"time"
)

func TestRetryBudgetSlidingWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	b := NewRetryBudget(RetryBudgetConfig{
		Ratio:      0.10,
		Window:     10 * time.Second,
		MinRetries: 0,
		Buckets:    10,
		Now:        func() time.Time { return now },
	})

	for i := 0; i < 20; i++ {
		b.RecordRequest()
	}
	if !b.AllowRetry() {
		t.Fatalf("expected 1st retry allowed for 20 requests at 10%%")
	}
	if !b.AllowRetry() {
		t.Fatalf("expected 2nd retry allowed for 20 requests at 10%%")
	}
	if b.AllowRetry() {
		t.Fatalf("expected 3rd retry denied by budget")
	}

	now = now.Add(11 * time.Second)
	reqs, retries := b.Stats()
	if reqs != 0 || retries != 0 {
		t.Fatalf("expected expired window stats 0/0, got %d/%d", reqs, retries)
	}

	bMin := NewRetryBudget(RetryBudgetConfig{
		Ratio:      0.10,
		Window:     10 * time.Second,
		MinRetries: 2,
		Now:        func() time.Time { return now },
	})
	bMin.RecordRequest()
	if !bMin.AllowRetry() {
		t.Fatalf("expected 1st minRetries retry allowed")
	}
	if !bMin.AllowRetry() {
		t.Fatalf("expected 2nd minRetries retry allowed")
	}
	if bMin.AllowRetry() {
		t.Fatalf("expected retry denied past minRetries")
	}
}
