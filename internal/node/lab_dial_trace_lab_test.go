//go:build pornaul_lab

package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	libp2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
)

var _ libp2pswarm.MetricsTracer = (*labTrace)(nil)

func TestLabDialTraceSeparatesPlanFromObservedFailuresAndRedactsIdentifiers(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	tracePath := filepath.Join(directory, "trace.jsonl")
	t.Setenv("PRNL_LAB_DIAL_TRACE_PATH", tracePath)
	t.Setenv("PRNL_LAB_TRACE_PROFILE", "participant-a")
	t.Setenv("PRNL_LAB_TRACE_ROLE", "invite-initiator")
	trace, err := newLabTrace()
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	address, err := multiaddr.NewMultiaddr("/ip4/203.0.113.77/udp/40000/quic-v1")
	if err != nil {
		t.Fatal(err)
	}
	request := trace.hostConnectStarted(peer.AddrInfo{ID: id, Addrs: []multiaddr.Multiaddr{address}},
		"recovery", 7, map[string]uint64{"socket-raw": 3})
	trace.disconnectRequested(id)
	trace.peerDisconnected(id, 7, map[string]uint64{"socket-raw": 3})
	trace.recoveryPlan([]labTraceRecoveryCandidate{{
		id: id, addresses: []multiaddr.Multiaddr{address},
		priority: 2, pathRank: 1, pathRankAvailable: true, source: "manual", confidence: "direct", directPath: true,
		lastSuccess: time.Now().Add(-time.Minute),
	}}, id, 7, map[string]uint64{"socket-raw": 3})
	trace.FailedDialing(address, errors.New("opaque transport failure"), context.DeadlineExceeded)
	trace.hostConnectFinished(request, id, context.DeadlineExceeded, false)
	if err := trace.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, secret := range []string{id.String(), address.String(), "socket-raw", "203.0.113.77", "opaque transport failure"} {
		if strings.Contains(text, secret) {
			t.Fatalf("lab trace leaked sensitive/raw value %q", secret)
		}
	}
	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if len(events) < 7 {
		t.Fatalf("expected trace start, request, disconnect, evaluation, failure, completion and stop events; got %d", len(events))
	}
	if events[1]["event"] != "host_connect_requested" || events[1]["candidate_order_kind"] != "PRNL_input_order_only" {
		t.Fatalf("connect request did not identify supplied order as input-only: %+v", events[1])
	}
	failureFound := false
	completionFound := false
	evaluationFound := false
	disconnectRequestFound := false
	disconnectedFound := false
	for _, event := range events {
		switch event["event"] {
		case "address_dial_failure_completed":
			failureFound = true
			if event["event_semantics"] == "" || event["peer_ref"] != nil {
				t.Fatalf("failure did not preserve the native-hook correlation limit: %+v", event)
			}
		case "recovery_candidate_evaluation":
			evaluationFound = true
			if !strings.Contains(event["event_semantics"].(string), "not libp2p address dial execution order") {
				t.Fatalf("candidate order was mislabeled as executed dial order: %+v", event)
			}
		case "host_connect_completed":
			completionFound = true
			if event["source"] != "recovery" || event["outcome"] != "deadline" {
				t.Fatalf("connect completion lost source or cancellation outcome: %+v", event)
			}
		case "peer_disconnect_requested":
			disconnectRequestFound = true
			if event["peer_ref"] == nil || event["event_semantics"] == nil {
				t.Fatalf("disconnect request did not include bounded peer reference and semantics: %+v", event)
			}
		case "peer_disconnected":
			disconnectedFound = true
			if event["peer_ref"] == nil || event["network_generation"] != float64(7) {
				t.Fatalf("peer disconnect event lost its redacted path context: %+v", event)
			}
		}
	}
	if !failureFound || !completionFound || !evaluationFound || !disconnectRequestFound || !disconnectedFound {
		t.Fatalf("trace missing failure/completion/evaluation events: %+v", events)
	}
	info, err := os.Stat(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("trace permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestLabDialTraceRejectsInsecureTraceDirectoryAndInvalidRole(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRNL_LAB_DIAL_TRACE_PATH", filepath.Join(directory, "trace.jsonl"))
	t.Setenv("PRNL_LAB_TRACE_PROFILE", "participant-a")
	t.Setenv("PRNL_LAB_TRACE_ROLE", "unknown-role")
	if trace, err := newLabTrace(); err == nil || trace != nil {
		t.Fatalf("invalid trace labels or directory were accepted: trace=%v err=%v", trace, err)
	}
}

func TestLabDialTraceBoundsOutstandingConnectRequests(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRNL_LAB_DIAL_TRACE_PATH", filepath.Join(directory, "bounded.jsonl"))
	t.Setenv("PRNL_LAB_TRACE_PROFILE", "participant-a")
	t.Setenv("PRNL_LAB_TRACE_ROLE", "invite-initiator")
	trace, err := newLabTrace()
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	address, err := multiaddr.NewMultiaddr("/ip4/203.0.113.77/tcp/40000")
	if err != nil {
		t.Fatal(err)
	}
	requests := make([]uint64, 0, labTraceMaxOpenRequests)
	for index := 0; index < labTraceMaxOpenRequests; index++ {
		request := trace.hostConnectStarted(peer.AddrInfo{ID: id, Addrs: []multiaddr.Multiaddr{address}},
			"recovery", 1, nil)
		if request == 0 {
			t.Fatalf("request %d was rejected before the open-request cap", index)
		}
		requests = append(requests, request)
	}
	if got := trace.hostConnectStarted(peer.AddrInfo{ID: id, Addrs: []multiaddr.Multiaddr{address}},
		"recovery", 1, nil); got != 0 {
		t.Fatalf("request beyond cap was accepted: %d", got)
	}
	for _, request := range requests {
		trace.hostConnectFinished(request, id, context.Canceled, false)
	}
	if len(trace.requests) != 0 || len(trace.activeConnects) != 0 {
		t.Fatalf("outstanding trace state leaked after completion: requests=%d active=%d",
			len(trace.requests), len(trace.activeConnects))
	}
	if err := trace.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLabDialTraceConcurrentConnectUpdatesAreBounded(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRNL_LAB_DIAL_TRACE_PATH", filepath.Join(directory, "concurrent.jsonl"))
	t.Setenv("PRNL_LAB_TRACE_PROFILE", "participant-a")
	t.Setenv("PRNL_LAB_TRACE_ROLE", "invite-initiator")
	trace, err := newLabTrace()
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	address, err := multiaddr.NewMultiaddr("/ip4/203.0.113.77/tcp/40000")
	if err != nil {
		t.Fatal(err)
	}
	info := peer.AddrInfo{ID: id, Addrs: []multiaddr.Multiaddr{address}}
	var workers sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for attempt := 0; attempt < 32; attempt++ {
				request := trace.hostConnectStarted(info, "recovery", uint64(attempt+1), nil)
				if request != 0 {
					trace.hostConnectFinished(request, id, context.Canceled, false)
				}
				trace.networkGeneration(uint64(attempt+1), nil, "fixture-change")
			}
		}()
	}
	workers.Wait()
	if len(trace.requests) != 0 || len(trace.activeConnects) != 0 {
		t.Fatalf("concurrent updates leaked trace state: requests=%d active=%d",
			len(trace.requests), len(trace.activeConnects))
	}
	if err := trace.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(filepath.Join(directory, "concurrent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) == 0 || len(encoded) > labTraceMaxBytes {
		t.Fatalf("concurrent trace bytes outside hard bounds: %d", len(encoded))
	}
	text := string(encoded)
	for _, secret := range []string{id.String(), address.String(), "203.0.113.77"} {
		if strings.Contains(text, secret) {
			t.Fatalf("concurrent lab trace leaked raw value %q", secret)
		}
	}
}
