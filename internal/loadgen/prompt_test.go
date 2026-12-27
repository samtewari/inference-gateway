package loadgen

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPromptTextAndContentChunkCounting(t *testing.T) {
	var seenPrompt string
	var seenMaxTokens int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Messages) > 0 {
			seenPrompt = req.Messages[0].Content
		}
		seenMaxTokens = req.MaxTokens
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"one\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"two\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	report, err := Run(context.Background(), Config{
		TargetURL:      srv.URL,
		TargetRPS:      20,
		Duration:       200 * time.Millisecond,
		ConcurrencyCap: 4,
		PromptText:     "summarize this document",
		OutputTokens:   12,
		Seed:           1,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if seenPrompt != "summarize this document" {
		t.Fatalf("seenPrompt = %q", seenPrompt)
	}
	if seenMaxTokens != 12 {
		t.Fatalf("seenMaxTokens = %d, want 12", seenMaxTokens)
	}
	if report.TotalContentChunks != report.Succeeded*2 {
		t.Fatalf("total_content_chunks = %d, want %d", report.TotalContentChunks, report.Succeeded*2)
	}
}
