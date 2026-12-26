package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/samtewari/inference-gateway/internal/wire"
)

type wireResponseWriter struct {
	header http.Header
	status int
	emit   func(wire.Frame) error
	errBuf bytes.Buffer
	err    error
}

func (w *wireResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *wireResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *wireResponseWriter) Flush() {}

func (w *wireResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= http.StatusBadRequest {
		return w.errBuf.Write(p)
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	if err := w.emit(wire.Frame{Type: wire.TypeTokenChunk, Payload: cp}); err != nil {
		w.err = err
		return 0, err
	}
	return len(p), nil
}

func newWireHandler(h http.Handler) wire.Handler {
	return func(ctx context.Context, payload []byte, emit func(wire.Frame) error) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		rw := &wireResponseWriter{emit: emit}
		h.ServeHTTP(rw, req)
		if rw.err != nil {
			return rw.err
		}
		if rw.status >= http.StatusBadRequest {
			msg := bytes.TrimSpace(rw.errBuf.Bytes())
			if len(msg) == 0 {
				return fmt.Errorf("upstream status %d", rw.status)
			}
			return errors.New(string(msg))
		}
		return nil
	}
}
