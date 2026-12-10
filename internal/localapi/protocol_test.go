package localapi

import (
	"context"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalAPIRequestResponseAndProfileIsolation(t *testing.T) {
	first := shortLocalAPITestDir(t)
	second := shortLocalAPITestDir(t)
	server, err := Listen(first, func(_ context.Context, req Request) Response {
		return Response{OK: true, Data: map[string]string{"command": req.Command, "input": req.Input}}
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(time.Second):
			t.Error("local API server did not stop")
		}
	})
	longToken := strings.Repeat("a", 24<<10)
	response, err := Call(context.Background(), first, Request{Command: "invite.accept", Input: longToken})
	if err != nil {
		t.Fatal(err)
	}
	if !response.OK || response.ID == "" || response.Version != ProtocolVersion {
		t.Fatalf("invalid response: %+v", response)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["input"] != longToken {
		t.Fatal("complete long token was not transported through IPC")
	}
	if _, err := Call(context.Background(), second, Request{Command: "status"}); err == nil {
		t.Fatal("a different profile reached this profile's IPC listener")
	}
}

func TestLocalAPIRequestTimeoutReturnsStructuredResponse(t *testing.T) {
	profileDir := shortLocalAPITestDir(t)
	server, err := Listen(profileDir, func(ctx context.Context, _ Request) Response {
		<-ctx.Done()
		// Simulate a handler completing its timeout cleanup before replying.
		time.Sleep(5 * time.Millisecond)
		return Response{OK: false, Code: "wait_timeout", Error: "request deadline reached"}
	})
	if err != nil {
		t.Fatal(err)
	}
	serverCtx, cancelServer := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- server.Serve(serverCtx) }()
	t.Cleanup(func() {
		cancelServer()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(time.Second):
			t.Error("local API server did not stop")
		}
	})

	response, err := Call(context.Background(), profileDir, Request{Command: "wait", TimeoutMS: 30})
	if err != nil {
		t.Fatalf("timed request lost its response: %v", err)
	}
	if response.OK || response.Code != "wait_timeout" {
		t.Fatalf("unexpected timeout response: %+v", response)
	}
}

func TestLocalAPIRejectsConcurrentProfileListener(t *testing.T) {
	dir := shortLocalAPITestDir(t)
	first, err := Listen(dir, func(context.Context, Request) Response { return Response{OK: true} })
	if err != nil {
		t.Fatal(err)
	}
	defer first.listener.Close()
	if _, err := Listen(dir, func(context.Context, Request) Response { return Response{OK: true} }); err == nil {
		t.Fatal("second listener for one profile was accepted")
	}
}

// shortLocalAPITestDir keeps Unix socket paths below sockaddr_un's pathname
// limit even when the Go test runner's default TempDir includes a long test name.
func shortLocalAPITestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "prnl-api-")
	if err != nil {
		t.Fatalf("create short local API test directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove local API test directory: %v", err)
		}
	})
	return dir
}

func TestLocalAPIRateLimitIsBoundedAndResets(t *testing.T) {
	server := &Server{}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if !server.allowRequest(start) {
		t.Fatal("first request was rejected")
	}
	for i := 0; i < 119; i++ {
		if !server.allowRequest(start.Add(50 * time.Second)) {
			t.Fatalf("request %d was rejected before the profile limit", i+1)
		}
	}
	if server.allowRequest(start.Add(50 * time.Second)) {
		t.Fatal("request beyond the per-profile rate limit was accepted")
	}
	if !server.allowRequest(start.Add(60 * time.Second)) {
		t.Fatal("rolling limit did not release the expired request")
	}
	if server.allowRequest(start.Add(60 * time.Second)) {
		t.Fatal("rolling request window accepted more than 120 requests")
	}
	if !server.allowRequest(start.Add(110 * time.Second)) {
		t.Fatal("rolling limit did not release requests after their full minute")
	}
}

func TestLocalAPIDecoderRejectsUnknownFieldsAndOversizedFrame(t *testing.T) {
	left, right := net.Pipe()
	go func() {
		_, _ = right.Write([]byte(`{"version":1,"id":"x","command":"status","unexpected":true}` + "\n"))
	}()
	if _, err := decodeRequest(left); err == nil {
		t.Fatal("unknown request fields were accepted")
	}
	_ = left.Close()
	_ = right.Close()

	left, right = net.Pipe()
	go func() {
		_, _ = right.Write(append(make([]byte, MaxMessageBytes+1), '\n'))
	}()
	if _, err := readFrame(left); err == nil {
		t.Fatal("oversized local API frame was accepted")
	}
	_ = left.Close()
	_ = right.Close()
}

func TestLocalAPIRequestDecodeRejectsTrailingJSON(t *testing.T) {
	left, right := net.Pipe()
	go func() { _, _ = right.Write([]byte(`{"version":1,"id":"x","command":"status"}{}` + "\n")) }()
	if _, err := decodeRequest(left); err == nil {
		t.Fatal("trailing JSON data was accepted")
	}
	_ = left.Close()
	_ = right.Close()
}

func TestLocalAPIShutdownCancelsAndJoinsInFlightHandlers(t *testing.T) {
	started := make(chan struct{})
	var finished atomic.Bool
	// Keep the Unix socket pathname short even though Go includes this long
	// test name in t.TempDir(). The endpoint has a strict OS path-length cap.
	profileDir, err := os.MkdirTemp(os.TempDir(), "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(profileDir) })
	server, err := Listen(profileDir, func(ctx context.Context, _ Request) Response {
		close(started)
		<-ctx.Done()
		finished.Store(true)
		return Response{OK: false, Code: "cancelled"}
	})
	if err != nil {
		t.Fatal(err)
	}
	serverCtx, cancelServer := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(serverCtx) }()
	callDone := make(chan error, 1)
	go func() {
		_, err := Call(context.Background(), profileDir, Request{Command: "wait"})
		callDone <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		cancelServer()
		t.Fatal("local API handler did not start")
	}
	cancelServer()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve after cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Serve did not wait for the cancelled request handler")
	}
	if !finished.Load() {
		t.Fatal("Serve returned before the in-flight handler finished")
	}
	select {
	case <-callDone:
	case <-time.After(time.Second):
		t.Fatal("client connection remained blocked after server shutdown")
	}
}
