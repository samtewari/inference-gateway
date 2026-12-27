package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
	"github.com/samtewari/inference-gateway/internal/health"
	"github.com/samtewari/inference-gateway/internal/router"
)

func TestReadinessDefaultDoesNotDependOnBackendHealth(t *testing.T) {
	pool, err := router.NewPool(
		[]router.BackendConfig{{Name: "b1", URL: "http://127.0.0.1:9999"}},
		health.BreakerConfig{FailureThreshold: 1, OpenDuration: time.Second},
		0.2,
	)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	gw, err := New(Config{Pool: pool})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	pool.Backends()[0].SetActiveHealthy(false)

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("default /readyz with unhealthy backend = %d, want 200", rec.Code)
	}

	gw.SetDraining(true)
	recDrain := httptest.NewRecorder()
	gw.ServeHTTP(recDrain, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recDrain.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz while draining = %d, want 503", recDrain.Code)
	}
}

func TestDrainFlipsReadyzAndCompletesActiveStreams(t *testing.T) {
	backend := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TTFT:            20 * time.Millisecond,
		InterTokenDelay: 25 * time.Millisecond,
		TokenCount:      4,
	}))
	defer backend.Close()

	gw, err := New(Config{UpstreamURL: backend.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	const streams = 4
	results := make([]string, streams)
	errs := make([]error, streams)
	var wg sync.WaitGroup
	for i := 0; i < streams; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			if err != nil {
				errs[idx] = err
				return
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			errs[idx] = err
			results[idx] = string(b)
		}(i)
	}

	time.Sleep(45 * time.Millisecond)
	gw.SetDraining(true)

	rzResp, err := http.Get(srv.URL + "/readyz")
	if err != nil {
		t.Fatalf("readyz during drain: %v", err)
	}
	rzResp.Body.Close()
	if rzResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz during drain = %d, want 503", rzResp.StatusCode)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Config.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	wg.Wait()

	for i := 0; i < streams; i++ {
		if errs[i] != nil {
			t.Fatalf("stream %d error: %v", i, errs[i])
		}
		if !strings.Contains(results[i], "[DONE]") {
			t.Fatalf("stream %d truncated: %s", i, results[i])
		}
	}
}
