package connectivitylab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/node"
)

type assistedCoreFake struct {
	mu                     sync.Mutex
	snapshot               node.Snapshot
	target                 peer.ID
	answerConsent          bool
	declineConsent         bool
	changeGeneration       bool
	requestStarted         chan struct{}
	requestOnce            sync.Once
	controlStarted         chan struct{}
	controlWait            <-chan struct{}
	controlErr             error
	disconnectOnControlErr bool
	noDialChecks           []bool
	controlCalls           int
	pingCalls              int
	chatPayloads           []string
	chatMessages           []chat.Message
}

func (f *assistedCoreFake) Snapshot() node.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy := f.snapshot
	copy.KnownPeers = append([]node.PeerSummary(nil), f.snapshot.KnownPeers...)
	copy.InteractiveSessions = append([]invite.InteractiveSession(nil), f.snapshot.InteractiveSessions...)
	return copy
}

func (f *assistedCoreFake) ControlState(ctx context.Context, id peer.ID) (control.State, error) {
	f.mu.Lock()
	noDial, _ := network.GetNoDial(ctx)
	f.noDialChecks = append(f.noDialChecks, noDial)
	f.controlCalls++
	started, wait := f.controlStarted, f.controlWait
	f.mu.Unlock()
	if started != nil {
		select {
		case <-started:
		default:
			close(started)
		}
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return control.State{}, ctx.Err()
		}
	}
	if f.disconnectOnControlErr && f.controlErr != nil {
		f.mu.Lock()
		if len(f.snapshot.KnownPeers) > 0 {
			f.snapshot.KnownPeers[0].Connected = false
			f.snapshot.KnownPeers[0].ActiveConnections = nil
		}
		f.mu.Unlock()
	}
	if f.controlErr != nil {
		return control.State{}, f.controlErr
	}
	return control.State{PeerID: id.String()}, nil
}

func (f *assistedCoreFake) Ping(ctx context.Context, _ peer.ID) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	noDial, _ := network.GetNoDial(ctx)
	f.noDialChecks = append(f.noDialChecks, noDial)
	f.pingCalls++
	return 12 * time.Millisecond, nil
}

func (f *assistedCoreFake) SendChat(ctx context.Context, id peer.ID, payload string) (chat.Message, error) {
	f.mu.Lock()
	noDial, _ := network.GetNoDial(ctx)
	f.noDialChecks = append(f.noDialChecks, noDial)
	f.chatPayloads = append(f.chatPayloads, payload)
	message := chat.Message{PeerID: id.String(), Direction: "outgoing", Payload: payload, Timestamp: time.Now(), Status: "delivered"}
	f.chatMessages = append(f.chatMessages, message)
	answer := f.answerConsent && strings.Contains(payload, "participation request")
	if strings.Contains(payload, "participation request") {
		f.requestOnce.Do(func() {
			if f.requestStarted != nil {
				close(f.requestStarted)
			}
		})
	}
	if answer {
		start := strings.Index(payload, "reply exactly \"") + len("reply exactly \"")
		end := strings.Index(payload[start:], "\"")
		if start >= len("reply exactly \"") && end >= 0 {
			f.chatMessages = append(f.chatMessages, chat.Message{PeerID: id.String(), Direction: "incoming", Payload: payload[start : start+end], Timestamp: time.Now().Add(time.Millisecond), Status: "received"})
		}
	} else if f.declineConsent && strings.Contains(payload, "participation request") {
		f.chatMessages = append(f.chatMessages, chat.Message{PeerID: id.String(), Direction: "incoming", Payload: "no", Timestamp: time.Now().Add(time.Millisecond), Status: "received"})
	}
	f.mu.Unlock()
	return message, nil
}

func (f *assistedCoreFake) ChatHistory(id peer.ID) []chat.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changeGeneration {
		f.snapshot.Network.Generation++
		f.changeGeneration = false
	}
	return append([]chat.Message(nil), f.chatMessages...)
}

