package wire

import (
	"bytes"
	"testing"
)

func BenchmarkEncodeFrame(b *testing.B) {
	payload := bytes.Repeat([]byte("a"), 256)
	frame := Frame{Type: TypeTokenChunk, Payload: payload}
	var buf bytes.Buffer
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := EncodeFrame(&buf, frame, DefaultMaxFrameSize); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeFrame(b *testing.B) {
	payload := bytes.Repeat([]byte("a"), 256)
	frame := Frame{Type: TypeTokenChunk, Payload: payload}
	var raw bytes.Buffer
	if err := EncodeFrame(&raw, frame, DefaultMaxFrameSize); err != nil {
		b.Fatal(err)
	}
	encoded := raw.Bytes()
	var r bytes.Reader
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		r.Reset(encoded)
		if _, err := DecodeFrame(&r, DefaultMaxFrameSize); err != nil {
			b.Fatal(err)
		}
	}
}
