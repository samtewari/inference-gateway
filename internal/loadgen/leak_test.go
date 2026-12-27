package loadgen

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

func TestRunNoGoroutineLeakOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(150 * time.Millisecond):
		}
	}))
	defer srv.Close()

	tr := &http.Transport{}
	defer tr.CloseIdleConnections()

	runtime.GC()
	baseline := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, Config{
		TargetURL:      srv.URL,
		TargetRPS:      40,
		Duration:       2 * time.Second,
		ConcurrencyCap: 8,
		RequestTimeout: time.Second,
		Seed:           5,
		Client:         &http.Client{Transport: tr},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	tr.CloseIdleConnections()
	srv.CloseClientConnections()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+4 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: baseline=%d current=%d", baseline, runtime.NumGoroutine())
}
