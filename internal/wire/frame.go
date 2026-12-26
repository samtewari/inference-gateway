package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	HeaderSize          = 5
	DefaultMaxFrameSize = 1 << 20
)

type MessageType uint8

const (
	TypeRequest    MessageType = 0x01
	TypeTokenChunk MessageType = 0x02
	TypeEnd        MessageType = 0x03
	TypeError      MessageType = 0x04
	TypePing       MessageType = 0x05
	TypePong       MessageType = 0x06
)

func (t MessageType) Valid() bool {
	return t >= TypeRequest && t <= TypePong
}

func (t MessageType) String() string {
	switch t {
	case TypeRequest:
		return "request"
	case TypeTokenChunk:
		return "token_chunk"
	case TypeEnd:
		return "end"
	case TypeError:
		return "error"
	case TypePing:
		return "ping"
	case TypePong:
		return "pong"
	default:
		return fmt.Sprintf("unknown(0x%02x)", uint8(t))
	}
}

var (
	ErrFrameTooLarge = errors.New("frame payload exceeds max size")
	ErrUnknownType   = errors.New("unknown frame message type")
)

type Frame struct {
	Type    MessageType
	Payload []byte
}

func EncodeFrame(w io.Writer, f Frame, maxPayload uint32) error {
	if maxPayload == 0 {
		maxPayload = DefaultMaxFrameSize
	}
	if !f.Type.Valid() {
		return fmt.Errorf("%w: 0x%02x", ErrUnknownType, uint8(f.Type))
	}
	if uint64(len(f.Payload)) > uint64(maxPayload) {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(f.Payload), maxPayload)
	}
	var hdr [HeaderSize]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(f.Payload)))
	hdr[4] = byte(f.Type)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(f.Payload) > 0 {
		if _, err := w.Write(f.Payload); err != nil {
			return err
		}
	}
	return nil
}

func DecodeFrame(r io.Reader, maxPayload uint32) (Frame, error) {
	if maxPayload == 0 {
		maxPayload = DefaultMaxFrameSize
	}
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(hdr[0:4])
	msgType := MessageType(hdr[4])
	if !msgType.Valid() {
		return Frame{}, fmt.Errorf("%w: 0x%02x", ErrUnknownType, uint8(msgType))
	}
	if length > maxPayload {
		return Frame{}, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, length, maxPayload)
	}
	var payload []byte
	if length > 0 {
		payload = make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Type: msgType, Payload: payload}, nil
}
