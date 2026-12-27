package server

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

type sseObserver struct {
	start     time.Time
	now       func() time.Time
	buf       bytes.Buffer
	firstSeen bool
	lastToken time.Time
	tokens    int
	ttft      time.Duration
	onTTFT    func(time.Duration)
	onITL     func(time.Duration)
}

func newSSEObserver(start time.Time, now func() time.Time, onTTFT, onITL func(time.Duration)) *sseObserver {
	if now == nil {
		now = time.Now
	}
	return &sseObserver{
		start:  start,
		now:    now,
		onTTFT: onTTFT,
		onITL:  onITL,
	}
}

func (o *sseObserver) Write(p []byte) {
	o.buf.Write(p)
	for {
		data := o.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			return
		}
		line := strings.TrimSpace(string(data[:idx]))
		o.buf.Next(idx + 1)
		o.processLine(line)
	}
}

func (o *sseObserver) Flush() {
	if o.buf.Len() > 0 {
		line := strings.TrimSpace(o.buf.String())
		o.buf.Reset()
		o.processLine(line)
	}
}

func (o *sseObserver) Tokens() int {
	return o.tokens
}

func (o *sseObserver) TTFT() time.Duration {
	return o.ttft
}

func (o *sseObserver) HasTTFT() bool {
	return o.firstSeen
}

func (o *sseObserver) TokensPerSecond(end time.Time) float64 {
	if o.tokens <= 0 {
		return 0
	}
	elapsed := end.Sub(o.start).Seconds()
	if elapsed <= 0 {
		return 0
	}
	return float64(o.tokens) / elapsed
}

func (o *sseObserver) processLine(line string) {
	if !strings.HasPrefix(line, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	if !hasTokenContent(payload) {
		return
	}
	ts := o.now()
	if !o.firstSeen {
		o.firstSeen = true
		o.ttft = ts.Sub(o.start)
		if o.onTTFT != nil {
			o.onTTFT(o.ttft)
		}
	} else if o.onITL != nil {
		o.onITL(ts.Sub(o.lastToken))
	}
	o.lastToken = ts
	o.tokens++
}

func hasTokenContent(payload string) bool {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return false
	}
	for _, c := range chunk.Choices {
		if c.Delta.Content != "" {
			return true
		}
	}
	return false
}
