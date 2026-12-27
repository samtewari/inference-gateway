package wire

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type Handler func(ctx context.Context, payload []byte, emit func(Frame) error) error

type ServerConfig struct {
	MaxFrameSize    uint32
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	KeepAlivePeriod time.Duration
	WriteBufferSize int
	Logger          *slog.Logger
}

type Server struct {
	cfg     ServerConfig
	handler Handler
	logger  *slog.Logger

	mu     sync.Mutex
	conns  map[net.Conn]*atomic.Bool
	closed bool
	wg     sync.WaitGroup
}

func NewServer(cfg ServerConfig, handler Handler) *Server {
	if cfg.MaxFrameSize == 0 {
		cfg.MaxFrameSize = DefaultMaxFrameSize
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 10 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 60 * time.Second
	}
	if cfg.KeepAlivePeriod <= 0 {
		cfg.KeepAlivePeriod = 30 * time.Second
	}
	if cfg.WriteBufferSize <= 0 {
		cfg.WriteBufferSize = 32
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return &Server{
		cfg:     cfg,
		handler: handler,
		logger:  logger,
		conns:   make(map[net.Conn]*atomic.Bool),
	}
}

func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	defer s.wg.Wait()
	stopDone := make(chan struct{})
	defer close(stopDone)

	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
			s.beginDrain()
		case <-stopDone:
		}
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.logger.Warn("tcp accept error", "error", err)
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(s.cfg.KeepAlivePeriod)
		}
		inRequest := s.trackConn(conn)
		if inRequest == nil {
			_ = conn.Close()
			return nil
		}
		s.wg.Add(1)
		go func(c net.Conn, active *atomic.Bool) {
			defer s.wg.Done()
			defer s.untrackConn(c)
			s.handleConn(c, active)
		}(conn, inRequest)
	}
}

func (s *Server) trackConn(c net.Conn) *atomic.Bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	active := &atomic.Bool{}
	s.conns[c] = active
	return active
}

func (s *Server) untrackConn(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	_ = c.Close()
}

func (s *Server) beginDrain() {
	s.mu.Lock()
	s.closed = true
	for c, active := range s.conns {
		if !active.Load() {
			_ = c.Close()
		}
	}
	s.mu.Unlock()
}

func (s *Server) isDraining() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Server) handleConn(conn net.Conn, active *atomic.Bool) {
	connCtx, cancelConn := context.WithCancel(context.Background())
	defer cancelConn()

	writeCh := make(chan Frame, s.cfg.WriteBufferSize)
	writerDone := make(chan struct{})
	var closeOnce sync.Once
	closeWriteCh := func() {
		closeOnce.Do(func() { close(writeCh) })
	}

	go func() {
		defer close(writerDone)
		for {
			select {
			case <-connCtx.Done():
				return
			case f, ok := <-writeCh:
				if !ok {
					return
				}
				if err := conn.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout)); err != nil {
					cancelConn()
					return
				}
				maxWrite := s.cfg.MaxFrameSize
				if f.Type == TypeError && maxWrite < DefaultMaxFrameSize {
					maxWrite = DefaultMaxFrameSize
				}
				if err := EncodeFrame(conn, f, maxWrite); err != nil {
					cancelConn()
					return
				}
			}
		}
	}()

	defer func() {
		closeWriteCh()
		<-writerDone
		cancelConn()
	}()

	enqueue := func(f Frame) error {
		timer := time.NewTimer(s.cfg.WriteTimeout)
		defer timer.Stop()
		select {
		case <-connCtx.Done():
			return connCtx.Err()
		case writeCh <- f:
			return nil
		case <-timer.C:
			cancelConn()
			return errors.New("tcp write buffer full")
		}
	}

	for {
		if connCtx.Err() != nil || s.isDraining() {
			return
		}
		frame, err := s.readFrameWithDeadlines(conn)
		if err != nil {
			if errors.Is(err, ErrFrameTooLarge) || errors.Is(err, ErrUnknownType) {
				_ = enqueue(Frame{Type: TypeError, Payload: []byte(err.Error())})
				closeWriteCh()
				<-writerDone
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
				_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
				_, _ = io.CopyN(io.Discard, conn, 4096)
			}
			return
		}

		switch frame.Type {
		case TypePing:
			if err := enqueue(Frame{Type: TypePong, Payload: frame.Payload}); err != nil {
				return
			}
		case TypeRequest:
			active.Store(true)
			err := s.handler(connCtx, frame.Payload, func(out Frame) error {
				return enqueue(out)
			})
			active.Store(false)
			if err != nil {
				if connCtx.Err() != nil {
					return
				}
				if sendErr := enqueue(Frame{Type: TypeError, Payload: []byte(err.Error())}); sendErr != nil {
					return
				}
				if s.isDraining() {
					return
				}
				continue
			}
			if err := enqueue(Frame{Type: TypeEnd}); err != nil {
				return
			}
			if s.isDraining() {
				return
			}
		default:
			_ = enqueue(Frame{Type: TypeError, Payload: []byte("unexpected message type")})
			return
		}
	}
}

func (s *Server) readFrameWithDeadlines(conn net.Conn) (Frame, error) {
	if err := conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout)); err != nil {
		return Frame{}, err
	}
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(hdr[0:4])
	msgType := MessageType(hdr[4])
	if !msgType.Valid() {
		return Frame{}, ErrUnknownType
	}
	if length > s.cfg.MaxFrameSize {
		return Frame{}, ErrFrameTooLarge
	}
	var payload []byte
	if length > 0 {
		if err := conn.SetReadDeadline(time.Now().Add(s.cfg.ReadTimeout)); err != nil {
			return Frame{}, err
		}
		payload = make([]byte, length)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Type: msgType, Payload: payload}, nil
}
