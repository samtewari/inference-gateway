package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func FuzzValidateChatRequest(f *testing.F) {
	f.Add("application/json", []byte(`{"messages":[{"role":"user","content":"hi"}]}`))
	f.Add("text/plain", []byte(`{}`))
	f.Add("application/json", []byte(`{invalid`))
	f.Fuzz(func(_ *testing.T, ct string, body []byte) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Content-Type", ct)
		_ = validateChatRequest(req, body)
	})
}

func FuzzSSEObserver(f *testing.F) {
	f.Add([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
	f.Add([]byte("data: [DONE]\n\n"))
	f.Add([]byte("data: {broken\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		start := time.Now()
		obs := newSSEObserver(start, func() time.Time { return start }, nil, nil)
		obs.Write(data)
		obs.Flush()
		_ = obs.Tokens()
		_ = obs.TokensPerSecond(start.Add(time.Second))
	})
}
