package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
)

func validateChatRequest(r *http.Request, body []byte) error {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		return errors.New("content-type must be application/json")
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		return errors.New("content-type must be application/json")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("invalid JSON request body")
	}
	var payload struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return errors.New("invalid JSON request body")
	}
	if len(payload.Messages) == 0 {
		return errors.New("messages must be a non-empty array")
	}
	return nil
}
