package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samtewari/inference-gateway/internal/fakebackend"
)

func TestStrictRequestValidation(t *testing.T) {
	fb := httptest.NewServer(fakebackend.New(fakebackend.Config{TokenCount: 1}))
	defer fb.Close()

	gw, err := New(Config{
		UpstreamURL:      fb.URL,
		ValidateRequests: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tests := []struct {
		name        string
		contentType string
		body        string
		wantCode    int
	}{
		{name: "missing content type", contentType: "", body: `{"messages":[{"role":"user","content":"hi"}]}`, wantCode: http.StatusBadRequest},
		{name: "non json content type", contentType: "text/plain", body: `{"messages":[{"role":"user","content":"hi"}]}`, wantCode: http.StatusBadRequest},
		{name: "invalid json", contentType: "application/json", body: `{bad`, wantCode: http.StatusBadRequest},
		{name: "missing messages", contentType: "application/json", body: `{"model":"x"}`, wantCode: http.StatusBadRequest},
		{name: "empty messages", contentType: "application/json", body: `{"messages":[]}`, wantCode: http.StatusBadRequest},
		{name: "valid json with charset", contentType: "application/json; charset=utf-8", body: `{"messages":[{"role":"user","content":"hi"}]}`, wantCode: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			gw.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}

func TestMidStreamDisconnectEmitsSSEErrorEvent(t *testing.T) {
	fb := httptest.NewServer(fakebackend.New(fakebackend.Config{
		TokenCount:      5,
		DisconnectAfter: 2,
	}))
	defer fb.Close()

	gw, err := New(Config{UpstreamURL: fb.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if !strings.Contains(string(body), `"upstream_error"`) {
		t.Fatalf("expected final SSE error event, got %q", string(body))
	}
}

func TestFirstByteAndStreamIdleTimeouts(t *testing.T) {
	slowStart := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowStart.Close()

	gwFB, err := New(Config{
		UpstreamURL:      slowStart.URL,
		RequestTimeout:   2 * time.Second,
		FirstByteTimeout: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New slowStart: %v", err)
	}
	rec := httptest.NewRecorder()
	gwFB.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`)))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("first_byte_timeout status = %d, want 504", rec.Code)
	}

	staller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"tok0\"}}]}\n\n")
		flusher.Flush()
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer staller.Close()

	gwIdle, err := New(Config{
		UpstreamURL:       staller.URL,
		RequestTimeout:    2 * time.Second,
		FirstByteTimeout:  time.Second,
		StreamIdleTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New staller: %v", err)
	}
	srv := httptest.NewServer(gwIdle)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("post staller: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if !strings.Contains(string(body), "upstream stream idle timeout") {
		t.Fatalf("expected SSE idle timeout error event, got %q", string(body))
	}
}
