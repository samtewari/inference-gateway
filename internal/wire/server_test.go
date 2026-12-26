package wire

import (
	"context"
	"errors"
	"net"
	"runtime"
	"testing"
	"time"
)

func startTestServer(t *testing.T, cfg ServerConfig, handler Handler) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := NewServer(cfg, handler)
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, ln)
	}()
	return ln.Addr().String(), cancel, done
}

func TestServerPingPongStreamAndError(t *testing.T) {
	addr, cancel, done := startTestServer(t, ServerConfig{
		IdleTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		WriteTimeout:    2 * time.Second,
		WriteBufferSize: 8,
	}, func(_ context.Context, payload []byte, emit func(Frame) error) error {
		if string(payload) == "fail" {
			return errors.New("boom")
		}
		for _, tok := range []string{"a", "b", "c"} {
			if err := emit(Frame{Type: TypeTokenChunk, Payload: []byte(tok)}); err != nil {
				return err
			}
		}
		return nil
	})
	defer func() {
		cancel()
		<-done
	}()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := EncodeFrame(conn, Frame{Type: TypePing, Payload: []byte("hi")}, 1024); err != nil {
		t.Fatalf("encode ping: %v", err)
	}
	pong, err := DecodeFrame(conn, 1024)
	if err != nil || pong.Type != TypePong || string(pong.Payload) != "hi" {
		t.Fatalf("pong = %+v err = %v", pong, err)
	}

	if err := EncodeFrame(conn, Frame{Type: TypeRequest, Payload: []byte("ok")}, 1024); err != nil {
		t.Fatalf("encode req: %v", err)
	}
	var chunks []string
	for {
		f, err := DecodeFrame(conn, 1024)
		if err != nil {
			t.Fatalf("decode stream: %v", err)
		}
		if f.Type == TypeEnd {
			break
		}
		if f.Type != TypeTokenChunk {
			t.Fatalf("unexpected frame %+v", f)
		}
		chunks = append(chunks, string(f.Payload))
	}
	if len(chunks) != 3 || chunks[0] != "a" || chunks[2] != "c" {
		t.Fatalf("chunks = %v", chunks)
	}

	if err := EncodeFrame(conn, Frame{Type: TypeRequest, Payload: []byte("fail")}, 1024); err != nil {
		t.Fatalf("encode fail req: %v", err)
	}
	errFrame, err := DecodeFrame(conn, 1024)
	if err != nil || errFrame.Type != TypeError || string(errFrame.Payload) != "boom" {
		t.Fatalf("errFrame = %+v err = %v", errFrame, err)
	}
}

func TestServerSlowClientBackpressureAndNoLeak(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	handlerDone := make(chan error, 1)
	addr, cancel, done := startTestServer(t, ServerConfig{
		IdleTimeout:     time.Second,
		ReadTimeout:     time.Second,
		WriteTimeout:    60 * time.Millisecond,
		WriteBufferSize: 1,
	}, func(_ context.Context, _ []byte, emit func(Frame) error) error {
		big := make([]byte, 64*1024)
		for i := 0; i < 200; i++ {
			if err := emit(Frame{Type: TypeTokenChunk, Payload: big}); err != nil {
				handlerDone <- err
				return err
			}
		}
		handlerDone <- nil
		return nil
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4096)
	}
	if err := EncodeFrame(conn, Frame{Type: TypeRequest, Payload: []byte("flood")}, DefaultMaxFrameSize); err != nil {
		t.Fatalf("encode flood: %v", err)
	}

	select {
	case err := <-handlerDone:
		if err == nil {
			t.Fatalf("expected backpressure error for slow client")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("slow client handler did not abort on backpressure")
	}

	_ = conn.Close()
	cancel()
	<-done

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: baseline=%d current=%d", baseline, runtime.NumGoroutine())
}

func TestServerIdleTimeoutAndOversizedFrame(t *testing.T) {
	addr, cancel, done := startTestServer(t, ServerConfig{
		MaxFrameSize: 16,
		IdleTimeout:  60 * time.Millisecond,
		ReadTimeout:  60 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
	}, func(_ context.Context, _ []byte, _ func(Frame) error) error {
		return nil
	})
	defer func() {
		cancel()
		<-done
	}()

	idleConn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial idle: %v", err)
	}
	defer idleConn.Close()
	_ = idleConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := DecodeFrame(idleConn, 16); err == nil {
		t.Fatalf("expected idle timeout close")
	}

	badConn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial bad: %v", err)
	}
	defer badConn.Close()
	if err := EncodeFrame(badConn, Frame{Type: TypeRequest, Payload: make([]byte, 32)}, 64); err != nil {
		t.Fatalf("encode oversized: %v", err)
	}
	errFrame, err := DecodeFrame(badConn, 64)
	if err != nil || errFrame.Type != TypeError {
		t.Fatalf("expected error frame for oversized payload, got %+v err=%v", errFrame, err)
	}
}
