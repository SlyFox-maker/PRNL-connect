// Package localapi implements the versioned, local-only control channel used
// by the automation CLI and the running Pornaul node.
package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	ProtocolVersion   = 1
	MaxMessageBytes   = 64 << 10
	RequestTimeout    = 20 * time.Second
	MaxRequestTimeout = 5 * time.Minute
	MaxConcurrent     = 8
	// responseWriteGrace lets a handler return a bounded timeout response
	// after its request context expires, without extending handler execution.
	responseWriteGrace = time.Second
)

type Request struct {
	Version   int      `json:"version"`
	ID        string   `json:"id"`
	Command   string   `json:"command"`
	Args      []string `json:"args,omitempty"`
	Input     string   `json:"input,omitempty"`
	TimeoutMS int      `json:"timeout_ms,omitempty"`
}

type Response struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Error   string `json:"error,omitempty"`
	Data    any    `json:"data,omitempty"`
	After   func() `json:"-"`
}

type Handler func(context.Context, Request) Response

type Server struct {
	listener net.Listener
	endpoint string
	handler  Handler
	sem      chan struct{}
	rateMu   sync.Mutex
	requests []time.Time
}

func Listen(profileDir string, handler Handler) (*Server, error) {
	if handler == nil {
		return nil, errors.New("local API handler is required")
	}
	listener, endpoint, err := listenProfileEndpoint(profileDir)
	if err != nil {
		return nil, err
	}
	return &Server{listener: listener, endpoint: endpoint, handler: handler, sem: make(chan struct{}, MaxConcurrent)}, nil
}

func (s *Server) Endpoint() string {
	if s == nil {
		return ""
	}
	return s.endpoint
}

func (s *Server) Close() error {
	if s == nil || s.listener == nil {
		return nil
	}
	return s.listener.Close()
}

func (s *Server) Serve(ctx context.Context) error {
	if s == nil || s.listener == nil {
		return errors.New("local API server is not listening")
	}
	stopClose := context.AfterFunc(ctx, func() { _ = s.listener.Close() })
	defer stopClose()
	defer s.listener.Close()
	var handlers sync.WaitGroup
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			handlers.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept local API connection: %w", err)
		}
		select {
		case s.sem <- struct{}{}:
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				defer func() { <-s.sem }()
				s.handle(ctx, conn)
			}()
		default:
			_ = conn.Close()
		}
	}
}

func (s *Server) handle(parent context.Context, conn net.Conn) {
	defer conn.Close()
	stopClose := context.AfterFunc(parent, func() { _ = conn.Close() })
	defer stopClose()
	_ = conn.SetDeadline(time.Now().Add(RequestTimeout))
	request, err := decodeRequest(conn)
	if err != nil {
		_ = encodeResponse(conn, Response{Version: ProtocolVersion, OK: false, Code: "invalid_request", Error: err.Error()})
		return
	}
	if request.Version != ProtocolVersion {
		_ = encodeResponse(conn, Response{Version: ProtocolVersion, ID: request.ID, OK: false, Code: "version_mismatch", Error: "unsupported local API protocol version"})
		return
	}
	if request.TimeoutMS < 0 {
		_ = encodeResponse(conn, Response{Version: ProtocolVersion, ID: request.ID, OK: false, Code: "invalid_timeout", Error: "request timeout must not be negative"})
		return
	}
	if request.ID == "" || len(request.ID) > 64 || request.Command == "" || len(request.Command) > 128 || len(request.Args) > 32 {
		_ = encodeResponse(conn, Response{Version: ProtocolVersion, ID: request.ID, OK: false, Code: "invalid_request", Error: "request ID, command, or argument count is invalid"})
		return
	}
	if !s.allowRequest(time.Now()) {
		_ = encodeResponse(conn, Response{Version: ProtocolVersion, ID: request.ID, OK: false, Code: "rate_limited", Error: "local API request rate limit reached; retry shortly"})
		return
	}
	timeout := RequestTimeout
	if request.TimeoutMS > 0 {
		timeout = time.Duration(request.TimeoutMS) * time.Millisecond
		if timeout > MaxRequestTimeout {
			_ = encodeResponse(conn, Response{Version: ProtocolVersion, ID: request.ID, OK: false, Code: "invalid_timeout", Error: "request timeout exceeds the local API maximum"})
			return
		}
	}
	_ = conn.SetDeadline(time.Now().Add(timeout + responseWriteGrace))
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	response := s.handler(ctx, request)
	response.Version = ProtocolVersion
	response.ID = request.ID
	if err := encodeResponse(conn, response); err != nil {
		return
	}
	if response.After != nil {
		response.After()
	}
}

