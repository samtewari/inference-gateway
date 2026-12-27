package testutil

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWaitForGoroutinesReturnsAtBaseline(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()
	done := make(chan struct{})
	go func() {
		<-done
	}()
	close(done)
	WaitForGoroutines(t, baseline, time.Second)
}

func TestWaitForGoroutinesReportsStacksOnLeak(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		<-stop
	}()
	ok, report := waitForGoroutines(baseline, 25*time.Millisecond)
	if ok {
		t.Fatalf("expected leak detection to fail while goroutine is blocked")
	}
	if !strings.Contains(report, "goroutine leak:") || !strings.Contains(report, "goroutine ") {
		t.Fatalf("expected goroutine stack dump in report, got %q", report)
	}
}
