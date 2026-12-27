package testutil

import (
	"fmt"
	"runtime"
	"testing"
	"time"
)

func waitForGoroutines(baseline int, timeout time.Duration) (bool, string) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		runtime.GC()
		cur := runtime.NumGoroutine()
		if cur <= baseline {
			return true, ""
		}
		if !time.Now().Before(deadline) {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			return false, fmt.Sprintf("goroutine leak: baseline=%d current=%d\n%s", baseline, cur, buf[:n])
		}
		<-ticker.C
	}
}

func WaitForGoroutines(t *testing.T, baseline int, timeout time.Duration) {
	t.Helper()
	if ok, report := waitForGoroutines(baseline, timeout); !ok {
		t.Fatalf("%s", report)
	}
}