func (s *Server) allowRequest(now time.Time) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	cutoff := now.Add(-time.Minute)
	firstRecent := 0
	for firstRecent < len(s.requests) && !s.requests[firstRecent].After(cutoff) {
		firstRecent++
	}
	s.requests = append(s.requests[:0], s.requests[firstRecent:]...)
	if len(s.requests) >= 120 {
		return false
	}
	s.requests = append(s.requests, now)
	return true
}

func Call(ctx context.Context, profileDir string, request Request) (Response, error) {
	var zero Response
	if ctx == nil {
		return zero, errors.New("local API request context is required")
	}
	request.Version = ProtocolVersion
	if request.ID == "" {
		id, err := newRequestID()
		if err != nil {
			return zero, err
		}
		request.ID = id
	}
	conn, err := dialProfileEndpoint(ctx, profileDir)
	if err != nil {
		return zero, err
	}
	defer conn.Close()
	timeout := RequestTimeout
	if request.TimeoutMS > 0 {
		timeout = time.Duration(request.TimeoutMS) * time.Millisecond
	}
	if timeout > MaxRequestTimeout {
		return zero, errors.New("local API request timeout exceeds maximum")
	}
	deadline := time.Now().Add(timeout + responseWriteGrace)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if err := encodeRequest(conn, request); err != nil {
		return zero, err
	}
	response, err := decodeResponse(conn)
	if err != nil {
		return zero, err
	}
	if response.ID != request.ID {
		return zero, errors.New("local API response request ID mismatch")
	}
	return response, nil
}

func encodeRequest(conn net.Conn, value Request) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > MaxMessageBytes {
		return fmt.Errorf("local API request exceeds %d bytes", MaxMessageBytes)
	}
	data = append(data, '\n')
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			return fmt.Errorf("write local API request: %w", err)
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func encodeResponse(conn net.Conn, value Response) error {
	data, err := json.Marshal(value)
	if err != nil {
		data, _ = json.Marshal(Response{Version: ProtocolVersion, ID: value.ID, OK: false, Code: "encode_error", Error: "response could not be encoded"})
	}
	if len(data) > MaxMessageBytes {
		data, _ = json.Marshal(Response{Version: ProtocolVersion, ID: value.ID, OK: false, Code: "response_too_large", Error: "response exceeds the local API size limit"})
	}
	data = append(data, '\n')
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func decodeRequest(conn net.Conn) (Request, error) {
	var value Request
	data, err := readFrame(conn)
	if err != nil {
		return value, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode local API request: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return value, errors.New("local API request contains trailing JSON data")
	}
	if len(value.Input) > MaxMessageBytes/2 {
		return value, errors.New("local API input field exceeds its size limit")
	}
	for _, arg := range value.Args {
		if len(arg) > 4096 {
			return value, errors.New("local API argument exceeds its size limit")
		}
	}
	return value, nil
}

func decodeResponse(conn net.Conn) (Response, error) {
	var value Response
	data, err := readFrame(conn)
	if err != nil {
		return value, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode local API response: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return value, errors.New("local API response contains trailing JSON data")
	}
	if value.Version != ProtocolVersion {
		return value, errors.New("unsupported local API response version")
	}
	return value, nil
}

func readFrame(conn net.Conn) ([]byte, error) {
	data := make([]byte, 0, 4096)
	buf := make([]byte, 2048)
	for len(data) <= MaxMessageBytes {
		n, err := conn.Read(buf)
		for _, b := range buf[:n] {
			if b == '\n' {
				if len(data) == 0 {
					return nil, errors.New("empty local API frame")
				}
				return data, nil
			}
			data = append(data, b)
			if len(data) > MaxMessageBytes {
				return nil, errors.New("local API frame exceeds its size limit")
			}
		}
		if err != nil {
			return nil, fmt.Errorf("read local API frame: %w", err)
		}
	}
	return nil, errors.New("local API frame exceeds its size limit")
}
