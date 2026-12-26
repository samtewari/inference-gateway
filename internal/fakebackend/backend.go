package fakebackend

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	TTFT            time.Duration
	InterTokenDelay time.Duration
	TokenCount      int
	ErrorRate       float64
	ErrorStatus     int
	Model           string
	Seed            int64
	FailFirst       int64
	DisconnectAfter int
}

type Backend struct {
	cfg          Config
	mu           sync.Mutex
	rng          *rand.Rand
	counter      atomic.Int64
	requests     atomic.Int64
	healthStatus atomic.Int32
	mux          *http.ServeMux
}

func New(cfg Config) *Backend {
	if cfg.TokenCount <= 0 {
		cfg.TokenCount = 5
	}
	if cfg.ErrorStatus == 0 {
		cfg.ErrorStatus = http.StatusInternalServerError
	}
	if cfg.Model == "" {
		cfg.Model = "fake-model"
	}
	if cfg.Seed == 0 {
		cfg.Seed = 1
	}
	b := &Backend{
		cfg: cfg,
		rng: rand.New(rand.NewSource(cfg.Seed)),
		mux: http.NewServeMux(),
	}
	b.healthStatus.Store(http.StatusOK)
	b.mux.HandleFunc("POST /v1/chat/completions", b.handleChatCompletions)
	b.mux.HandleFunc("GET /v1/models", b.handleModels)
	b.mux.HandleFunc("GET /health", b.handleHealth)
	return b
}

func (b *Backend) SetHealthStatus(code int) {
	b.healthStatus.Store(int32(code))
}

func (b *Backend) RequestCount() int64 {
	return b.requests.Load()
}

func (b *Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mux.ServeHTTP(w, r)
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	Stream    bool          `json:"stream"`
	MaxTokens int           `json:"max_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatChunk struct {
	ID      string        `json:"id"`
	Object  string        `json:"object"`
	Created int64         `json:"created"`
	Model   string        `json:"model"`
	Choices []chunkChoice `json:"choices"`
}

type chunkChoice struct {
	Index        int          `json:"index"`
	Delta        messageDelta `json:"delta"`
	FinishReason *string      `json:"finish_reason"`
}

type messageDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

type chatCompletion struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
}

type completionChoice struct {
	Index        int         `json:"index"`
	Message      chatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

func (b *Backend) shouldError() bool {
	if b.cfg.ErrorRate <= 0 {
		return false
	}
	if b.cfg.ErrorRate >= 1 {
		return true
	}
	b.mu.Lock()
	v := b.rng.Float64()
	b.mu.Unlock()
	return v < b.cfg.ErrorRate
}

func sleepCtx(w http.ResponseWriter, r *http.Request, d time.Duration) bool {
	if d <= 0 {
		return r.Context().Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-r.Context().Done():
		return false
	case <-t.C:
		return true
	}
}

func (b *Backend) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqNum := b.requests.Add(1)
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid json: %s"}}`, err.Error())
		return
	}
	if (b.cfg.FailFirst > 0 && reqNum <= b.cfg.FailFirst) || b.shouldError() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(b.cfg.ErrorStatus)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"injected error","code":%d}}`, b.cfg.ErrorStatus)
		return
	}
	if !sleepCtx(w, r, b.cfg.TTFT) {
		return
	}
	model := req.Model
	if model == "" {
		model = b.cfg.Model
	}
	tokens := b.cfg.TokenCount
	if req.MaxTokens > 0 {
		tokens = req.MaxTokens
	}
	id := fmt.Sprintf("chatcmpl-%d", b.counter.Add(1))
	created := time.Now().Unix()

	if !req.Stream {
		parts := make([]string, 0, tokens)
		for i := 0; i < tokens; i++ {
			if i > 0 && !sleepCtx(w, r, b.cfg.InterTokenDelay) {
				return
			}
			parts = append(parts, fmt.Sprintf("tok%d", i))
		}
		resp := chatCompletion{
			ID:      id,
			Object:  "chat.completion",
			Created: created,
			Model:   model,
			Choices: []completionChoice{
				{
					Index:        0,
					Message:      chatMessage{Role: "assistant", Content: strings.Join(parts, " ")},
					FinishReason: "stop",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for i := 0; i < tokens; i++ {
		if i > 0 && !sleepCtx(w, r, b.cfg.InterTokenDelay) {
			return
		}
		if r.Context().Err() != nil {
			return
		}
		delta := messageDelta{Content: fmt.Sprintf("tok%d", i)}
		if i == 0 {
			delta.Role = "assistant"
		}
		chunk := chatChunk{
			ID:      id,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []chunkChoice{{Index: 0, Delta: delta}},
		}
		data, _ := json.Marshal(chunk)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
		if b.cfg.DisconnectAfter > 0 && i+1 >= b.cfg.DisconnectAfter {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
	}

	stop := "stop"
	final := chatChunk{
		ID:      id,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []chunkChoice{{Index: 0, FinishReason: &stop}},
	}
	data, _ := json.Marshal(final)
	if _, err := fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data); err != nil {
		return
	}
	flusher.Flush()
}

func (b *Backend) handleModels(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data": []map[string]any{
			{
				"id":       b.cfg.Model,
				"object":   "model",
				"owned_by": "fakebackend",
			},
		},
	})
}

func (b *Backend) handleHealth(w http.ResponseWriter, _ *http.Request) {
	code := int(b.healthStatus.Load())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if code >= 200 && code < 300 {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		return
	}
	_, _ = w.Write([]byte(`{"status":"unhealthy"}`))
}
