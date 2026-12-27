package wire

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestServerGracefulShutdownDrainsActiveStream(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	addr, cancel, done := startTestServer(t, ServerConfig{
		IdleTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		WriteTimeout:    2 * time.Second,
		WriteBufferSize: 8,
	}, func(_ context.Context, _ []byte, emit func(Frame) error) error {
		close(started)
		if err := emit(Frame{Type: TypeTokenChunk, Payload: []byte("tok0")}); err != nil {
			return err
		}
		<-release
		return emit(Frame{Type: TypeTokenChunk, Payload: []byte("tok1")})
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := EncodeFrame(conn, Frame{Type: TypeRequest, Payload: []byte("go")}, 1024); err != nil {
		t.Fatalf("encode req: %v", err)
	}
	<-started

	cancel()
	time.Sleep(30 * time.Millisecond)
	close(release)

	var got []string
	for {
		f, err := DecodeFrame(conn, 1024)
		if err != nil {
			t.Fatalf("active wire stream truncated during shutdown: %v (got=%v)", err, got)
		}
		if f.Type == TypeEnd {
			break
		}
		if f.Type != TypeTokenChunk {
			t.Fatalf("unexpected frame %+v", f)
		}
		got = append(got, string(f.Payload))
	}
	if len(got) != 2 || got[0] != "tok0" || got[1] != "tok1" {
		t.Fatalf("got chunks %v, want [tok0 tok1]", got)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Serve did not finish after draining")
	}
}
