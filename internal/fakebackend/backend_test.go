package fakebackend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthAndModels(t *testing.T) {
	srv := httptest.NewServer(New(Config{Model: "test-model"}))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "ok") {
		t.Fatalf("unexpected /health: %d %s", resp.StatusCode, body)
	}

	resp, err = http.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatalf("GET /v1/models: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/models status = %d", resp.StatusCode)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	if len(payload.Data) != 1 || payload.Data[0].ID != "test-model" {
		t.Fatalf("unexpected models: %+v", payload)
	}
}

func TestChatCompletionsStreaming(t *testing.T) {
	srv := httptest.NewServer(New(Config{
		TTFT:            10 * time.Millisecond,
		InterTokenDelay: 5 * time.Millisecond,
		TokenCount:      3,
		Model:           "m1",
	}))
	defer srv.Close()

	reqBody := `{"messages":[{"role":"user","content":"hi"}],"stream":true}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(reqBody))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}

	scanner := bufio.NewScanner(resp.Body)
	var events []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			events = append(events, strings.TrimPrefix(line, "data: "))
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("expected 5 data events (3 tokens + stop + DONE), got %d: %v", len(events), events)
	}
	if events[len(events)-1] != "[DONE]" {
		t.Fatalf("last event = %q", events[len(events)-1])
	}
}

func TestChatCompletionsNonStreamingAndErrors(t *testing.T) {
	srv := httptest.NewServer(New(Config{TokenCount: 2, Model: "m2"}))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"messages":[],"max_tokens":4}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	var comp chatCompletion
	if err := json.NewDecoder(resp.Body).Decode(&comp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if comp.Choices[0].Message.Content != "tok0 tok1 tok2 tok3" {
		t.Fatalf("content = %q", comp.Choices[0].Message.Content)
	}

	badResp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader("{"))
	if err != nil {
		t.Fatalf("POST bad json: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", badResp.StatusCode)
	}

	errSrv := httptest.NewServer(New(Config{ErrorRate: 1.0, ErrorStatus: http.StatusServiceUnavailable}))
	defer errSrv.Close()
	errResp, err := http.Post(errSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST err: %v", err)
	}
	errResp.Body.Close()
	if errResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("err status = %d", errResp.StatusCode)
	}
}

func TestChatCompletionsCancellation(t *testing.T) {
	srv := httptest.NewServer(New(Config{
		TTFT:            500 * time.Millisecond,
		InterTokenDelay: 100 * time.Millisecond,
		TokenCount:      5,
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("expected context deadline error")
	}
}

func TestFailFirstDisconnectAndHealthStatus(t *testing.T) {
	fb := New(Config{
		TokenCount:      5,
		FailFirst:       1,
		ErrorStatus:     http.StatusBadGateway,
		DisconnectAfter: 2,
	})
	srv := httptest.NewServer(fb)
	defer srv.Close()

	fb.SetHealthStatus(http.StatusServiceUnavailable)
	hResp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	hResp.Body.Close()
	if hResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("health status = %d, want 503", hResp.StatusCode)
	}

	r1, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("req1: %v", err)
	}
	r1.Body.Close()
	if r1.StatusCode != http.StatusBadGateway {
		t.Fatalf("req1 status = %d, want 502", r1.StatusCode)
	}

	r2, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("req2: %v", err)
	}
	defer r2.Body.Close()
	body, _ := io.ReadAll(r2.Body)
	if strings.Contains(string(body), "[DONE]") {
		t.Fatalf("expected mid-stream disconnect before [DONE], got: %s", body)
	}
	if count := strings.Count(string(body), "data: "); count != 2 {
		t.Fatalf("expected 2 events before disconnect, got %d", count)
	}
	if fb.RequestCount() != 2 {
		t.Fatalf("RequestCount = %d, want 2", fb.RequestCount())
	}
}
