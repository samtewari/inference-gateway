package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"testing"
)

func TestFrameRoundTripProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	types := []MessageType{TypeRequest, TypeTokenChunk, TypeEnd, TypeError, TypePing, TypePong}
	for _, mt := range types {
		if !mt.Valid() || mt.String() == "" {
			t.Fatalf("invalid metadata for type %d", mt)
		}
	}
	if MessageType(0xff).Valid() {
		t.Fatalf("0xff should be invalid")
	}

	for i := 0; i < 200; i++ {
		mt := types[rng.Intn(len(types))]
		size := rng.Intn(4096)
		if i%20 == 0 {
			size = 0
		}
		payload := make([]byte, size)
		if size > 0 {
			rng.Read(payload)
		}
		var buf bytes.Buffer
		if err := EncodeFrame(&buf, Frame{Type: mt, Payload: payload}, 8192); err != nil {
			t.Fatalf("iter %d EncodeFrame: %v", i, err)
		}
		got, err := DecodeFrame(&buf, 8192)
		if err != nil {
			t.Fatalf("iter %d DecodeFrame: %v", i, err)
		}
		if got.Type != mt || !bytes.Equal(got.Payload, payload) {
			t.Fatalf("iter %d round-trip mismatch: got type=%v len=%d, want type=%v len=%d",
				i, got.Type, len(got.Payload), mt, len(payload))
		}
	}
}

type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestDecodePartialReads(t *testing.T) {
	var buf bytes.Buffer
	want := Frame{Type: TypeTokenChunk, Payload: []byte("hello streaming world")}
	if err := EncodeFrame(&buf, want, 1024); err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	got, err := DecodeFrame(&oneByteReader{data: buf.Bytes()}, 1024)
	if err != nil {
		t.Fatalf("DecodeFrame partial: %v", err)
	}
	if got.Type != want.Type || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestFrameValidationErrors(t *testing.T) {
	var buf bytes.Buffer
	if err := EncodeFrame(&buf, Frame{Type: MessageType(0x99)}, 16); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("expected ErrUnknownType on encode, got %v", err)
	}
	if err := EncodeFrame(&buf, Frame{Type: TypeRequest, Payload: make([]byte, 32)}, 16); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on encode, got %v", err)
	}

	var badType [HeaderSize]byte
	binary.BigEndian.PutUint32(badType[0:4], 0)
	badType[4] = 0x7f
	if _, err := DecodeFrame(bytes.NewReader(badType[:]), 16); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("expected ErrUnknownType on decode, got %v", err)
	}

	var tooLarge [HeaderSize]byte
	binary.BigEndian.PutUint32(tooLarge[0:4], 32)
	tooLarge[4] = byte(TypeRequest)
	if _, err := DecodeFrame(bytes.NewReader(tooLarge[:]), 16); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on decode, got %v", err)
	}

	var truncated [HeaderSize + 2]byte
	binary.BigEndian.PutUint32(truncated[0:4], 10)
	truncated[4] = byte(TypeRequest)
	if _, err := DecodeFrame(bytes.NewReader(truncated[:]), 64); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected ErrUnexpectedEOF, got %v", err)
	}
}

func FuzzDecodeFrame(f *testing.F) {
	var valid bytes.Buffer
	_ = EncodeFrame(&valid, Frame{Type: TypePing, Payload: []byte("ok")}, 4096)
	f.Add(valid.Bytes())
	f.Add([]byte{0, 0, 0, 0, byte(TypeEnd)})
	f.Add([]byte{0, 0, 0, 5, 0xff, 1, 2})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, byte(TypeRequest)})

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, err := DecodeFrame(bytes.NewReader(data), 4096)
		if err != nil {
			return
		}
		if !frame.Type.Valid() {
			t.Fatalf("decoded invalid type: %v", frame.Type)
		}
		if len(frame.Payload) > 4096 {
			t.Fatalf("decoded oversized payload: %d", len(frame.Payload))
		}
		var out bytes.Buffer
		if err := EncodeFrame(&out, frame, 4096); err != nil {
			t.Fatalf("re-encode failed: %v", err)
		}
		again, err := DecodeFrame(&out, 4096)
		if err != nil {
			t.Fatalf("re-decode failed: %v", err)
		}
		if again.Type != frame.Type || !bytes.Equal(again.Payload, frame.Payload) {
			t.Fatalf("fuzz round-trip mismatch")
		}
	})
}