func TestRunAssistedWANRequiresBoundedAuthenticatedPeerReplyAndKeepsCurrentPath(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	now := time.Now()
	core := &assistedCoreFake{snapshot: validAssistedSnapshot(target, now), target: target, answerConsent: true}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stage := RunAssistedWAN(ctx, core, target, true)
	if stage.Status != Pass {
		t.Fatalf("assisted check status=%s summary=%q details=%v", stage.Status, stage.Summary, stage.Details)
	}
	for _, want := range []string{"Invite v7 role: responder", "Actual active connection direction: inbound", "Candidate freshness: expired", "Control: PASS", "Ping: PASS", "Application Chat: PASS", "does not test a new inbound dial"} {
		if !strings.Contains(strings.Join(stage.Details, "\n")+"\n"+stage.Summary, want) {
			t.Fatalf("assisted result omitted %q: %+v", want, stage)
		}
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.controlCalls != 1 || core.pingCalls != 1 || len(core.chatPayloads) != 2 {
		t.Fatalf("unexpected bounded diagnostic operations: control=%d ping=%d chat=%d", core.controlCalls, core.pingCalls, len(core.chatPayloads))
	}
	for i, noDial := range core.noDialChecks {
		if !noDial {
			t.Fatalf("operation %d did not carry explicit no-dial context", i)
		}
	}
	if strings.Contains(strings.Join(stage.Details, "\n"), target.String()) || strings.Contains(strings.Join(stage.Details, "\n"), "Connectivity Lab consent ") {
		t.Fatalf("sanitized result contains peer or challenge data: %+v", stage.Details)
	}
}

func TestRunAssistedWANStopsBeforeChecksWhenConsentIsCanceled(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedCoreFake{snapshot: validAssistedSnapshot(target, time.Now()), target: target, requestStarted: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Stage, 1)
	go func() { done <- RunAssistedWAN(ctx, core, target, true) }()
	select {
	case <-core.requestStarted:
	case <-time.After(time.Second):
		t.Fatal("consent request did not start")
	}
	cancel()
	select {
	case stage := <-done:
		if stage.Status != Unknown || !strings.Contains(stage.Summary, "canceled") {
			t.Fatalf("cancellation result=%s %q", stage.Status, stage.Summary)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled consent wait did not return")
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.controlCalls != 0 || core.pingCalls != 0 || len(core.chatPayloads) != 1 {
		t.Fatalf("checks ran before consent or after cancellation: control=%d ping=%d chat=%d", core.controlCalls, core.pingCalls, len(core.chatPayloads))
	}
}

func TestRunAssistedWANStopsWhenRemoteOperatorDeclines(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedCoreFake{snapshot: validAssistedSnapshot(target, time.Now()), target: target, declineConsent: true}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stage := RunAssistedWAN(ctx, core, target, true)
	if stage.Status != NotRun || !strings.Contains(stage.Summary, "declined") {
		t.Fatalf("remote refusal did not end as NOT RUN: %s %q", stage.Status, stage.Summary)
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.controlCalls != 0 || core.pingCalls != 0 || len(core.chatPayloads) != 1 {
		t.Fatalf("diagnostics ran after refusal: Control=%d Ping=%d Chat=%d", core.controlCalls, core.pingCalls, len(core.chatPayloads))
	}
}

func TestRunAssistedWANClassifiesOperatorCancellationDuringControlAsUnknown(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedCoreFake{
		snapshot:       validAssistedSnapshot(target, time.Now()),
		target:         target,
		answerConsent:  true,
		controlStarted: make(chan struct{}),
		controlWait:    make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Stage, 1)
	go func() { done <- RunAssistedWAN(ctx, core, target, true) }()
	select {
	case <-core.controlStarted:
	case <-time.After(time.Second):
		t.Fatal("Control check did not start after authenticated peer consent")
	}
	cancel()
	select {
	case stage := <-done:
		if stage.Status != Unknown || !strings.Contains(stage.Summary, "canceled during Control") {
			t.Fatalf("operator cancellation was misclassified: %s %q", stage.Status, stage.Summary)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled Control check did not return")
	}
}

func TestRunAssistedWANClassifiesPathLossDuringNoDialControlAsInconclusive(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	controlWait := make(chan struct{})
	core := &assistedCoreFake{
		snapshot:               validAssistedSnapshot(target, time.Now()),
		target:                 target,
		answerConsent:          true,
		controlStarted:         make(chan struct{}),
		controlWait:            controlWait,
		controlErr:             errors.New("simulated no-dial stream failure"),
		disconnectOnControlErr: true,
	}
	done := make(chan Stage, 1)
	go func() { done <- RunAssistedWAN(context.Background(), core, target, true) }()
	select {
	case <-core.controlStarted:
	case <-time.After(time.Second):
		t.Fatal("Control check did not start")
	}
	close(controlWait)
	select {
	case stage := <-done:
		if stage.Status != Inconclusive || !strings.Contains(stage.Summary, "connection set changed") {
			t.Fatalf("path loss was classified as a network FAIL: %s %q", stage.Status, stage.Summary)
		}
	case <-time.After(time.Second):
		t.Fatal("path-loss check did not finish")
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.pingCalls != 0 || len(core.chatPayloads) != 1 {
		t.Fatalf("checks continued after the no-dial path disappeared: Ping=%d Chat=%d", core.pingCalls, len(core.chatPayloads))
	}
}

func TestRunAssistedWANRejectsChangedNetworkGeneration(t *testing.T) {
	target := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedCoreFake{snapshot: validAssistedSnapshot(target, time.Now()), target: target, answerConsent: true, changeGeneration: true}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stage := RunAssistedWAN(ctx, core, target, true)
	if stage.Status != Inconclusive || !strings.Contains(stage.Summary, "generation changed") {
		t.Fatalf("network-generation change was not classified as inconclusive: %+v", stage)
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.controlCalls != 0 || core.pingCalls != 0 {
		t.Fatalf("network probes continued after generation changed: control=%d ping=%d", core.controlCalls, core.pingCalls)
	}
}

func validAssistedSnapshot(target peer.ID, now time.Time) node.Snapshot {
	return node.Snapshot{
		Network: node.NetworkStatus{Generation: 7},
		KnownPeers: []node.PeerSummary{{PeerID: target, Connected: true, ActiveConnections: []node.PeerConnectionSummary{{
			ConnectionType: "Direct", Transport: "QUIC", Direction: "inbound", Opened: now.Add(-time.Minute),
		}}}},
		InteractiveSessions: []invite.InteractiveSession{{
			ID: "local-session-id", ProtocolVersion: invite.InteractiveSessionV7Schema, PeerID: target.String(), Direction: "responder",
			AuthorizationState: "invite consent confirmed locally", ProofState: "response verified locally",
			ExpiresAt: now.Add(time.Minute), CandidateFreshUntil: now.Add(-time.Minute),
		}},
	}
}

func ExampleAssistedWANPrerequisite() {
	var snapshot node.Snapshot
	_, ready, reason := AssistedWANPrerequisite(snapshot, "", time.Now())
	fmt.Println(ready, strings.Contains(reason, "Select a peer"))
	// Output: false true
}
