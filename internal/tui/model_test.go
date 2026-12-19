package tui

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/networkclock"
	"github.com/pornaul/pornaul/internal/node"
	"github.com/pornaul/pornaul/internal/portmapping"
)

func setTestUserConfigDir(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	t.Setenv("APPDATA", configDir)
}

type fakeCore struct {
	snapshot    node.Snapshot
	events      chan node.Event
	pings       []peer.ID
	rtt         time.Duration
	err         error
	connects    []peer.ID
	entries     []string
	imported    []string
	exportable  []string
	roleChanges []string
	stunProbes  []peer.ID
	coordinates []peer.ID
}

type advancedInviteFakeCore struct {
	*fakeCore
	generated config.AdvancedInvite
	imported  []config.AdvancedInvite
	importErr error
}

type interactiveInviteFakeCore struct {
	*fakeCore
	inviteURI     string
	acceptURI     string
	confirmURI    string
	accepted      []string
	confirmed     []string
	reviewed      []string
	started       []string
	startSessions []string
	cancelled     []string
}

type candidateUpdateFakeCore struct {
	*fakeCore
	token        string
	refreshedIDs []string
}

type legacyCandidateUpdateFakeCore struct {
	*fakeCore
	applied []string
	err     error
}

func (f *legacyCandidateUpdateFakeCore) ApplyInteractiveCandidateUpdateV2(raw string) (invite.InteractiveSession, error) {
	f.applied = append(f.applied, raw)
	return invite.InteractiveSession{}, f.err
}

type interactiveInviteV2FakeCore struct {
	*interactiveInviteFakeCore
	createdURI string
	acceptURI  string
	connectURI string
	acceptedV2 []string
	importedV2 []string
}

type interactiveInviteV3FakeCore struct {
	*fakeCore
	responder      peer.ID
	createdToken   string
	acceptToken    string
	updateToken    string
	imported       []string
	accepted       []string
	importedAccept []string
	confirmed      []peer.ID
	importedUpdate []string
	createdUpdate  []string
	sentUpdate     []string
	approved       []string
	cancelled      []string
}

type interactiveInviteV4FakeCore struct {
	*fakeCore
	createdToken     string
	acceptToken      string
	inviteSession    invite.InteractiveSession
	acceptSession    invite.InteractiveSession
	connectedSession invite.InteractiveSession
	acceptedBy       []peer.ID
	connectedTo      []peer.ID
}

type interactiveInviteV5FakeCore struct {
	*fakeCore
	createdToken     string
	acceptToken      string
	inviteSession    invite.InteractiveSession
	acceptSession    invite.InteractiveSession
	connectedSession invite.InteractiveSession
	acceptedBy       []peer.ID
	connectedTo      []peer.ID
}

type interactiveInviteV7FakeCore struct {
	*fakeCore
	inviteURI string
	acceptURI string
	updateURI string
	readyURI  string
	created   invite.InteractiveSession
	processed []string
	confirmed []peer.ID
	response  invite.InteractiveSession
}

func (f *interactiveInviteV7FakeCore) CreateInteractiveInviteV7(context.Context) (string, invite.InteractiveSession, error) {
	return f.inviteURI, f.created, nil
}
func (f *interactiveInviteV7FakeCore) InteractiveV7ExpectedPeer(raw string) (peer.ID, error) {
	switch invite.InteractiveV7URIType(raw) {
	case "invite":
		value, err := invite.ParseInteractiveInviteV7URI(raw)
		if err != nil {
			return "", err
		}
		return peer.Decode(value.Core.Initiator)
	case "accept":
		value, err := invite.ParseInteractiveAcceptV7URI(raw, f.inviteURI)
		if err != nil {
			return "", err
		}
		return peer.Decode(value.Core.Responder)
	default:
		return "", errors.New("v7 follow-up does not request identity review")
	}
}
func (f *interactiveInviteV7FakeCore) ProcessInteractiveInviteV7(_ context.Context, raw string, confirmed peer.ID) (string, invite.InteractiveSession, error) {
	f.processed = append(f.processed, raw)
	f.confirmed = append(f.confirmed, confirmed)
	switch invite.InteractiveV7URIType(raw) {
	case "invite":
		return f.acceptURI, f.response, nil
	case "accept":
		return f.updateURI, f.response, nil
	case "update":
		return f.readyURI, f.response, nil
	case "ready":
		return "prnlconnect://session/v7/ready/QUI", f.response, nil
	default:
		return "", invite.InteractiveSession{}, errors.New("unexpected v7 kind")
	}
}

func (f *interactiveInviteV5FakeCore) CreateInteractiveInviteV5(context.Context) (string, invite.InteractiveSession, error) {
	return f.createdToken, f.inviteSession, nil
}
func (f *interactiveInviteV5FakeCore) AcceptInteractiveInviteV5(_ context.Context, _ string, id peer.ID) (string, invite.InteractiveSession, error) {
	f.acceptedBy = append(f.acceptedBy, id)
	return f.acceptToken, f.acceptSession, nil
}
func (f *interactiveInviteV5FakeCore) ConnectInteractiveInviteV5(_ context.Context, _ string, id peer.ID) (invite.InteractiveSession, error) {
	f.connectedTo = append(f.connectedTo, id)
	return f.connectedSession, nil
}
func (f *interactiveInviteV5FakeCore) CreateInteractiveInviteV6(context.Context) (string, invite.InteractiveSession, error) {
	return f.createdToken, f.inviteSession, nil
}
func (f *interactiveInviteV5FakeCore) AcceptInteractiveInviteV6(_ context.Context, _ string, id peer.ID) (string, invite.InteractiveSession, error) {
	f.acceptedBy = append(f.acceptedBy, id)
	return f.acceptToken, f.acceptSession, nil
}
func (f *interactiveInviteV5FakeCore) ConnectInteractiveInviteV6(_ context.Context, _ string, id peer.ID) (invite.InteractiveSession, error) {
	f.connectedTo = append(f.connectedTo, id)
	return f.connectedSession, nil
}

func (f *interactiveInviteV4FakeCore) CreateInteractiveInviteV4(context.Context) (string, invite.InteractiveSession, error) {
	return f.createdToken, f.inviteSession, nil
}
func (f *interactiveInviteV4FakeCore) AcceptInteractiveInviteV4(_ context.Context, _ string, id peer.ID) (string, invite.InteractiveSession, error) {
	f.acceptedBy = append(f.acceptedBy, id)
	return f.acceptToken, f.acceptSession, nil
}
func (f *interactiveInviteV4FakeCore) ConnectInteractiveInviteV4(_ context.Context, _ string, id peer.ID) (invite.InteractiveSession, error) {
	f.connectedTo = append(f.connectedTo, id)
	return f.connectedSession, nil
}

func (f *interactiveInviteV3FakeCore) CancelInteractiveSession(id string) bool {
	f.cancelled = append(f.cancelled, id)
	return true
}

func (f *interactiveInviteV3FakeCore) CreateInteractiveInviteV3(_ context.Context, expected string) (string, invite.InteractiveSession, error) {
	return f.createdToken, invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, PeerID: expected, Direction: "initiator", State: "awaiting v3 accept", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) ImportInteractiveInviteV3(raw string) (invite.InteractiveSession, error) {
	f.imported = append(f.imported, raw)
	return invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, PeerID: f.responder.String(), Direction: "responder", State: "pending explicit accept", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) AcceptInteractiveInviteV3(context.Context, string) (string, invite.InteractiveSession, error) {
	f.accepted = append(f.accepted, "v3-session")
	return f.acceptToken, invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, Direction: "responder", State: "accepted · bounded checks pending", Transport: "quic", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) ImportInteractiveAcceptV3(_ context.Context, raw string) (invite.InteractiveSession, error) {
	f.importedAccept = append(f.importedAccept, raw)
	return invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, PeerID: f.responder.String(), Direction: "initiator", State: "awaiting responder identity confirmation", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) ConfirmInteractiveInviteV3Responder(_ context.Context, _ string, id peer.ID) (invite.InteractiveSession, error) {
	f.confirmed = append(f.confirmed, id)
	return invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, PeerID: id.String(), State: "accepted · bounded checks pending", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) CreateInteractiveCandidateUpdateV3(_ context.Context, id string) (string, invite.InteractiveSession, error) {
	f.createdUpdate = append(f.createdUpdate, id)
	return f.updateToken, invite.InteractiveSession{ID: id, ProtocolVersion: invite.InteractiveSessionV3Schema, State: "bounded connectivity checks", CandidateSequence: 1, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) ImportInteractiveCandidateUpdateV3(raw string) (invite.InteractiveSession, error) {
	f.importedUpdate = append(f.importedUpdate, raw)
	return invite.InteractiveSession{ID: "v3-session", ProtocolVersion: invite.InteractiveSessionV3Schema, State: "candidate update awaiting local consent", CandidateSequence: 2, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) SendInteractiveCandidateUpdateV3(_ context.Context, id string) (invite.InteractiveSession, error) {
	f.sentUpdate = append(f.sentUpdate, id)
	return invite.InteractiveSession{ID: id, ProtocolVersion: invite.InteractiveSessionV3Schema, State: "candidate update sent", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV3FakeCore) ApproveInteractiveCandidateUpdateV3(_ context.Context, id string) (invite.InteractiveSession, error) {
	f.approved = append(f.approved, id)
	return invite.InteractiveSession{ID: id, ProtocolVersion: invite.InteractiveSessionV3Schema, State: "candidate update approved · bounded checks pending", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (f *interactiveInviteV2FakeCore) CreateInteractiveInviteV2(context.Context) (string, invite.InteractiveSession, error) {
	return f.createdURI, invite.InteractiveSession{ID: "session-v2", State: "awaiting accept", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV2FakeCore) AcceptInteractiveInviteV2(_ context.Context, raw string) (string, invite.InteractiveSession, error) {
	f.acceptedV2 = append(f.acceptedV2, raw)
	return f.acceptURI, invite.InteractiveSession{ID: "session-v2", State: "awaiting initiator response", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *interactiveInviteV2FakeCore) ImportInteractiveAcceptV2(_ context.Context, raw string) (string, invite.InteractiveSession, error) {
	f.importedV2 = append(f.importedV2, raw)
	return f.connectURI, invite.InteractiveSession{ID: "session-v2", State: "checking direct candidates", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

type chatFakeCore struct {
	*fakeCore
	chatSendErr       error
	chatConversations []p2pchat.Conversation
	chatHistory       map[peer.ID][]p2pchat.Message
	chatEvents        chan p2pchat.Event
	chatSent          []struct {
		peerID  peer.ID
		payload string
	}
}

func (f *chatFakeCore) SendChat(_ context.Context, id peer.ID, payload string) (p2pchat.Message, error) {
	f.chatSent = append(f.chatSent, struct {
		peerID  peer.ID
		payload string
	}{id, payload})
	if f.chatSendErr != nil {
		return p2pchat.Message{}, f.chatSendErr
	}
	return p2pchat.Message{ID: "0123456789abcdef0123456789abcdef", PeerID: id.String(), Direction: "outgoing", Payload: payload, Timestamp: time.Now(), Status: "delivered"}, nil
}
func (f *chatFakeCore) ChatConversations() []p2pchat.Conversation {
	return append([]p2pchat.Conversation(nil), f.chatConversations...)
}
func (f *chatFakeCore) ChatHistory(id peer.ID) []p2pchat.Message {
	return append([]p2pchat.Message(nil), f.chatHistory[id]...)
}
func (f *chatFakeCore) MarkChatRead(id peer.ID) {
	for i := range f.chatConversations {
		if f.chatConversations[i].PeerID == id.String() {
			f.chatConversations[i].Unread = 0
		}
	}
}
func (f *chatFakeCore) ChatEvents() <-chan p2pchat.Event { return f.chatEvents }

func (f *candidateUpdateFakeCore) RefreshInteractiveSessionV2(_ context.Context, id string) (string, invite.InteractiveSession, error) {
	f.refreshedIDs = append(f.refreshedIDs, id)
	return f.token, invite.InteractiveSession{ID: id, CandidateSequence: 2, State: "awaiting candidate update delivery"}, nil
}

func (f *interactiveInviteFakeCore) CreateInteractiveInvite() (string, invite.InteractiveSession, error) {
	return f.inviteURI, invite.InteractiveSession{ID: "session-01", PeerID: testPeerIDString(f), State: "awaiting accept", CandidateCount: 2, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (f *interactiveInviteFakeCore) AcceptInteractiveInvite(raw string) (string, invite.InteractiveSession, error) {
	f.accepted = append(f.accepted, raw)
	return f.acceptURI, invite.InteractiveSession{ID: "session-01", PeerID: "peer-a", State: "awaiting confirm", CandidateCount: 3, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (f *interactiveInviteFakeCore) ConfirmInteractiveAccept(raw string) (string, invite.InteractiveSession, error) {
	f.confirmed = append(f.confirmed, raw)
	return f.confirmURI, invite.InteractiveSession{ID: "session-01", PeerID: "peer-b", State: "ready to connect", CandidateCount: 3, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (f *interactiveInviteFakeCore) ReviewInteractiveConfirm(raw string) (invite.InteractiveConfirm, invite.InteractiveSession, error) {
	f.reviewed = append(f.reviewed, raw)
	return invite.InteractiveConfirm{SessionID: "session-01", Initiator: "peer-a", Responder: "peer-b", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), Invite: invite.InteractiveInvite{State: invite.InteractiveCandidateState{PeerID: "peer-a", Candidates: []invite.InviteCandidate{{Transport: "quic-v1", Family: "ipv4", Claim: "observed-unverified", Multiaddr: "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/peer-a"}}}}}, invite.InteractiveSession{ID: "session-01", PeerID: "peer-a", State: "awaiting local confirmation", CandidateCount: 2, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (f *interactiveInviteFakeCore) StartInteractiveConnection(_ context.Context, raw string) (invite.InteractiveSession, error) {
	f.started = append(f.started, raw)
	return invite.InteractiveSession{ID: "session-01", PeerID: "peer-a", State: "connected direct", Transport: "libp2p-quic-v1"}, nil
}
func (f *interactiveInviteFakeCore) StartInteractiveSession(_ context.Context, id string) (invite.InteractiveSession, error) {
	f.startSessions = append(f.startSessions, id)
	return invite.InteractiveSession{ID: id, PeerID: "peer-b", State: "connected direct", Transport: "libp2p-quic-v1"}, nil
}
func (f *interactiveInviteFakeCore) CancelInteractiveSession(id string) bool {
	f.cancelled = append(f.cancelled, id)
	return true
}

func testPeerIDString(f *interactiveInviteFakeCore) string { return f.snapshot.PeerID.String() }

func (f *advancedInviteFakeCore) CreateAdvancedInvite() (config.AdvancedInvite, error) {
	return f.generated, nil
}

func (f *advancedInviteFakeCore) AddAdvancedInvite(value config.AdvancedInvite) error {
	f.imported = append(f.imported, value)
	return f.importErr
}

type fakeClipboard struct {
	value string
	err   error
}

func (f *fakeClipboard) Copy(_ context.Context, value string) (string, error) {
	f.value = value
	return "test clipboard", f.err
}

func (f *fakeClipboard) Paste(context.Context) (string, error) { return f.value, f.err }

func (f *fakeCore) Snapshot() node.Snapshot   { return f.snapshot }
func (f *fakeCore) Events() <-chan node.Event { return f.events }
func (f *fakeCore) Ping(_ context.Context, id peer.ID) (time.Duration, error) {
	f.pings = append(f.pings, id)
	return f.rtt, f.err
}
func (f *fakeCore) Connect(_ context.Context, id peer.ID) error {
	f.connects = append(f.connects, id)
	return f.err
}
func (f *fakeCore) AddEntryPoint(_ context.Context, address string) error {
	f.entries = append(f.entries, address)
	return f.err
}
func (f *fakeCore) AddEntryPoints(addresses []string) error {
	f.imported = append(f.imported, addresses...)
	return f.err
}
func (f *fakeCore) ExportableEntryPoints() []string { return append([]string(nil), f.exportable...) }
func (f *fakeCore) EnableRole(_ context.Context, role string) error {
	f.roleChanges = append(f.roleChanges, "+"+role)
	if f.err != nil {
		return f.err
	}
	if !slices.Contains(f.snapshot.Roles, role) {
		f.snapshot.Roles = append(f.snapshot.Roles, role)
	}
	if role == "bootstrap" {
		f.snapshot.Mode = "bootstrap"
	}
	f.snapshot.ControlRevision++
	return nil
}
func (f *fakeCore) DisableRole(_ context.Context, role string) error {
	f.roleChanges = append(f.roleChanges, "-"+role)
	if f.err != nil {
		return f.err
	}
	f.snapshot.Roles = slices.DeleteFunc(f.snapshot.Roles, func(value string) bool { return value == role })
	if role == "bootstrap" {
		f.snapshot.Mode = "peer"
	}
	f.snapshot.ControlRevision++
	return nil
}

func (f *fakeCore) SetRelayMode(_ context.Context, mode string) error {
	f.roleChanges = append(f.roleChanges, "relay:"+mode)
	if f.err != nil {
		return f.err
	}
	f.snapshot.Relay.Mode = mode
	if mode == "enabled" {
		if !slices.Contains(f.snapshot.Roles, "relay") {
			f.snapshot.Roles = append(f.snapshot.Roles, "relay")
		}
	} else if mode == "disabled" {
		f.snapshot.Roles = slices.DeleteFunc(f.snapshot.Roles, func(value string) bool { return value == "relay" })
	}
	return nil
}

func (f *fakeCore) SetSTUNMode(_ context.Context, mode string) error {
	f.roleChanges = append(f.roleChanges, "stun:"+mode)
	if f.err != nil {
		return f.err
	}
	f.snapshot.STUN.Mode = mode
	return nil
}

func (f *fakeCore) ProbeSTUNPeer(_ context.Context, id peer.ID) (node.STUNObservation, error) {
	f.stunProbes = append(f.stunProbes, id)
	return node.STUNObservation{Provider: id.String(), Endpoint: "198.51.100.1:4000", RTT: time.Millisecond}, f.err
}

func (f *fakeCore) CoordinatePeer(_ context.Context, id peer.ID) (coordination.Session, error) {
	f.coordinates = append(f.coordinates, id)
	return coordination.Session{Peer: id.String(), State: coordination.StateScheduled}, f.err
}

func TestChatTabSeparatesComposerFromGlobalShortcuts(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	base := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Direct"})
	fake := &chatFakeCore{fakeCore: base, chatConversations: []p2pchat.Conversation{{PeerID: remoteID.String(), Unread: 2}}, chatHistory: map[peer.ID][]p2pchat.Message{remoteID: {{ID: "a", PeerID: remoteID.String(), Direction: "incoming", Payload: "ANSI \x1b[31m雪\x1b[0m", Timestamp: time.Now(), Status: "received"}}}, chatEvents: make(chan p2pchat.Event, 1)}
	m := newModel(context.Background(), fake, "0.5.14.3")
	m.setTab(tabChat)
	m.selectedChatPeer = remoteID

	_, _ = m.handleKey(press('p', "p"))
	_, _ = m.handleKey(press('a', "a"))
	_, _ = m.handleKey(press('c', "c"))
	if len(base.pings) != 0 || len(base.connects) != 0 {
		t.Fatal("Chat tab printable keys triggered global network shortcuts")
	}

	updated, _ := m.handleKey(press(tea.KeyEnter, ""))
	m = updated.(model)
	if !m.chatDialogOpen || fake.chatConversations[0].Unread != 0 {
		t.Fatal("Enter did not open the conversation and clear unread count")
	}
	updated, _ = m.handleKey(press(tea.KeyEnter, ""))
	m = updated.(model)
	if !m.chatComposer {
		t.Fatal("second Enter did not open the message composer")
	}
	updated, _ = m.handleKey(press('p', "п"))
	m = updated.(model)
	updated, _ = m.handleKey(press('r', "р"))
	m = updated.(model)
	updated, _ = m.Update(tea.PasteMsg{Content: "ивет · Hola · hello"})
	m = updated.(model)
	if got := m.chatInput.String(); got != "привет · Hola · hello" {
		t.Fatalf("Unicode text/paste changed: %q", got)
	}
	updated, command := m.handleKey(press(tea.KeyEnter, ""))
	m = updated.(model)
	if command == nil {
		t.Fatal("Enter did not start the send operation")
	}
	result := command()
	updated, _ = m.Update(result)
	m = updated.(model)
	if len(fake.chatSent) != 1 || fake.chatSent[0].payload != "привет · Hola · hello" || m.chatNotice != "Delivered · application ACK received" {
		t.Fatalf("chat send state: sent=%+v notice=%q", fake.chatSent, m.chatNotice)
	}
	view := ansiEscapePattern.ReplaceAllString(m.View().Content, "")
	if strings.Contains(view, "\x1b") || !strings.Contains(view, "�[31m") || !strings.Contains(view, "雪") {
		t.Fatalf("remote ANSI sequence was not made safe for display: %q", view)
	}
	if len(m.output) != 0 {
		t.Fatalf("chat payload/status leaked to ordinary command output: %v", m.output)
	}
}

func TestChatPeerSelectionEscapeAndFailedSend(t *testing.T) {
	localID, firstID, secondID := testPeerID(t), testPeerID(t), testPeerID(t)
	base := testCore(localID)
	fake := &chatFakeCore{
		fakeCore:          base,
		chatConversations: []p2pchat.Conversation{{PeerID: firstID.String()}, {PeerID: secondID.String()}},
		chatHistory:       map[peer.ID][]p2pchat.Message{},
		chatEvents:        make(chan p2pchat.Event, 1),
		chatSendErr:       errors.New("peer is disconnected"),
	}
	m := newModel(context.Background(), fake, "0.5.14.3")
	m.setTab(tabChat)
	m.selectedChatPeer = firstID
	updated, _ := m.handleChatKey(press(tea.KeyDown, "").Key())
	m = updated.(model)
	if m.selectedChatPeer != secondID {
		t.Fatal("Down did not select the next chat participant")
	}
	updated, _ = m.handleChatKey(press(tea.KeyEnter, "").Key())
	m = updated.(model)
	updated, _ = m.handleChatKey(press(tea.KeyEnter, "").Key())
	m = updated.(model)
	m.chatInput.Set("не отправлять")
	updated, _ = m.handleChatKey(press(tea.KeyEscape, "").Key())
	m = updated.(model)
	if m.chatComposer || len(fake.chatSent) != 0 || m.chatInput.String() != "" {
		t.Fatal("Escape did not cancel composition")
	}
	updated, _ = m.handleChatKey(press(tea.KeyEnter, "").Key())
	m = updated.(model)
	m.chatInput.Set("привет")
	updated, command := m.handleChatKey(press(tea.KeyEnter, "").Key())
	m = updated.(model)
	if command == nil {
		t.Fatal("message send was not started")
	}
	updated, _ = m.Update(command())
	m = updated.(model)
	if m.chatNotice != "Failed · peer is disconnected" || len(fake.chatSent) != 1 || fake.chatSent[0].payload != "привет" {
		t.Fatalf("failed-send state: notice=%q sent=%+v", m.chatNotice, fake.chatSent)
	}
}

func TestPeerNumbersRemainStableAsPeersAreAdded(t *testing.T) {
	localID, firstID, secondID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: firstID}, node.PeerSummary{PeerID: secondID})
	m := newModel(context.Background(), core, "0.2.2")
	firstNumber := m.peerNums[firstID]

	newID := testPeerID(t)
	core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: newID})
	m.refresh()
	if m.peerNums[firstID] != firstNumber {
		t.Fatalf("first peer number changed from %d to %d", firstNumber, m.peerNums[firstID])
	}
	if m.peerNums[newID] != 3 {
		t.Fatalf("new peer number = %d, want 3", m.peerNums[newID])
	}
}

func TestOverviewShowsReachabilityWithoutTreatingListenAsPublic(t *testing.T) {
	core := testCore(testPeerID(t))
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + core.snapshot.PeerID.String()
	core.snapshot.ListenAddresses = []string{address}
	core.snapshot.Reachability = "unknown"
	core.snapshot.IPv4Reachability = "private"
	core.snapshot.IPv6Reachability = "unknown"
	core.snapshot.AddressReachability = []node.AddressReachability{{Address: address, Status: "unknown"}}
	m := newModel(context.Background(), core, "0.5.1")
	view := strings.Join(m.renderOverview(100), "\n")
	for _, expected := range []string{"Network  ", "IPv4 private", "IPv6 unknown", "Participants  0 connected · 0 known"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("overview missing %q: %s", expected, view)
		}
	}
	if strings.Contains(view, "/ip4/127.0.0.1") || strings.Contains(view, core.snapshot.PeerID.String()) || strings.Contains(view, "public") {
		t.Fatalf("Overview exposed an unverified listener as a public endpoint:\n%s", view)
	}
}

func TestReachabilityStatusDistinguishesUnreachableFromUnknown(t *testing.T) {
	if got := reachabilityStyle("unreachable"); !strings.Contains(got, "unreachable") {
		t.Fatalf("address-specific negative AutoNAT result was hidden: %q", got)
	}
	if got := reachabilityStyle("unknown"); !strings.Contains(got, "unknown") {
		t.Fatalf("unknown reachability was hidden: %q", got)
	}
}

func TestPeerAddressSelectionDoesNotPromoteLocalEndpoints(t *testing.T) {
	info := node.PeerSummary{AddressDetails: []node.PeerAddressSummary{
		{Address: "/ip4/192.168.1.20/tcp/4001", Status: "local hint · unverified"},
		{Address: "/ip4/127.0.0.1/tcp/4001", Status: "local hint · unverified"},
	}}
	if got := preferredPeerAddress(info); got != "address unavailable" {
		t.Fatalf("local hint became the primary address: %q", got)
	}
	info.AddressDetails = append(info.AddressDetails, node.PeerAddressSummary{Address: "/ip4/198.51.100.8/udp/45000/quic-v1", Status: "candidate · unverified"})
	if got := preferredPeerAddress(info); got != "/ip4/198.51.100.8/udp/45000/quic-v1" {
		t.Fatalf("unverified public-looking candidate was not preferred: %q", got)
	}
	if got := preferredPeerAddressStatus(info); got != "candidate · unverified" {
		t.Fatalf("candidate status was lost: %q", got)
	}
}

func TestOverviewSeparatesBoundObservedAndAdvertisedAddresses(t *testing.T) {
	core := testCore(testPeerID(t))
	listen := "/ip4/192.168.1.10/tcp/4001/p2p/" + core.snapshot.PeerID.String()
	observed := "/ip4/1.1.1.1/tcp/50000"
	advertised := "/ip4/1.1.1.1/tcp/4001/p2p/" + core.snapshot.PeerID.String()
	core.snapshot.ListeningAddresses = []string{listen}
	core.snapshot.ListenAddresses = []string{advertised}
	core.snapshot.ObservedExternalAddresses = []node.ObservedExternalAddress{{
		Address: observed, SourcePeerID: testPeerID(t).String(), Scope: "global-looking", Status: "observed · unconfirmed", LastObserved: time.Now(),
	}}
	core.snapshot.AdvertisedAddresses = []node.AddressReachability{{Address: advertised, Status: "unconfirmed", Source: "libp2p advertised"}}
	core.snapshot.PortMapping = portmapping.Snapshot{
		Mode: "enabled", GatewayStatus: "active", Protocol: "NAT-PMP", ActiveMappings: 1,
		Mappings: []portmapping.MappingSnapshot{{Protocol: "udp", Internal: "192.168.1.10:4001/UDP", External: "203.0.113.7:4001", Status: "mapped · unverified", ExpiresAt: time.Now().Add(time.Hour)}},
	}
	m := newModel(context.Background(), core, "0.5.0")
	view := strings.Join(m.renderOverview(120), "\n")
	for _, hidden := range []string{listen, observed, "global-looking", advertised, "NAT-PMP", "mapped · unverified"} {
		if strings.Contains(view, hidden) {
			t.Fatalf("Overview included technical address detail %q:\n%s", hidden, view)
		}
	}
	if len(m.status.ListeningAddresses) != 1 || len(m.status.ObservedExternalAddresses) != 1 || len(m.status.AdvertisedAddresses) != 1 || m.status.PortMapping.ActiveMappings != 1 {
		t.Fatal("overview cleanup altered the network Snapshot diagnostics")
	}
}

func TestOverviewScrollsOnShortTerminal(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.0")
	m.width = 80
	m.height = 18
	if m.overviewScroll != 0 {
		t.Fatal("initial overview scroll should be at the top")
	}
	sendKey(&m, press(tea.KeyPgDown, ""))
	if m.overviewScroll != 0 {
		t.Fatal("concise Overview scrolled despite fitting in a short terminal")
	}
	resizeTopologyModelForOverview := func(width, height int) {
		m.width, m.height = width, height
	}
	resizeTopologyModelForOverview(80, 18)
	if len(m.View().Content) == 0 || len(strings.Split(m.View().Content, "\n")) > m.height {
		t.Fatal("short terminal Overview exceeded the terminal height")
	}
}

func TestRelaySettingsAndRelayedPeerDisplay(t *testing.T) {
	peerID := testPeerID(t)
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: peerID, Connected: true, ConnectionType: "Relayed"})
	m := newModel(context.Background(), core, "0.5.2")
	m.selectedSetting = 2
	command := m.toggleSelectedRole()
	if command == nil {
		t.Fatal("Relay toggle did not start")
	}
	result, ok := command().(roleResultMsg)
	if !ok || result.role != "relay" || result.err != nil || !slices.Contains(core.snapshot.Roles, "relay") {
		t.Fatalf("Relay toggle result: %+v", result)
	}
	m.refresh()
	if !strings.Contains(strings.Join(m.renderPeerTable(100), "\n"), "relayed") || !strings.Contains(strings.Join(m.renderSettings(100), "\n"), "Relay") {
		t.Fatal("Relay state is absent from TUI snapshots")
	}
}

func TestRelaySettingsCyclesPolicyModes(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.Relay.Mode = "auto"
	m := newModel(context.Background(), core, "0.5.4")
	m.selectedSetting = 2
	for _, want := range []string{"enabled", "disabled", "auto"} {
		cmd := m.toggleSelectedRole()
		if cmd == nil {
			t.Fatal("Relay mode change was not scheduled")
		}
		updated, _ := m.Update(cmd())
		m = updated.(model)
		if m.status.Relay.Mode != want {
			t.Fatalf("Relay mode = %q, want %q", m.status.Relay.Mode, want)
		}
	}
}

func TestHolePunchSnapshotAndMixedConnections(t *testing.T) {
	id := testPeerID(t)
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: id, Connected: true, ConnectionType: "Direct + Relayed", DirectConnections: 1, RelayedConnections: 1, UpgradeStatus: "DCUtR succeeded"})
	core.snapshot.HolePunch = node.HolePunchSnapshot{Enabled: true, Attempts: 2, Successes: 1, Failures: 1, SetupFailures: 1, CandidateUnavailable: 1, DirectDialSuccesses: 1, DirectDialFailures: 2}
	m := newModel(context.Background(), core, "0.5.3")
	overview := strings.Join(m.renderOverview(100), "\n")
	if !strings.Contains(overview, "1 connected") || strings.Contains(overview, "Hole Punching") {
		t.Fatalf("Overview is not concise or misreports participant count:\n%s", overview)
	}
	if peerTable := strings.Join(m.renderPeerTable(100), "\n"); !strings.Contains(peerTable, "mixed") {
		t.Fatalf("peer table lost mixed connection state: %s", peerTable)
	}
	if details := strings.Join(m.renderPeerDetails(100, id), "\n"); !strings.Contains(details, "1 direct · 1 relayed") {
		t.Fatalf("peer details lost direct/relay facts: %s", details)
	}
	if m.status.HolePunch.Attempts != 2 || m.status.HolePunch.Successes != 1 {
		t.Fatal("hiding diagnostic counters altered the Snapshot")
	}
	setupEvent := formatEvent(time.Now(), node.Event{Kind: "hole-punch-candidate-unavailable", Err: errors.New("no public addresses")})
	if !strings.Contains(setupEvent, "candidate unavailable") || !strings.Contains(setupEvent, "no public addresses") {
		t.Fatalf("candidate diagnostic event is unclear: %s", setupEvent)
	}
}

func TestRelayCapacityAndRestartRequirementDisplayed(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.Relay = node.RelaySnapshot{
		ServiceStatus: "active · reservation verified", Reservations: 1, Circuits: 2,
		RejectedReservations: 3, RejectedCircuits: 4, LastRejection: "global circuit admission limit reached",
		Limits:    node.RelayLimits{MaxReservations: 5, MaxCircuits: 6, MaxCircuitsPerPeer: 2, ReservationTTL: time.Hour},
		Resources: node.RelayResourceSnapshot{Available: true, Connections: 7, ConnectionLimit: 40, Streams: 8, StreamLimit: 80, MemoryBytes: 2 << 20, MemoryLimit: 64 << 20},
	}
	m := newModel(context.Background(), core, "0.5.4", config.Config{PortMappingMode: "disabled", EnableLANDiscovery: true})
	overview := strings.Join(m.renderOverview(100), "\n")
	settings := strings.Join(m.renderSettings(100), "\n")
	for _, detail := range []string{"1/5", "3 reservations", "4 circuits", "global circuit admission limit reached", "7/40 connections"} {
		if strings.Contains(overview, detail) {
			t.Fatalf("Overview leaked detailed resource diagnostics %q:\n%s", detail, overview)
		}
	}
	if !strings.Contains(overview, "2/6 circuits") || strings.Contains(settings, "6 total · 2 per peer") || strings.Contains(settings, "Identity file") {
		t.Fatalf("Settings should keep the main view concise while retaining Overview capacity: overview=%s settings=%s", overview, settings)
	}
	m.setTab(tabSettings)
	sendKey(&m, press('D', ""))
	if !m.settingsDetails {
		t.Fatal("D with a printable key code and empty Text did not open technical Settings details")
	}
	settings = strings.Join(m.renderSettings(100), "\n")
	for _, value := range []string{"RESTART TO CHANGE", "6 total · 2 per peer", "1h0m0s", "Port Mapping · disabled · restart required", "LAN Discovery · enabled · restart required"} {
		if !strings.Contains(settings, value) {
			t.Fatalf("settings missing %q: %s", value, settings)
		}
	}
	if m.settingsScroll != 0 {
		t.Fatal("Settings detail scroll should start at the top")
	}
	sendKey(&m, press(tea.KeyPgDown, ""))
	if m.settingsScroll == 0 {
		t.Fatal("PgDn did not scroll expanded Settings details")
	}
}

func TestOverviewSeparatesLocalRelayServiceFromInboundClientReservation(t *testing.T) {
	tests := []struct {
		name   string
		client node.RelayClientSnapshot
		want   string
	}{
		{name: "unknown before active state", client: node.RelayClientSnapshot{Status: "unknown", Reason: "active AutoRelay reservation state is not verified yet"}, want: "Unknown · active AutoRelay reservation state is not verified yet"},
		{name: "no client reservation", client: node.RelayClientSnapshot{Status: "unavailable", Reason: "no active client reservation is confirmed"}, want: "Unavailable · no active client reservation is confirmed"},
		{name: "eligible client reservation", client: node.RelayClientSnapshot{Status: "ready", ActiveReservations: 1, EligibleReservations: 1, CandidateAddresses: 2}, want: "Ready · 1 active reservation(s) · 2 eligible address(es)"},
		{name: "public path does not imply relay failure", client: node.RelayClientSnapshot{Status: "not-required", Reason: "public reachability is confirmed; AutoRelay is not required for inbound attempts"}, want: "Not required · public reachability confirmed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			core := testCore(testPeerID(t))
			core.snapshot.Relay = node.RelaySnapshot{ServiceStatus: "active · unverified", Reservations: 3, Circuits: 1,
				Limits: node.RelayLimits{MaxCircuits: 8}, Client: test.client}
			m := newModel(context.Background(), core, "0.5.15")
			overview := strings.Join(m.renderOverview(120), "\n")
			if !strings.Contains(overview, "Relay  active · unverified · 3 reservations · 1/8 circuits") {
				t.Fatalf("service-side Relay counter changed meaning: %s", overview)
			}
			if !strings.Contains(overview, "Inbound via Relay  "+test.want) {
				t.Fatalf("client-side Relay status missing %q: %s", test.want, overview)
			}
		})
	}
}

func TestSettingsExplainsStartupOnlyChanges(t *testing.T) {
	setTestUserConfigDir(t)
	core := testCore(testPeerID(t))
	profileConfig := config.Config{Profile: "local", IdentityPath: filepath.Join(t.TempDir(), "id.key"), ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, PortMappingMode: "disabled", EnableLANDiscovery: true}
	if err := config.SaveLastRun(profileConfig); err != nil {
		t.Fatal(err)
	}
	m := newModel(context.Background(), core, "0.5.16.2", profileConfig)
	m.setTab(tabSettings)
	settings := strings.Join(m.renderSettings(120), "\n")
	for _, value := range []string{"Port Mapping · disabled", "LAN Discovery · enabled", "External STUN · auto", "M switches profile"} {
		if !strings.Contains(settings, value) {
			t.Fatalf("Settings omitted %q:\n%s", value, settings)
		}
	}
	m.selectedSetting = 7
	m.toggleSelectedRole()
	if !m.restartPrompt || m.settings.PortMappingMode != "enabled" {
		t.Fatalf("startup-only change did not stage a value and request confirmation: %+v", m)
	}
	if !strings.Contains(strings.Join(m.renderSettings(120), "\n"), "Restart Core?") {
		t.Fatal("Settings did not show the restart confirmation instructions")
	}
	_, cmd := m.handleKey(press('y', "y"))
	if !m.restartCore {
		t.Fatal("confirmed startup-only change did not request a Core restart")
	}
	if cmd == nil {
		t.Fatal("confirmed restart did not close the TUI")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("confirmed restart command did not return a quit message")
	}
	restored, found, err := config.LoadProfile("local")
	if err != nil || !found || restored.PortMappingMode != "enabled" {
		t.Fatalf("confirmed setting was not saved to the selected profile: found=%t cfg=%+v err=%v", found, restored, err)
	}
}

func TestRelayPolicyChangeClearsLegacyEnabledFlag(t *testing.T) {
	setTestUserConfigDir(t)
	settings := config.Config{Profile: "relay", IdentityPath: filepath.Join(t.TempDir(), "id.key"), ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, Relay: true, RelayMode: "enabled"}
	if err := config.SaveLastRun(settings); err != nil {
		t.Fatal(err)
	}
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.16.2", settings)
	updated, _ := m.Update(roleResultMsg{role: "relay", mode: "disabled"})
	m = updated.(model)
	if m.settings.RelayMode != "disabled" || m.settings.Relay {
		t.Fatalf("Relay legacy flag conflicts with updated policy: mode=%q enabled=%t", m.settings.RelayMode, m.settings.Relay)
	}
	restored, found, err := config.LoadProfile("relay")
	if err != nil || !found || restored.RelayMode != "disabled" || restored.Relay {
		t.Fatalf("Relay policy was not persisted consistently: found=%t cfg=%+v err=%v", found, restored, err)
	}
}

func TestStartupOnlySettingsCanCancelRestartAndMReturnsToProfileChooser(t *testing.T) {
	settings := config.Config{Profile: "local", PortMappingMode: "disabled", EnableLANDiscovery: false}
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.16.2", settings)
	m.selectedSetting = 8
	m.toggleSelectedRole()
	if !m.restartPrompt || !m.settings.EnableLANDiscovery {
		t.Fatal("LAN Discovery change did not request restart confirmation")
	}
	_, _ = m.handleKey(press(tea.KeyEscape, ""))
	if m.restartPrompt || m.restartCore || m.settings.EnableLANDiscovery {
		t.Fatal("cancelled restart changed the live or saved settings")
	}
	_, cmd := m.handleKey(press('m', "m"))
	if !m.returnToMenu || cmd == nil {
		t.Fatal("M did not stop the node and request profile selection")
	}
}

func TestCommandValidationAndClear(t *testing.T) {
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: testPeerID(t)})
	m := newModel(context.Background(), core, "0.2.2")
	m.input.Set("ping nope")
	m.submit()
	if !strings.Contains(strings.Join(m.output, "\n"), "Invalid participant number or Peer ID") {
		t.Fatalf("invalid ping input was not reported: %v", m.output)
	}
	m.input.Set("peer 99")
	m.submit()
	if !strings.Contains(strings.Join(m.output, "\n"), "Unknown participant number") {
		t.Fatalf("unknown peer number was not reported: %v", m.output)
	}
	m.events = []string{"old event"}
	m.input.Set("clear")
	m.submit()
	if len(m.output) != 0 || len(m.events) != 0 {
		t.Fatalf("clear left output=%v events=%v", m.output, m.events)
	}
}

func TestPingCommandUsesPeerCoreAndRecordsRTT(t *testing.T) {
	localID, participant := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: participant, Connected: true})
	core.rtt = 14 * time.Millisecond
	m := newModel(context.Background(), core, "0.2.2")
	m.input.Set("ping 1")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("ping command did not start")
	}
	msg := cmd()
	result, ok := msg.(pingResultMsg)
	if !ok {
		t.Fatalf("ping command returned %T", msg)
	}
	m.applyPingResult(result)
	if len(core.pings) != 1 || core.pings[0] != participant {
		t.Fatalf("ping targets = %v", core.pings)
	}
	if m.peers[participant].RTT != core.rtt {
		t.Fatalf("recorded RTT = %s, want %s", m.peers[participant].RTT, core.rtt)
	}
}

func TestCoordinateCommandUsesCoreAndRendersDiagnostics(t *testing.T) {
	localID, targetID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: targetID, Connected: false})
	core.snapshot.CoordinationCoordinators = 2
	core.snapshot.Coordination = []coordination.Session{{ID: "session", Peer: targetID.String(), Coordinator: testPeerID(t).String(), State: coordination.StateScheduled, CandidateCount: 4, Transport: "quic-v1", Attempted: 1}}
	m := newModel(context.Background(), core, "0.5.8")
	view := strings.Join(m.renderOverview(120), "\n")
	if !strings.Contains(view, "1 known") || strings.Contains(view, "2 coordinators") || strings.Contains(view, "last scheduled") {
		t.Fatalf("Overview should show the connection summary, not protocol diagnostics:\n%s", view)
	}
	m.input.Set("coordinate 1")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("coordinate command did not start")
	}
	result, ok := cmd().(coordinationResultMsg)
	if !ok || result.err != nil || len(core.coordinates) != 1 || core.coordinates[0] != targetID {
		t.Fatalf("coordination result=%+v targets=%v", result, core.coordinates)
	}
	updated, _ := m.Update(result)
	if !strings.Contains(strings.Join(updated.(model).output, "\n"), "Coordination scheduled") {
		t.Fatal("coordinate result was not displayed")
	}
}

func TestCoordinationRejectedRequestAppearsInOverviewAndEvents(t *testing.T) {
	target := testPeerID(t)
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: target})
	core.snapshot.CoordinationStats = coordination.Stats{
		RejectedRequests: 1,
		FailedSessions:   1,
		LastRejected:     "no eligible direct QUIC candidates: loopback candidate rejected",
		LastRejectedAt:   time.Now(),
		Candidates: coordination.CandidateDiagnostics{
			Rejected: 1,
			Reasons:  []string{"loopback candidate rejected"},
		},
	}
	core.snapshot.Coordination = []coordination.Session{{ID: "failed", Peer: target.String(), State: coordination.StateFailed}}
	m := newModel(context.Background(), core, "0.5.8")
	view := strings.Join(m.renderOverview(140), "\n")
	if !strings.Contains(view, "0 connected · 1 known") || strings.Contains(view, "loopback candidate rejected") || strings.Contains(view, "requests rejected") {
		t.Fatalf("Overview should be concise and keep request diagnostics out of the main view:\n%s", view)
	}
	line := formatEvent(time.Now(), node.Event{Kind: "coordination-rejected", PeerID: target, Err: context.DeadlineExceeded})
	if !strings.Contains(line, "request rejected") || !strings.Contains(line, "deadline exceeded") {
		t.Fatalf("rejected coordination event is not informative: %s", line)
	}
	core.err = errors.New("loopback candidate rejected")
	m.input.Set("coordinate 1")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("coordinate command was not scheduled")
	}
	updated, _ := m.Update(cmd())
	if !strings.Contains(strings.Join(updated.(model).output, "\n"), "Coordination request rejected") {
		t.Fatal("pre-session error was reported as a failed session")
	}
}

func TestSnapshotDistinguishesConnectedFromKnownPeers(t *testing.T) {
	localID, bootstrapID, connectedID, offlineID := testPeerID(t), testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: bootstrapID, Bootstrap: true, Connected: true},
		node.PeerSummary{PeerID: connectedID, Connected: true},
		node.PeerSummary{PeerID: offlineID, Connected: false, Addresses: []string{"/ip4/192.0.2.2/tcp/4001"}},
	)
	core.snapshot.BootstrapPeer = bootstrapID
	core.snapshot.BootstrapConnected = true
	m := newModel(context.Background(), core, "0.2.2")
	if m.participantCount() != 3 || m.connectedParticipantCount() != 2 {
		t.Fatalf("participants = %d known / %d connected", m.participantCount(), m.connectedParticipantCount())
	}
	if m.peers[offlineID].Connected {
		t.Fatal("known offline peer was marked connected")
	}
}

func TestDisconnectedEventShowsConnectionContextAndUnreportedCause(t *testing.T) {
	detail := "tcp inbound · open 267ms · streams 2 · limited false · close cause unavailable from libp2p notifier"
	formatted := formatEvent(time.Now(), node.Event{Kind: "disconnected", ConnectionDetail: detail})
	if !strings.Contains(formatted, "tcp inbound") || !strings.Contains(formatted, "close cause unavailable from libp2p notifier") {
		t.Fatalf("disconnection event omitted available diagnostics: %q", formatted)
	}
}

func TestRecoveryDiagnosticsAndSuccessfulPathAreVisible(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.Recovery = node.RecoveryStatus{
		State: "retrying", Candidates: 3, LastFailureClass: "libp2p UDP black-hole suppression",
		LastError: "libp2p UDP black-hole suppression: dial refused",
	}
	m := newModel(context.Background(), core, "0.5.13.4")
	view := strings.Join(m.renderOverview(100), "\n")
	if !strings.Contains(view, "Recovery issue") || !strings.Contains(view, "dial refused") {
		t.Fatalf("overview omitted the latest actionable Recovery issue: %s", view)
	}
	formatted := formatEvent(time.Now(), node.Event{Kind: "recovery-connected", PeerID: testPeerID(t), ConnectionDetail: "coordinated-quic · quic-v1"})
	if !strings.Contains(formatted, "Recovery restored connection") || !strings.Contains(formatted, "coordinated-quic") {
		t.Fatalf("Recovery event omitted the successful mechanism: %q", formatted)
	}
}

func TestRecoveryOverviewAndManualEntryPoint(t *testing.T) {
	core := testCore(testPeerID(t))
	nextAttempt := time.Now().Add(3 * time.Minute)
	core.snapshot.Recovery = node.RecoveryStatus{State: "retrying", Candidates: 2, LastError: "dial failed", NextAttempt: nextAttempt}
	m := newModel(context.Background(), core, "0.4.0")
	view := strings.Join(m.renderOverview(100), "\n")
	for _, want := range []string{"retrying", "2 candidates", "dial failed", "next retry " + nextAttempt.Local().Format("15:04")} {
		if !strings.Contains(view, want) {
			t.Fatalf("recovery overview is missing %q: %s", want, view)
		}
	}
	address := "/ip4/127.0.0.1/tcp/4101/p2p/" + testPeerID(t).String()
	m.input.Set("connect " + address)
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("manual entry point command was not scheduled")
	}
	result, ok := cmd().(entryResultMsg)
	if !ok || result.err != nil || len(core.entries) != 1 || core.entries[0] != address {
		t.Fatalf("entry point result=%+v entries=%v", result, core.entries)
	}
	m.applyEntryResult(result)
}

func TestConnectCommandImportsAllInvitationAddressesAndUsesCoreDial(t *testing.T) {
	localID, targetID := testPeerID(t), testPeerID(t)
	addresses := []string{
		"/ip4/203.0.113.21/tcp/4101/p2p/" + targetID.String(),
		"/ip6/2001:db8::21/udp/4102/quic-v1/p2p/" + targetID.String(),
	}
	link, err := config.FormatConnectURI(targetID, addresses)
	if err != nil {
		t.Fatal(err)
	}
	core := testCore(localID)
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.input.Set("connect " + link)
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("connect URI did not schedule an operation")
	}
	result, ok := cmd().(entryResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("connect URI result = %#v", result)
	}
	if !slices.Equal(core.imported, addresses) || !slices.Equal(core.connects, []peer.ID{targetID}) {
		t.Fatalf("URI dial inputs = %v and %v, want both endpoints and target Peer ID", core.imported, core.connects)
	}
}

func TestAdvancedInviteConnectRequiresReviewAndPreservesV2Flow(t *testing.T) {
	localID, value, link := makeAdvancedInviteForTUI(t)
	core := &advancedInviteFakeCore{fakeCore: testCore(localID), generated: value}
	m := newModel(context.Background(), core, "0.5.13.2")
	m.input.Set("connect " + link)
	if cmd := m.submit(); cmd != nil {
		t.Fatal("v2 import attempted a connection before user review")
	}
	if m.pendingInvite == nil || len(core.imported) != 0 || len(core.connects) != 0 {
		t.Fatal("v2 invitation was not held for confirmation")
	}
	if strings.Contains(strings.Join(m.output, "\n"), link) {
		t.Fatal("raw signed invite was written to TUI output history")
	}
	view := m.View().Content
	for _, want := range []string{"ADVANCED INVITE REVIEW", "Signature valid", value.PeerID, "fresh candidates"} {
		if !strings.Contains(view, want) {
			t.Fatalf("review panel missing %q:\n%s", want, view)
		}
	}
	cmd := sendKey(&m, press('y', "y"))
	if cmd == nil {
		t.Fatal("Y did not confirm Advanced Invite")
	}
	result, ok := cmd().(advancedInviteConnectResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("import/dial result = %#v", result)
	}
	targetID, err := peer.Decode(value.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	if len(core.imported) != 1 || core.imported[0].SessionID != value.SessionID || !slices.Equal(core.connects, []peer.ID{targetID}) {
		var importedSession string
		if len(core.imported) > 0 {
			importedSession = core.imported[0].SessionID
		}
		t.Fatalf("accepted invite flow imported=%d session=%q want=%q connects=%#v len=%d want=%#v", len(core.imported), importedSession, value.SessionID, core.connects, len(core.connects), targetID)
	}
}

func TestAdvancedInviteReviewCanBeCancelledWithoutImport(t *testing.T) {
	localID, value, link := makeAdvancedInviteForTUI(t)
	core := &advancedInviteFakeCore{fakeCore: testCore(localID), generated: value}
	m := newModel(context.Background(), core, "0.5.13.2")
	m.input.Set("connect " + link)
	m.submit()
	sendKey(&m, press(tea.KeyEscape, ""))
	if m.pendingInvite != nil || len(core.imported) != 0 || len(core.connects) != 0 {
		t.Fatal("cancelled Advanced Invite was imported or dialed")
	}
}

func TestAdvancedInviteSelfImportExplainsRejectionWithoutClaimingCandidatesWereSaved(t *testing.T) {
	localID, value, _ := makeAdvancedInviteForTUI(t)
	core := &advancedInviteFakeCore{fakeCore: testCore(localID), generated: value, importErr: node.ErrSelfAdvancedInvite}
	m := newModel(context.Background(), core, "0.5.13.2")
	cmd := m.advancedInviteConnectCmd(value)
	if cmd == nil {
		t.Fatal("self-invite import did not produce a result command")
	}
	result, ok := cmd().(advancedInviteConnectResultMsg)
	if !ok || !errors.Is(result.err, node.ErrSelfAdvancedInvite) || result.candidatesSaved {
		t.Fatalf("self-invite result = %#v", result)
	}
	updated, _ := m.Update(result)
	m = updated.(model)
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "own identity") || !strings.Contains(output, "another peer") || strings.Contains(output, "candidates were saved") || len(core.connects) != 0 {
		t.Fatalf("self-invite UX was misleading or attempted a dial: %s", output)
	}
}

func TestInviteV2CreatesAndCopiesSignedURIWithoutLoggingIt(t *testing.T) {
	localID, value, link := makeAdvancedInviteForTUI(t)
	core := &advancedInviteFakeCore{fakeCore: testCore(localID), generated: value}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "0.5.13.2")
	m.clipboard = clipboard
	m.input.Set("invite v2")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("invite v2 did not create a clipboard command")
	}
	result, ok := cmd().(inviteCreateResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("Advanced Invite creation result=%#v", result)
	}
	updated, copyCmd := m.Update(result)
	m = updated.(model)
	if m.lastInvitationToken != link {
		t.Fatal("Advanced Invite was not retained as the latest token")
	}
	if copyCmd == nil {
		t.Fatal("Advanced Invite did not schedule clipboard copy after creation")
	}
	copyResult, ok := copyCmd().(clipboardCopyResultMsg)
	if !ok || copyResult.err != nil || clipboard.value != link {
		t.Fatalf("Advanced Invite clipboard result=%#v linkMatch=%t", copyResult, clipboard.value == link)
	}
	updated, _ = m.Update(copyResult)
	m = updated.(model)
	if strings.Contains(strings.Join(m.output, "\n"), link) {
		t.Fatal("raw Advanced Invite was logged")
	}
	if !strings.Contains(strings.Join(m.output, "\n"), "Signed candidate claims do not prove reachability") {
		t.Fatalf("invite status omitted trust warning: %v", m.output)
	}
}

func TestInteractiveInviteTUIRequiresExplicitNetworkConfirmation(t *testing.T) {
	localID := testPeerID(t)
	core := &interactiveInviteFakeCore{fakeCore: testCore(localID),
		inviteURI: "prnlconnect://session/v1/invite/example", acceptURI: "prnlconnect://session/v1/accept/example",
		confirmURI: "prnlconnect://session/v1/confirm/example"}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "0.5.13.3")
	m.clipboard = clipboard

	m.input.Set("invite interactive")
	copyInvite := m.submit()
	if copyInvite == nil {
		t.Fatal("interactive Invite did not schedule clipboard copy")
	}
	created, ok := copyInvite().(inviteCreateResultMsg)
	if !ok || created.err != nil {
		t.Fatalf("interactive Invite create failed: %#v", created)
	}
	updated, copyCmd := m.Update(created)
	m = updated.(model)
	if m.lastInvitationToken != core.inviteURI {
		t.Fatal("Interactive Invite was not retained as the latest token")
	}
	if result, ok := copyCmd().(clipboardCopyResultMsg); !ok || result.err != nil || clipboard.value != core.inviteURI {
		t.Fatalf("interactive Invite copy failed: %#v", result)
	}

	m.input.Set("accept " + core.inviteURI)
	copyAccept := m.submit()
	if copyAccept == nil {
		t.Fatal("acceptance did not return a signed response token")
	}
	accepted, ok := copyAccept().(inviteCreateResultMsg)
	if !ok || accepted.err != nil {
		t.Fatalf("interactive Invite acceptance failed: %#v", accepted)
	}
	updated, acceptCopyCmd := m.Update(accepted)
	m = updated.(model)
	if m.lastInvitationToken != core.acceptURI {
		t.Fatal("Accept was not retained as the latest token")
	}
	if result, ok := acceptCopyCmd().(clipboardCopyResultMsg); !ok || result.err != nil || clipboard.value != core.acceptURI {
		t.Fatalf("interactive Accept copy failed: %#v", result)
	}
	if len(core.accepted) != 1 || core.accepted[0] != core.inviteURI || len(core.started) != 0 {
		t.Fatal("Invite acceptance initiated networking or lost its token")
	}
	if strings.Contains(strings.Join(m.output, "\n"), core.inviteURI) {
		t.Fatal("raw Invite URI was written to TUI output history")
	}

	m.input.Set("confirm " + core.acceptURI)
	confirmCmd := m.submit()
	if confirmCmd == nil {
		t.Fatal("initiator did not create a Confirm")
	}
	prepared, ok := confirmCmd().(inviteCreateResultMsg)
	if !ok || prepared.err != nil || prepared.operation != "confirm" {
		t.Fatalf("Confirm preparation failed: %#v", prepared)
	}
	updated, followup := m.Update(prepared)
	m = updated.(model)
	if followup == nil || m.lastInvitationToken != core.confirmURI {
		t.Fatal("Confirm token was not retained for explicit show/export fallback")
	}
	batch, ok := followup().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("Confirm did not schedule clipboard delivery and initiator checks: %#v", batch)
	}
	for _, command := range batch {
		command()
	}
	if len(core.confirmed) != 1 || !slices.Equal(core.startSessions, []string{"session-01"}) {
		t.Fatal("explicit Confirm did not start the initiator checks while preparing the responder token")
	}

	m.input.Set("connect-session " + core.confirmURI)
	if cmd := m.submit(); cmd != nil {
		t.Fatal("importing Confirm initiated networking before review")
	}
	if len(core.reviewed) != 1 || len(core.started) != 0 || m.pendingInteractiveConfirm == nil {
		t.Fatal("Confirm was not held for explicit local approval")
	}
	view := m.View().Content
	for _, want := range []string{"INTERACTIVE CONNECTION REVIEW", "Confirm signature", "No network activity has started"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Confirm review missing %q:\n%s", want, view)
		}
	}
	cmd := sendKey(&m, press('y', "y"))
	if cmd == nil {
		t.Fatal("Y did not authorize interactive checks")
	}
	if result, ok := cmd().(interactiveSessionResultMsg); !ok || result.err != nil {
		t.Fatalf("confirmed interactive result = %#v", result)
	}
	if !slices.Equal(core.started, []string{core.confirmURI}) {
		t.Fatalf("confirmed token was not started: %v", core.started)
	}
}

func TestInteractiveInviteV2TUIUsesTwoExchangeWorkflow(t *testing.T) {
	localID := testPeerID(t)
	core := &interactiveInviteV2FakeCore{interactiveInviteFakeCore: &interactiveInviteFakeCore{fakeCore: testCore(localID)},
		createdURI: "prnlconnect://session/v2/invite/signed-invite", acceptURI: "prnlconnect://session/v2/accept/signed-accept"}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "0.5.17.5")
	m.clipboard = clipboard

	m.input.Set("invite interactive-v2")
	createCmd := m.submit()
	if createCmd == nil {
		t.Fatal("Interactive v2 Invite did not start")
	}
	created, ok := createCmd().(inviteCreateResultMsg)
	if !ok || created.err != nil || created.operation != "interactive-v2" || created.token != core.createdURI {
		t.Fatalf("Interactive v2 create result = %#v", created)
	}
	updated, copyInvite := m.Update(created)
	m = updated.(model)
	if copyInvite == nil || m.lastInvitationToken != core.createdURI {
		t.Fatal("Interactive v2 Invite was not exposed through the existing copy flow")
	}
	copyInvite()

	m.input.Set("accept " + core.createdURI)
	acceptCmd := m.submit()
	if acceptCmd == nil {
		t.Fatal("Interactive v2 Invite was not routed to its existing Core API")
	}
	accepted, ok := acceptCmd().(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v2-accept" || accepted.token != core.acceptURI {
		t.Fatalf("Interactive v2 Accept result = %#v", accepted)
	}
	updated, copyAccept := m.Update(accepted)
	m = updated.(model)
	if copyAccept == nil || m.lastInvitationToken != core.acceptURI || len(core.acceptedV2) != 1 {
		t.Fatal("Interactive v2 Accept was not copied or did not use the existing API")
	}
	copyAccept()

	m.input.Set("session connect " + core.acceptURI)
	connectCmd := m.submit()
	if connectCmd == nil {
		t.Fatal("Interactive v2 Accept import did not start the existing connectivity flow")
	}
	connected, ok := connectCmd().(inviteCreateResultMsg)
	if !ok || connected.err != nil || connected.operation != "interactive-v2-connect" || len(core.importedV2) != 1 || core.importedV2[0] != core.acceptURI {
		t.Fatalf("Interactive v2 connect result = %#v; imported=%v", connected, core.importedV2)
	}
	if strings.Contains(strings.Join(m.output, "\n"), core.acceptURI) || strings.Contains(strings.Join(m.output, "\n"), core.createdURI) {
		t.Fatal("TUI command output exposed an Interactive v2 token")
	}
}

func TestUniversalConnectReviewsLegacyInteractiveInvitesBeforeCreatingAccept(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			localID := testPeerID(t)
			signerID, token := signedInteractiveInviteForTUI(t, version)
			if version == 1 {
				legacy := &interactiveInviteFakeCore{fakeCore: testCore(localID), acceptURI: "prnlconnect://session/v1/accept/response"}
				m := newModel(context.Background(), legacy, "0.5.17")
				m.input.Set("connect " + token)
				if cmd := m.submit(); cmd != nil || m.pendingInvitationReview == nil || len(legacy.accepted) != 0 {
					t.Fatal("v1 Invite did not wait for explicit user review")
				}
				if !strings.Contains(m.View().Content, signerID.String()) {
					t.Fatal("v1 review did not display the signed initiator Peer ID")
				}
				if cmd := sendKey(&m, press(tea.KeyEscape, "")); cmd != nil || len(legacy.accepted) != 0 {
					t.Fatal("declining v1 Invite created a signed Accept")
				}

				m.input.Set("connect " + token)
				m.submit()
				cmd := sendKey(&m, press('y', "y"))
				if cmd == nil {
					t.Fatal("Y did not accept the v1 Invite")
				}
				if result, ok := cmd().(inviteCreateResultMsg); !ok || result.err != nil || len(legacy.accepted) != 1 || legacy.accepted[0] != token {
					t.Fatal("explicitly accepting v1 Invite did not invoke the existing Core API")
				}
			} else {
				legacy := &interactiveInviteV2FakeCore{interactiveInviteFakeCore: &interactiveInviteFakeCore{fakeCore: testCore(localID)}, acceptURI: "prnlconnect://session/v2/accept/response"}
				m := newModel(context.Background(), legacy, "0.5.17")
				m.input.Set("connect " + token)
				if cmd := m.submit(); cmd != nil || m.pendingInvitationReview == nil || len(legacy.acceptedV2) != 0 {
					t.Fatal("v2 Invite did not wait for explicit user review")
				}
				if !strings.Contains(m.View().Content, signerID.String()) {
					t.Fatal("v2 review did not display the signed initiator Peer ID")
				}
				cmd := sendKey(&m, press('y', "y"))
				if cmd == nil {
					t.Fatal("Y did not accept the v2 Invite")
				}
				if result, ok := cmd().(inviteCreateResultMsg); !ok || result.err != nil || len(legacy.acceptedV2) != 1 || legacy.acceptedV2[0] != token {
					t.Fatal("explicitly accepting v2 Invite did not invoke the existing Core API")
				}
			}
		})
	}
}

func signedInteractiveInviteForTUI(t *testing.T, version int) (peer.ID, string) {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := config.InviteCandidate{
		Multiaddr: "/ip4/8.8.8.8/tcp/4101/p2p/" + id.String(), Transport: "tcp", Family: "ipv4",
		Source: "listener", Claim: "observed-unverified", ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(config.AdvancedInviteLifetime).UnixMilli(),
	}
	advanced, err := config.NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, []string{}, []string{}, 1, []config.InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	if version == 1 {
		value, err := invite.NewInteractiveInvite(key, advanced, 1, now)
		if err != nil {
			t.Fatal(err)
		}
		uri, err := invite.FormatInteractiveInviteURI(value)
		if err != nil {
			t.Fatal(err)
		}
		return id, uri
	}
	value, err := invite.NewInteractiveInviteV2(key, advanced, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := invite.FormatInteractiveInviteV2URI(value)
	if err != nil {
		t.Fatal(err)
	}
	return id, uri
}

func TestUniversalConnectReviewsV2CandidateUpdateBeforeCoreApplication(t *testing.T) {
	sender := testPeerID(t)
	update := invite.InteractiveCandidateUpdateV2{
		SchemaVersion: invite.InteractiveSessionV2Schema,
		SessionID:     "0123456789abcdef0123456789abcdef",
		Sender:        sender.String(),
		ExpiresAt:     time.Now().Add(time.Minute).UnixMilli(),
	}
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	token := "prnlconnect://session/v2/candidate-update/" + base64.RawURLEncoding.EncodeToString(body)
	core := &legacyCandidateUpdateFakeCore{fakeCore: testCore(testPeerID(t)), err: errors.New("signature invalid")}
	m := newModel(context.Background(), core, "0.5.17")
	m.input.Set("connect " + token)
	if cmd := m.submit(); cmd != nil || m.pendingInvitationReview == nil || len(core.applied) != 0 {
		t.Fatal("Candidate Update was applied before local review")
	}
	view := m.View().Content
	if !strings.Contains(view, "CANDIDATE UPDATE REVIEW") || !strings.Contains(view, "unverified claim") || !strings.Contains(view, sender.String()) {
		t.Fatalf("Candidate Update review did not label its unverified sender claim: %s", view)
	}
	if cmd := sendKey(&m, press(tea.KeyEscape, "")); cmd != nil || len(core.applied) != 0 {
		t.Fatal("declined Candidate Update reached the Core")
	}

	m.input.Set("connect " + token)
	m.submit()
	cmd := sendKey(&m, press('y', "y"))
	if cmd == nil {
		t.Fatal("Y did not submit the approved Candidate Update to the existing Core")
	}
	if result, ok := cmd().(interactiveSessionResultMsg); !ok || result.err == nil || len(core.applied) != 1 || core.applied[0] != token {
		t.Fatalf("approved Candidate Update did not reach existing Core validation: %#v", result)
	}
}

func TestUniversalConnectDeclineCancelsV3InviteWithoutAcceptOrDial(t *testing.T) {
	core := &interactiveInviteV3FakeCore{
		fakeCore: testCore(testPeerID(t)), responder: testPeerID(t),
		createdToken: "prnlconnect://session/v3/invite/unused",
		acceptToken:  "prnlconnect://session/v3/accept/unused",
	}
	m := newModel(context.Background(), core, "0.5.17")
	token := "prnlconnect://session/v3/invite/declined-token"
	m.input.Set("connect " + token)
	command := m.submit()
	if command == nil {
		t.Fatal("connect did not route the v3 Invite to Core validation")
	}
	result, ok := command().(interactiveSessionResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("v3 Invite validation failed before review: %#v", result)
	}
	updated, _ := m.Update(result)
	m = updated.(model)
	if m.pendingInvitationReview == nil {
		t.Fatal("v3 Invite did not open the explicit review panel")
	}
	if command := sendKey(&m, press(tea.KeyEscape, "")); command != nil || len(core.accepted) != 0 || !slices.Equal(core.cancelled, []string{"v3-session"}) {
		t.Fatalf("declined v3 Invite was not cancelled cleanly: accepts=%v cancelled=%v", core.accepted, core.cancelled)
	}
}

func TestInteractiveInviteV3TUIUsesCoreOperationsAndRedactsTokens(t *testing.T) {
	localID, responder := testPeerID(t), testPeerID(t)
	core := &interactiveInviteV3FakeCore{
		fakeCore: testCore(localID), responder: responder,
		createdToken: "prnlconnect://session/v3/invite/private-invite-token",
		acceptToken:  "prnlconnect://session/v3/accept/private-accept-token",
		updateToken:  "prnlconnect://session/v3/candidate-update/private-update-token",
	}
	m := newModel(context.Background(), core, "0.5.17.5.3")
	m.width, m.height = 100, 30
	help := strings.Join(m.renderHelp(160), "\n")
	for _, command := range []string{"invite interactive-v3", "connect <URI>", "help invite", "help connect", "help session"} {
		if !strings.Contains(help, command) {
			t.Fatalf("TUI help omitted v3 command %q", command)
		}
	}
	inviteHelp := strings.Join(commandHelp("invite"), "\n")
	if !strings.Contains(inviteHelp, "existing Advanced Invite v2 format") || !strings.Contains(inviteHelp, "timestamp-bound") || !strings.Contains(inviteHelp, "timestamp-free session guarantees") {
		t.Fatalf("focused Invite help does not distinguish the one-way v2 format from Interactive v3 clock guarantees: %s", inviteHelp)
	}
	issue := func(line string) tea.Cmd {
		t.Helper()
		m.commandMode = true
		m.input.Set(line)
		updated, cmd := m.Update(press(tea.KeyEnter, ""))
		m = updated.(model)
		return cmd
	}

	cmd := issue("invite interactive-v3 " + responder.String())
	created, ok := cmd().(inviteCreateResultMsg)
	if !ok || created.operation != "interactive-v3-created" || created.token != core.createdToken {
		t.Fatalf("v3 Invite creation did not use the Core API: %#v", created)
	}
	updated, _ := m.Update(created)
	m = updated.(model)
	if m.lastInvitationToken != core.createdToken || strings.Contains(strings.Join(m.output, "\n"), core.createdToken) {
		t.Fatal("v3 token was not retained for clipboard actions or leaked into ordinary TUI output")
	}
	if !strings.Contains(strings.Join(m.output, "\n"), "Interactive Invite v3") {
		t.Fatal("TUI did not describe the v3 Invite creation")
	}

	inviteToken := "prnlconnect://session/v3/invite/long-private-token"
	cmd = issue("invite import-v3 " + inviteToken)
	if strings.Contains(strings.Join(m.output, "\n"), inviteToken) {
		t.Fatal("pasted v3 Invite token was echoed to TUI output")
	}
	imported, ok := cmd().(interactiveSessionResultMsg)
	if !ok || imported.operation != "interactive-v3-import-invite" || imported.session.State != "pending explicit accept" || len(core.imported) != 1 || core.imported[0] != inviteToken {
		t.Fatalf("v3 Invite import did not preserve the full token or pending-consent state: %#v imported=%v", imported, core.imported)
	}
	updated, _ = m.Update(imported)
	m = updated.(model)
	if !strings.Contains(strings.Join(m.output, "\n"), "pending explicit accept") || !strings.Contains(strings.Join(m.output, "\n"), responder.String()) {
		t.Fatal("TUI did not show the inviter identity and explicit Accept action")
	}

	cmd = issue("invite accept-v3 v3-session")
	accepted, ok := cmd().(inviteCreateResultMsg)
	if !ok || accepted.operation != "interactive-v3-accepted" || len(core.accepted) != 1 {
		t.Fatalf("explicit v3 Accept did not use the Core API: %#v", accepted)
	}
	updated, _ = m.Update(accepted)
	m = updated.(model)
	if m.lastInvitationToken != core.acceptToken || strings.Contains(strings.Join(m.output, "\n"), core.acceptToken) {
		t.Fatal("v3 Accept was not routed through protected copy actions")
	}

	acceptToken := "prnlconnect://session/v3/accept/private-accept-token"
	cmd = issue("invite import-accept-v3 " + acceptToken)
	importedAccept, ok := cmd().(interactiveSessionResultMsg)
	if !ok || importedAccept.operation != "interactive-v3-import-accept" || importedAccept.session.State != "awaiting responder identity confirmation" || len(core.importedAccept) != 1 {
		t.Fatalf("unknown responder Accept did not remain pending explicit identity confirmation: %#v", importedAccept)
	}
	updated, _ = m.Update(importedAccept)
	m = updated.(model)
	visible := strings.Join(m.output, "\n")
	if !strings.Contains(visible, responder.String()) || !strings.Contains(visible, "verify the exact Peer ID") || strings.Contains(visible, acceptToken) {
		t.Fatal("unknown responder details or token redaction are incorrect")
	}
	cmd = issue("invite confirm-v3 v3-session " + responder.String())
	confirmed, ok := cmd().(interactiveSessionResultMsg)
	if !ok || confirmed.operation != "interactive-v3-confirm-responder" || len(core.confirmed) != 1 || core.confirmed[0] != responder {
		t.Fatalf("identity confirmation did not pin the exact displayed Peer ID: %#v", confirmed)
	}

	cmd = issue("invite update-v3 create v3-session")
	updateCreated, ok := cmd().(inviteCreateResultMsg)
	if !ok || updateCreated.operation != "interactive-v3-update-created" || updateCreated.token != core.updateToken {
		t.Fatalf("v3 Candidate Update creation did not use Core: %#v", updateCreated)
	}
	updated, _ = m.Update(updateCreated)
	m = updated.(model)
	if m.lastInvitationToken != core.updateToken || strings.Contains(strings.Join(m.output, "\n"), core.updateToken) {
		t.Fatal("Candidate Update token was not protected by clipboard/file/view actions")
	}
	updateURI := "prnlconnect://session/v3/candidate-update/private-update-token"
	cmd = issue("invite update-v3 import " + updateURI)
	updateImported, ok := cmd().(interactiveSessionResultMsg)
	if !ok || updateImported.session.State != "candidate update awaiting local consent" || len(core.importedUpdate) != 1 || core.importedUpdate[0] != updateURI {
		t.Fatalf("Candidate Update import bypassed Core or local consent state: %#v", updateImported)
	}
	cmd = issue("invite update-v3 send v3-session")
	sent, ok := cmd().(interactiveSessionResultMsg)
	if !ok || sent.operation != "interactive-v3-update-send" || len(core.sentUpdate) != 1 {
		t.Fatalf("v3 Candidate Update send did not use the Core's existing-connection operation: %#v", sent)
	}
	cmd = issue("invite update-v3 approve v3-session")
	approved, ok := cmd().(interactiveSessionResultMsg)
	if !ok || approved.operation != "interactive-v3-update-approve" || len(core.approved) != 1 {
		t.Fatalf("v3 Candidate Update approval did not use the Core consent API: %#v", approved)
	}

	if command, err := invitationCommandForToken(inviteToken); err != nil || command != "invite import-v3" {
		t.Fatalf("file import v3 Invite routing = %q, %v", command, err)
	}
	if command, err := invitationCommandForToken(acceptToken); err != nil || command != "invite import-accept-v3" {
		t.Fatalf("file import v3 Accept routing = %q, %v", command, err)
	}
	if command, err := invitationCommandForToken(updateURI); err != nil || command != "invite update-v3 import" {
		t.Fatalf("file import v3 Candidate Update routing = %q, %v", command, err)
	}

	// Keep the compatibility alias on the same Core operation.
	cmd = issue("invite interactive-v3")
	createdAlias, ok := cmd().(inviteCreateResultMsg)
	if !ok || createdAlias.operation != "interactive-v3-created" {
		t.Fatalf("interactive-v3 alias did not reach the existing v3 create operation: %#v", createdAlias)
	}

	// The human-readable command help must also include v3, not just the ? panel.
	if cmd := issue("help invite"); cmd != nil {
		t.Fatal("help unexpectedly started a background operation")
	}
	visible = strings.Join(m.output, "\n")
	for _, command := range []string{"invite v3", "invite interactive-v3", "connect <URI>", "Advanced Invite v2 format"} {
		if !strings.Contains(visible, command) {
			t.Fatalf("command help omitted %q: %s", command, visible)
		}
	}
	for _, topic := range []string{"connect", "session"} {
		m.output = nil
		if cmd := issue("help " + topic); cmd != nil {
			t.Fatalf("help %s unexpectedly started a background operation", topic)
		}
		if len(m.output) == 0 {
			t.Fatalf("help %s returned no guidance", topic)
		}
	}
}

type natInspectorFakeCore struct {
	*fakeCore
	status       node.NATInspectorStatus
	fullCalls    int
	quickCalls   int
	cancelled    bool
	recording    bool
	exportedPath string
}

func (f *natInspectorFakeCore) NATInspectorTest(_ context.Context, full bool) (node.NATInspectorStatus, error) {
	if full {
		f.fullCalls++
	} else {
		f.quickCalls++
	}
	return f.status, nil
}
func (f *natInspectorFakeCore) NATInspectorStatus() node.NATInspectorStatus { return f.status }
func (f *natInspectorFakeCore) CancelNATInspector() bool                    { f.cancelled = true; return true }
func (f *natInspectorFakeCore) StartNATDiagnosticRecording() error          { f.recording = true; return nil }
func (f *natInspectorFakeCore) StopNATDiagnosticRecording() natinspector.RecorderStatus {
	f.recording = false
	return natinspector.RecorderStatus{EventCount: 3, ByteCount: 512, DroppedEvents: 1}
}
func (f *natInspectorFakeCore) ExportNATDiagnostics(path, _ string) error {
	f.exportedPath = path
	return nil
}

func TestNATInspectorTUICommandsExposeBoundedStatusAndPrivacyNotice(t *testing.T) {
	localID := testPeerID(t)
	core := &natInspectorFakeCore{fakeCore: testCore(localID), status: node.NATInspectorStatus{
		State: "complete", Report: node.NATInspectorReport{Mode: "quick", State: "complete", NetworkGeneration: 9, Confidence: "low",
			ListenerCounts: map[string]int{"tcp": 1, "quic": 1},
			CandidateState: node.NATInspectorCandidateState{FreshLocal: 2, FreshRemote: 1},
			Hairpin:        node.NATDiscoveryFact{Status: "unknown", Value: "unknown"},
			NestedNAT:      node.NATDiscoveryFact{Status: "unknown", Value: "unknown"},
			Capabilities: []node.NATInspectorCapability{{Name: "tcp", Supported: true, Enabled: true, Available: true, Availability: "available"},
				{Name: "predictor-evm", Supported: true, Enabled: true, Available: false, Availability: "unknown"}},
			Limitations: []string{"filtering remains UNKNOWN"}},
	}}
	m := newModel(context.Background(), core, "0.5.17.5.3")
	issue := func(line string) {
		t.Helper()
		m.commandMode = true
		m.input.Set(line)
		if cmd := m.submit(); cmd != nil {
			t.Fatalf("NAT command %q unexpectedly started a second UI worker", line)
		}
	}
	issue("nat status")
	statusOutput := strings.Join(m.output, "\n")
	for _, expected := range []string{"generation 9", "TCP/QUIC/WSS 1/1/0", "Available now: tcp", "Unknown / insufficient current evidence: predictor-evm", "filtering remains UNKNOWN", "peer dials: not run"} {
		if !strings.Contains(statusOutput, expected) {
			t.Fatalf("NAT status omitted %q: %s", expected, statusOutput)
		}
	}
	issue("nat test full")
	if core.fullCalls != 1 || core.quickCalls != 0 || !strings.Contains(strings.Join(m.output, "\n"), "nat status") {
		t.Fatalf("full diagnostics command was not dispatched with progress guidance: full=%d quick=%d output=%v", core.fullCalls, core.quickCalls, m.output)
	}
	issue("nat record start")
	issue("nat record stop")
	if !strings.Contains(strings.Join(m.output, "\n"), "3 events") || core.recording {
		t.Fatalf("TUI recording lifecycle did not surface bounded results: recording=%t output=%v", core.recording, m.output)
	}
	issue("nat cancel")
	issue("nat export '/tmp/task owned/nat.zip'")
	output := strings.Join(m.output, "\n")
	if !core.cancelled || core.exportedPath != "/tmp/task owned/nat.zip" ||
		!strings.Contains(output, "Privacy notice") || !strings.Contains(output, "cancel") {
		t.Fatalf("TUI cancel/export/privacy flow is incomplete: canceled=%t path=%q output=%v", core.cancelled, core.exportedPath, m.output)
	}
}

func TestInteractiveInviteV4TUIUsesSimpleUnpinnedConnectFlow(t *testing.T) {
	inviteURI, acceptURI, inviterID, responderID := makeInteractiveV4PairForTUI(t)
	localID := testPeerID(t)
	core := &interactiveInviteV4FakeCore{
		fakeCore: testCore(localID), createdToken: inviteURI, acceptToken: acceptURI,
		inviteSession:    invite.InteractiveSession{ID: "v4-session", ProtocolVersion: invite.InteractiveSessionV4Schema, Direction: "initiator", State: "awaiting v4 Accept", ExpiresAt: time.Now().Add(time.Hour)},
		acceptSession:    invite.InteractiveSession{ID: "v4-session", ProtocolVersion: invite.InteractiveSessionV4Schema, PeerID: inviterID.String(), Direction: "responder", State: "waiting for v4 initiator", ExpiresAt: time.Now().Add(time.Hour)},
		connectedSession: invite.InteractiveSession{ID: "v4-session", ProtocolVersion: invite.InteractiveSessionV4Schema, PeerID: responderID.String(), Direction: "initiator", State: "v4 bounded connectivity checks", ExpiresAt: time.Now().Add(time.Hour)},
	}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "test")
	m.clipboard = clipboard

	create := issueCommandForTUI(t, &m, "invite v4")
	if create == nil {
		t.Fatal("invite v4 did not schedule creation")
	}
	created, ok := create().(inviteCreateResultMsg)
	if !ok || created.err != nil || created.operation != "interactive-v4-created" || created.token != inviteURI {
		t.Fatalf("invite v4 did not create a real v4 Invite through Core: %#v", created)
	}
	parsed, err := invite.ParseInteractiveInviteV4URI(created.token)
	if err != nil || parsed.Initiator != inviterID.String() {
		t.Fatalf("invite v4 returned a non-v4 or invalid unpinned Invite: %v", err)
	}
	updated, copyCmd := m.Update(created)
	m = updated.(model)
	if copyCmd == nil || m.lastInvitationToken != inviteURI {
		t.Fatal("v4 Invite was not staged for the standard copy/export flow")
	}
	copyResult, ok := copyCmd().(clipboardCopyResultMsg)
	if !ok || copyResult.err != nil || clipboard.value != inviteURI {
		t.Fatal("v4 Invite was not sent to the standard protected clipboard flow")
	}
	if strings.Contains(strings.Join(m.output, "\n"), inviteURI) {
		t.Fatal("v4 Invite token leaked into ordinary TUI output")
	}

	// A single connect command performs signed format detection and stops at the
	// full-identity consent screen. The Core is called only after explicit Y.
	receiver := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &receiver, "connect "+inviteURI); cmd != nil || receiver.pendingInvitationReview == nil || receiver.pendingInvitationReview.kind != "v4-invite" {
		t.Fatal("connect <URL> did not open the v4 Invite consent review")
	}
	review := strings.Join(receiver.renderInteractiveV3PendingReview(180), "\n")
	if !strings.Contains(review, inviterID.String()) || !strings.Contains(review, "unpinned") || len(core.acceptedBy) != 0 {
		t.Fatalf("v4 Invite review omitted full signer or started acceptance early: %s", review)
	}
	acceptCmd := sendKey(&receiver, press('y', "y"))
	if acceptCmd == nil {
		t.Fatal("confirming the v4 Invite did not start acceptance")
	}
	accepted, ok := acceptCmd().(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v4-accepted" || !slices.Equal(core.acceptedBy, []peer.ID{inviterID}) {
		t.Fatalf("v4 acceptance did not confirm the displayed signer: %#v accepted=%v", accepted, core.acceptedBy)
	}
	if accepted.token != acceptURI {
		t.Fatal("v4 acceptance did not return the signed Accept for delivery")
	}

	initiator := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &initiator, "connect "+acceptURI); cmd != nil || initiator.pendingInvitationReview == nil || initiator.pendingInvitationReview.kind != "v4-accept" {
		t.Fatal("connect <URL> did not automatically detect the v4 Accept")
	}
	review = strings.Join(initiator.renderInteractiveV3PendingReview(180), "\n")
	if !strings.Contains(review, responderID.String()) || !strings.Contains(review, "responder") || len(core.connectedTo) != 0 {
		t.Fatalf("v4 Accept review omitted full responder or started dialing early: %s", review)
	}
	connectCmd := sendKey(&initiator, press('y', "y"))
	if connectCmd == nil {
		t.Fatal("confirming the v4 Accept did not start the connection lifecycle")
	}
	connected, ok := connectCmd().(interactiveSessionResultMsg)
	if !ok || connected.err != nil || connected.operation != "interactive-v4-connect" || !slices.Equal(core.connectedTo, []peer.ID{responderID}) {
		t.Fatalf("v4 Accept did not pass the confirmed responder into Core: %#v peers=%v", connected, core.connectedTo)
	}
}

func TestInteractiveInviteV5TUIUsesSimpleConsentReviewedConnectFlow(t *testing.T) {
	inviteURI, acceptURI, inviterID, responderID := makeInteractiveV5PairForTUI(t)
	core := &interactiveInviteV5FakeCore{
		fakeCore: testCore(testPeerID(t)), createdToken: inviteURI, acceptToken: acceptURI,
		inviteSession:    invite.InteractiveSession{ID: "v5-session", ProtocolVersion: invite.InteractiveSessionV5Schema, Direction: "initiator", State: "awaiting v5 Accept", ICEStatus: "local ICE ready", ICECandidateCount: 1, ExpiresAt: time.Now().Add(time.Minute)},
		acceptSession:    invite.InteractiveSession{ID: "v5-session", ProtocolVersion: invite.InteractiveSessionV5Schema, PeerID: inviterID.String(), Direction: "responder", State: "waiting for v5 initiator", ExpiresAt: time.Now().Add(time.Minute)},
		connectedSession: invite.InteractiveSession{ID: "v5-session", ProtocolVersion: invite.InteractiveSessionV5Schema, PeerID: responderID.String(), Direction: "initiator", State: "bounded connectivity checks", ExpiresAt: time.Now().Add(time.Minute)},
	}

	creator := newModel(context.Background(), core, "test")
	create := issueCommandForTUI(t, &creator, "invite v5")
	if create == nil {
		t.Fatal("invite v5 did not schedule real v5 Invite creation")
	}
	created, ok := create().(inviteCreateResultMsg)
	if !ok || created.err != nil || created.operation != "interactive-v5-created" || created.token != inviteURI {
		t.Fatalf("invite v5 did not return the Core-created v5 envelope: %#v", created)
	}
	parsed, err := invite.ParseInteractiveInviteV5URI(created.token)
	if err != nil || parsed.Initiator != inviterID.String() {
		t.Fatalf("invite v5 command returned an invalid or non-v5 Invite: %v", err)
	}

	responder := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &responder, "connect "+inviteURI); cmd != nil || responder.pendingInvitationReview == nil || responder.pendingInvitationReview.kind != "v5-invite" {
		t.Fatal("connect <URL> did not detect v5 Invite and require consent")
	}
	if parsed.ICE.Available {
		t.Fatal("fixture must not expose ICE credentials in the consent review")
	}
	if len(core.acceptedBy) != 0 {
		t.Fatal("v5 Invite was accepted before explicit consent")
	}
	acceptCmd := sendKey(&responder, press('y', "y"))
	if acceptCmd == nil {
		t.Fatal("explicit v5 consent did not start the accept operation")
	}
	accepted, ok := acceptCmd().(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v5-accepted" || accepted.token != acceptURI || !slices.Equal(core.acceptedBy, []peer.ID{inviterID}) {
		t.Fatalf("explicit v5 Invite consent did not produce the signed Accept: %#v", accepted)
	}

	initiator := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &initiator, "connect "+acceptURI); cmd != nil || initiator.pendingInvitationReview == nil || initiator.pendingInvitationReview.kind != "v5-accept" {
		t.Fatal("connect <URL> did not detect v5 Accept and require responder identity confirmation")
	}
	if !strings.Contains(strings.Join(initiator.renderInteractiveV3PendingReview(180), "\n"), responderID.String()) || len(core.connectedTo) != 0 {
		t.Fatal("v5 Accept review omitted the full responder identity or began dialing early")
	}
	connectCmd := sendKey(&initiator, press('y', "y"))
	if connectCmd == nil {
		t.Fatal("explicit v5 responder confirmation did not start connection")
	}
	connected, ok := connectCmd().(interactiveSessionResultMsg)
	if !ok || connected.err != nil || connected.operation != "interactive-v5-connect" || !slices.Equal(core.connectedTo, []peer.ID{responderID}) {
		t.Fatalf("confirmed v5 responder was not passed to Core: %#v", connected)
	}
}

func TestInteractiveInviteV6TUIUsesSimpleConsentReviewedConnectFlow(t *testing.T) {
	inviteURI, acceptURI, inviterID, responderID := makeInteractiveV6PairForTUI(t)
	core := &interactiveInviteV5FakeCore{
		fakeCore: testCore(testPeerID(t)), createdToken: inviteURI, acceptToken: acceptURI,
		inviteSession:    invite.InteractiveSession{ID: "v6-session", ProtocolVersion: invite.InteractiveSessionV6Schema, Direction: "initiator", State: "awaiting v6 Accept", ExpiresAt: time.Now().Add(time.Minute)},
		acceptSession:    invite.InteractiveSession{ID: "v6-session", ProtocolVersion: invite.InteractiveSessionV6Schema, PeerID: inviterID.String(), Direction: "responder", State: "waiting for v6 initiator", ExpiresAt: time.Now().Add(time.Minute)},
		connectedSession: invite.InteractiveSession{ID: "v6-session", ProtocolVersion: invite.InteractiveSessionV6Schema, PeerID: responderID.String(), Direction: "initiator", State: "bounded connectivity checks", ExpiresAt: time.Now().Add(time.Minute)},
	}
	creator := newModel(context.Background(), core, "test")
	create := issueCommandForTUI(t, &creator, "invite v6")
	if create == nil {
		t.Fatal("invite v6 did not schedule production v6 Invite creation")
	}
	created, ok := create().(inviteCreateResultMsg)
	if !ok || created.err != nil || created.operation != "interactive-v6-created" || created.token != inviteURI {
		t.Fatalf("invite v6 did not return the Core-created v6 envelope: %#v", created)
	}
	parsed, err := invite.ParseInteractiveInviteV6URI(created.token)
	if err != nil || parsed.Initiator != inviterID.String() {
		t.Fatalf("invite v6 did not create a real signed v6 Invite: %v", err)
	}

	responder := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &responder, "connect "+inviteURI); cmd != nil || responder.pendingInvitationReview == nil || responder.pendingInvitationReview.kind != "v6-invite" {
		t.Fatal("connect <URL> did not detect v6 Invite and require consent")
	}
	if expiry, ok := invite.InteractiveV61SessionExpiry(parsed.Profile); !ok || !responder.pendingInvitationReview.session.ExpiresAt.Equal(expiry) {
		t.Fatalf("TUI review did not show the signed 30-minute parent expiry: got=%s want=%s valid=%t", responder.pendingInvitationReview.session.ExpiresAt, expiry, ok)
	}
	if len(core.acceptedBy) != 0 {
		t.Fatal("v6 Invite was accepted before explicit consent")
	}
	acceptCmd := sendKey(&responder, press('y', "y"))
	if acceptCmd == nil {
		t.Fatal("explicit v6 consent did not start the Accept operation")
	}
	accepted, ok := acceptCmd().(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v6-accepted" || accepted.token != acceptURI || !slices.Equal(core.acceptedBy, []peer.ID{inviterID}) {
		t.Fatalf("v6 consent did not produce the signed Accept for the reviewed identity: %#v ids=%v", accepted, core.acceptedBy)
	}

	initiator := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &initiator, "connect "+acceptURI); cmd != nil || initiator.pendingInvitationReview == nil || initiator.pendingInvitationReview.kind != "v6-accept" {
		t.Fatal("connect <URL> did not detect v6 Accept and require responder confirmation")
	}
	if !initiator.pendingInvitationReview.session.ExpiresAt.IsZero() {
		t.Fatal("TUI inferred a new parent-session lifetime from the Accept issue time")
	}
	if !strings.Contains(strings.Join(initiator.renderInteractiveV3PendingReview(180), "\n"), responderID.String()) || len(core.connectedTo) != 0 {
		t.Fatal("v6 Accept review omitted the full responder identity or began dialing early")
	}
	connectCmd := sendKey(&initiator, press('y', "y"))
	if connectCmd == nil {
		t.Fatal("explicit v6 responder confirmation did not start connection")
	}
	connected, ok := connectCmd().(interactiveSessionResultMsg)
	if !ok || connected.err != nil || connected.operation != "interactive-v6-connect" || !slices.Equal(core.connectedTo, []peer.ID{responderID}) {
		t.Fatalf("confirmed v6 responder was not passed to Core: %#v peers=%v", connected, core.connectedTo)
	}
}

func TestInteractiveInviteV7IsDefaultAndUsesOneConnectLifecycle(t *testing.T) {
	inviteURI, acceptURI, inviterID, responderID := makeInteractiveV7PairForTUI(t)
	updateURI := "prnlconnect://session/v7/update/QUI"
	readyURI := "prnlconnect://session/v7/ready/Q0Q"
	core := &interactiveInviteV7FakeCore{
		fakeCore: testCore(testPeerID(t)), inviteURI: inviteURI, acceptURI: acceptURI, updateURI: updateURI, readyURI: readyURI,
		created:  invite.InteractiveSession{ID: "v7-session", ProtocolVersion: invite.InteractiveSessionV7Schema, Direction: "initiator", State: "waiting for acceptance", ExpiresAt: time.Now().Add(invite.InteractiveV7ParentLifetime), SignedInviteRelayCandidateCount: 1},
		response: invite.InteractiveSession{ID: "v7-session", ProtocolVersion: invite.InteractiveSessionV7Schema, State: "waiting for peer readiness"},
	}
	for _, command := range []string{"invite", "invite create"} {
		creator := newModel(context.Background(), core, "test")
		create := issueCommandForTUI(t, &creator, command)
		if create == nil {
			t.Fatalf("ordinary %q did not schedule Invite v7 creation", command)
		}
		created, ok := create().(inviteCreateResultMsg)
		if !ok || created.err != nil || created.operation != "interactive-v7-created" || created.token != inviteURI {
			t.Fatalf("ordinary %q did not create the current signed Invite v7: %#v", command, created)
		}
		updated, _ := creator.Update(created)
		if rendered, ok := updated.(model); !ok || !strings.Contains(strings.Join(rendered.output, "\n"), "Signed Invite includes 1 fresh Relay reservation candidate") {
			t.Fatalf("ordinary %q did not report Relay inclusion from the signed Invite session: %v", command, updated)
		}
	}
	core.created.SignedInviteRelayCandidateCount = 0
	noRelayCreator := newModel(context.Background(), core, "test")
	noRelayCmd := issueCommandForTUI(t, &noRelayCreator, "invite")
	noRelayCreated, ok := noRelayCmd().(inviteCreateResultMsg)
	if !ok || noRelayCreated.err != nil {
		t.Fatalf("ordinary Invite without a ready Relay reservation failed: %#v", noRelayCreated)
	}
	noRelayUpdate, _ := noRelayCreator.Update(noRelayCreated)
	if rendered, ok := noRelayUpdate.(model); !ok || !strings.Contains(strings.Join(rendered.output, "\n"), "Signed Invite includes no fresh Relay reservation candidate") {
		t.Fatalf("ordinary Invite did not explain that no Relay candidate was signed: %v", noRelayUpdate)
	}

	responder := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &responder, "connect "+inviteURI); cmd != nil || responder.pendingInvitationReview == nil || responder.pendingInvitationReview.kind != "v7-invite" {
		t.Fatal("connect <URL> did not require consent and identity review for a v7 Invite")
	}
	if len(core.processed) != 0 {
		t.Fatal("v7 Invite caused processing before explicit TUI approval")
	}
	parsedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || parsedInvite.ParentTTLMillis != uint32(invite.InteractiveV7ParentLifetime/time.Millisecond) {
		t.Fatalf("TUI did not receive the signed 90-minute v7 parent lifetime: parsed=%+v err=%v", parsedInvite, err)
	}
	wantExpiry := time.UnixMilli(parsedInvite.IssuedAtUnixMillis).Add(invite.InteractiveV7ParentLifetime)
	if !responder.pendingInvitationReview.session.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("TUI consent review does not show the signed parent expiry: got=%s want=%s", responder.pendingInvitationReview.session.ExpiresAt, wantExpiry)
	}
	acceptCmd := sendKey(&responder, press('y', "y"))
	accepted, ok := acceptCmd().(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v7-invite" || accepted.token != acceptURI {
		t.Fatalf("v7 consent did not produce the signed Accept exchange: %#v", accepted)
	}
	if len(core.confirmed) != 1 || core.confirmed[0] != inviterID {
		t.Fatalf("v7 Invite signer was not the confirmed participant: %v", core.confirmed)
	}

	initiator := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &initiator, "connect "+acceptURI); cmd != nil || initiator.pendingInvitationReview == nil || initiator.pendingInvitationReview.kind != "v7-accept" {
		t.Fatal("connect <URL> did not require responder identity confirmation for v7 Accept")
	}
	if !strings.Contains(strings.Join(initiator.renderInteractiveV3PendingReview(180), "\n"), responderID.String()) {
		t.Fatal("v7 Accept review did not show the complete responder Peer ID")
	}
	connectCmd := sendKey(&initiator, press('y', "y"))
	connectResult, ok := connectCmd().(inviteCreateResultMsg)
	if !ok || connectResult.err != nil || connectResult.operation != "interactive-v7-accept" || connectResult.token != updateURI {
		t.Fatalf("v7 confirmed Accept did not produce a fresh revision: %#v", connectResult)
	}
	if len(core.confirmed) != 2 || core.confirmed[1] != responderID {
		t.Fatalf("v7 responder identity was not confirmed exactly: %v", core.confirmed)
	}

	for _, token := range []struct {
		uri, operation string
	}{{updateURI, "interactive-v7-update"}, {readyURI, "interactive-v7-ready"}} {
		m := newModel(context.Background(), core, "test")
		cmd := issueCommandForTUI(t, &m, "connect "+token.uri)
		if cmd == nil || m.pendingInvitationReview != nil {
			t.Fatalf("signed v7 %s was not handled by the same connect lifecycle without a redundant identity prompt", token.operation)
		}
		result, ok := cmd().(inviteCreateResultMsg)
		if !ok || result.err != nil || result.operation != token.operation {
			t.Fatalf("signed v7 %s did not advance the lifecycle: %#v", token.operation, result)
		}
	}
	if len(core.confirmed) != 4 || core.confirmed[2] != "" || core.confirmed[3] != "" {
		t.Fatalf("follow-up v7 messages unexpectedly requested another participant confirmation: %v", core.confirmed)
	}
}

func TestSessionStatusShowsLocalAuthorizationAndProofBoundaries(t *testing.T) {
	peerID := testPeerID(t)
	core := testCore(testPeerID(t))
	core.snapshot.InteractiveSessions = []invite.InteractiveSession{{
		ID:                 "session-proof-state",
		PeerID:             peerID.String(),
		Direction:          "responder",
		State:              "proof response sent · peer receipt unknown",
		AuthorizationState: "invite consent confirmed locally",
		ProofState:         "response sent · peer receipt unknown",
	}}
	m := newModel(context.Background(), core, "test")
	if cmd := issueCommandForTUI(t, &m, "session status"); cmd != nil {
		t.Fatal("session status unexpectedly scheduled a background operation")
	}
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "local authorization invite consent confirmed locally") ||
		!strings.Contains(output, "proof response sent · peer receipt unknown") {
		t.Fatalf("TUI hid the local authorization/proof receipt boundary: %s", output)
	}
}

func makeInteractiveV7PairForTUI(t *testing.T) (inviteURI, acceptURI string, inviterID, responderID peer.ID) {
	t.Helper()
	inviterKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	responderKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	inviterID, err = peer.IDFromPrivateKey(inviterKey)
	if err != nil {
		t.Fatal(err)
	}
	responderID, err = peer.IDFromPrivateKey(responderKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	state := invite.InteractiveCandidateStateV3{NetworkID: invite.InteractiveNetworkID, Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, Candidates: []invite.InteractiveCandidateV3{}}
	coreInvite, err := invite.NewInteractiveInviteV4(inviterKey, sessionID, challenge, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	profile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase, SessionID: sessionID,
		IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond), Capabilities: []string{}}
	compactInvite, err := invite.NewInteractiveInviteV7(inviterKey, coreInvite, now, invite.InteractiveICEParametersV5{}, nil, profile)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err = invite.FormatInteractiveInviteV7URI(compactInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err := invite.NewInteractiveAcceptV4(responderKey, coreInvite, state)
	if err != nil {
		t.Fatal(err)
	}
	acceptProfile := profile
	acceptProfile.TranscriptSHA256 = ""
	accept, err := invite.NewInteractiveAcceptV7(responderKey, inviteURI, coreAccept, now, invite.InteractiveICEParametersV5{}, nil, acceptProfile)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err = invite.FormatInteractiveAcceptV7URI(accept, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	return inviteURI, acceptURI, inviterID, responderID
}

func makeInteractiveV5PairForTUI(t *testing.T) (inviteURI, acceptURI string, inviterID, responderID peer.ID) {
	t.Helper()
	inviterKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	responderKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	inviterID, err = peer.IDFromPrivateKey(inviterKey)
	if err != nil {
		t.Fatal(err)
	}
	responderID, err = peer.IDFromPrivateKey(responderKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	state := invite.InteractiveCandidateStateV3{NetworkID: invite.InteractiveNetworkID, Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, Candidates: []invite.InteractiveCandidateV3{}}
	coreInvite, err := invite.NewInteractiveInviteV4(inviterKey, sessionID, challenge, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	coreInviteURI, err := invite.FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	v5Invite, err := invite.NewInteractiveInviteV5(inviterKey, coreInviteURI, invite.InteractiveICEParametersV5{})
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err = invite.FormatInteractiveInviteV5URI(v5Invite)
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err := invite.NewInteractiveAcceptV4(responderKey, coreInvite, state)
	if err != nil {
		t.Fatal(err)
	}
	coreAcceptURI, err := invite.FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	v5Accept, err := invite.NewInteractiveAcceptV5(responderKey, inviteURI, coreAcceptURI, invite.InteractiveICEParametersV5{})
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err = invite.FormatInteractiveAcceptV5URI(v5Accept, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	return inviteURI, acceptURI, inviterID, responderID
}

func makeInteractiveV6PairForTUI(t *testing.T) (inviteURI, acceptURI string, inviterID, responderID peer.ID) {
	t.Helper()
	inviterKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	responderKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	inviterID, err = peer.IDFromPrivateKey(inviterKey)
	if err != nil {
		t.Fatal(err)
	}
	responderID, err = peer.IDFromPrivateKey(responderKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	state := invite.InteractiveCandidateStateV3{NetworkID: invite.InteractiveNetworkID, Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, Candidates: []invite.InteractiveCandidateV3{}}
	coreInvite, err := invite.NewInteractiveInviteV4(inviterKey, sessionID, challenge, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	coreInviteURI, err := invite.FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreV5Invite, err := invite.NewInteractiveInviteV5(inviterKey, coreInviteURI, invite.InteractiveICEParametersV5{})
	if err != nil {
		t.Fatal(err)
	}
	coreV5InviteURI, err := invite.FormatInteractiveInviteV5URI(coreV5Invite)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	inviteProfile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		SessionID: sessionID, TranscriptSHA256: invite.InteractiveV5Digest(coreV5InviteURI),
		IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond), Capabilities: []string{}}
	v6Invite, err := invite.NewInteractiveInviteV61At(inviterKey, coreV5InviteURI, nil, inviteProfile, now)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err = invite.FormatInteractiveInviteV6URI(v6Invite)
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err := invite.NewInteractiveAcceptV4(responderKey, coreInvite, state)
	if err != nil {
		t.Fatal(err)
	}
	coreAcceptURI, err := invite.FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreV5Accept, err := invite.NewInteractiveAcceptV5(responderKey, coreV5InviteURI, coreAcceptURI, invite.InteractiveICEParametersV5{})
	if err != nil {
		t.Fatal(err)
	}
	coreV5AcceptURI, err := invite.FormatInteractiveAcceptV5URI(coreV5Accept, coreV5InviteURI)
	if err != nil {
		t.Fatal(err)
	}
	acceptProfile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		SessionID: sessionID, TranscriptSHA256: invite.InteractiveV5Digest(coreV5AcceptURI),
		IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond), Capabilities: []string{}}
	v6Accept, err := invite.NewInteractiveAcceptV61At(responderKey, inviteURI, coreV5AcceptURI, nil, acceptProfile, now)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err = invite.FormatInteractiveAcceptV6URI(v6Accept, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	return inviteURI, acceptURI, inviterID, responderID
}

func makeInteractiveV4PairForTUI(t *testing.T) (inviteURI, acceptURI string, inviterID, responderID peer.ID) {
	t.Helper()
	inviterKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	responderKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	inviterID, err = peer.IDFromPrivateKey(inviterKey)
	if err != nil {
		t.Fatal(err)
	}
	responderID, err = peer.IDFromPrivateKey(responderKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	state := func() invite.InteractiveCandidateStateV3 {
		return invite.InteractiveCandidateStateV3{NetworkID: invite.InteractiveNetworkID, Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, Candidates: []invite.InteractiveCandidateV3{}}
	}
	inviteValue, err := invite.NewInteractiveInviteV4(inviterKey, sessionID, challenge, state(), nil)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err = invite.FormatInteractiveInviteV4URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := invite.NewInteractiveAcceptV4(responderKey, inviteValue, state())
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err = invite.FormatInteractiveAcceptV4URI(acceptValue, inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	return inviteURI, acceptURI, inviterID, responderID
}

func TestOrdinaryInviteV3CreatesAdvancedV2AndConnectRequiresConsent(t *testing.T) {
	localID, generated, token := makeAdvancedInviteForTUI(t)
	issuerID, err := peer.Decode(generated.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	creator := &advancedInviteFakeCore{fakeCore: testCore(localID), generated: generated}
	modelCreator := newModel(context.Background(), creator, "test")
	create := issueCommandForTUI(t, &modelCreator, "invite v3")
	if create == nil {
		t.Fatal("invite v3 did not start one-way invite creation")
	}
	created, ok := create().(inviteCreateResultMsg)
	if !ok || created.err != nil || created.operation != "ordinary-v3" {
		t.Fatalf("invite v3 did not use the one-way Advanced Invite path: %#v", created)
	}
	updated, copyCmd := modelCreator.Update(created)
	modelCreator = updated.(model)
	if copyCmd == nil || !strings.Contains(modelCreator.lastInvitationToken, "prnlconnect://invite/v2/") {
		t.Fatal("ordinary invite v3 did not retain the existing Advanced Invite v2 wire format")
	}

	// The recipient reuses the already-signed URI. The existing parser verifies
	// signature and issuer identity before presenting an explicit review panel.
	receiverID := testPeerID(t)
	receiver := &advancedInviteFakeCore{fakeCore: testCore(receiverID), generated: generated}
	modelReceiver := newModel(context.Background(), receiver, "test")
	connect := issueCommandForTUI(t, &modelReceiver, "connect "+token)
	if connect != nil || modelReceiver.pendingInvite == nil {
		t.Fatal("connect did not stop at the signed-invite consent panel")
	}
	view := strings.Join(modelReceiver.renderAdvancedInviteReview(120), "\n")
	if !strings.Contains(view, issuerID.String()) || len(receiver.imported) != 0 || len(receiver.connects) != 0 {
		t.Fatal("invite review did not show the full signer identity or started network work early")
	}
	updated, dial := modelReceiver.Update(press('y', "y"))
	modelReceiver = updated.(model)
	if dial == nil {
		t.Fatal("explicit Y did not authorize the reviewed one-way invite")
	}
	result, ok := dial().(advancedInviteConnectResultMsg)
	if !ok || result.err != nil || result.peerID != issuerID || len(receiver.imported) != 1 || len(receiver.connects) != 1 || receiver.connects[0] != issuerID {
		t.Fatalf("confirmed one-way invite did not use the existing Core importer/dialer: %#v", result)
	}
}

func TestInteractiveInviteV3ParserImportsExactLongClipboardAndFileTokens(t *testing.T) {
	localID, responder := testPeerID(t), testPeerID(t)
	core := &interactiveInviteV3FakeCore{
		fakeCore: testCore(localID), responder: responder,
		createdToken: "prnlconnect://session/v3/invite/unused",
		acceptToken:  "prnlconnect://session/v3/accept/unused",
		updateToken:  "prnlconnect://session/v3/candidate-update/unused",
	}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "test")
	m.clipboard = clipboard
	token := "prnlconnect://session/v3/invite/" + strings.Repeat("Ab9_-", 1800)
	clipboard.value = token
	m.commandMode = true
	m.input.Set("invite import-v3 ")
	updated, paste := m.Update(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModCtrl | tea.ModShift}))
	m = updated.(model)
	if paste == nil {
		t.Fatal("Ctrl+Shift+V did not request the current clipboard")
	}
	updated, _ = m.Update(paste())
	m = updated.(model)
	if got := m.input.String(); got != "invite import-v3 "+token {
		t.Fatalf("clipboard paste changed a %d-byte URI: got %d bytes", len(token), len(got)-len("invite import-v3 "))
	}
	updated, dispatch := m.Update(press(tea.KeyEnter, ""))
	m = updated.(model)
	if dispatch == nil {
		t.Fatal("pasted complete v3 command was not dispatched")
	}
	imported, ok := dispatch().(interactiveSessionResultMsg)
	if !ok || imported.operation != "interactive-v3-import-invite" || len(core.imported) != 1 || core.imported[0] != token {
		t.Fatalf("long clipboard URI was not passed byte-for-byte through the TUI parser: result=%#v imported=%d", imported, len(core.imported))
	}
	updated, _ = m.Update(imported)
	m = updated.(model)
	if strings.Contains(strings.Join(m.output, "\n"), token) {
		t.Fatal("long invitation URI leaked into TUI command history or output")
	}

	// Generic URI import must use the unified connect review path.
	generic := "prnlconnect://session/v3/invite/generic-import-token"
	if cmd := func() tea.Cmd {
		m.commandMode = true
		m.input.Set("invite import " + generic)
		updated, command := m.Update(press(tea.KeyEnter, ""))
		m = updated.(model)
		return command
	}(); cmd == nil {
		t.Fatal("generic raw URI import was not dispatched")
	} else {
		result, ok := cmd().(interactiveSessionResultMsg)
		if !ok || result.operation != "interactive-v3-connect-invite" || core.imported[len(core.imported)-1] != generic {
			t.Fatalf("generic URI import did not enter v3 review path: result=%#v", result)
		}
		updated, _ := m.Update(result)
		m = updated.(model)
		if m.pendingInvitationReview == nil {
			t.Fatal("generic URI import skipped the v3 consent panel")
		}
		sendKey(&m, press(tea.KeyEscape, ""))
	}

	path := filepath.Join(t.TempDir(), "v3-invite.txt")
	fileToken := "prnlconnect://session/v3/invite/file-import-token"
	if err := os.WriteFile(path, []byte(fileToken+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.commandMode = true
	m.input.Set("invite import \"" + path + "\"")
	updated, load := m.Update(press(tea.KeyEnter, ""))
	m = updated.(model)
	if load == nil {
		t.Fatal("file invitation import did not start")
	}
	loaded, ok := load().(inviteImportResultMsg)
	if !ok || loaded.err != nil || loaded.token != fileToken {
		t.Fatalf("file import changed or rejected the complete v3 URI: %#v", loaded)
	}
	updated, importCmd := m.Update(loaded)
	m = updated.(model)
	if importCmd == nil {
		t.Fatal("file content was not version-detected and dispatched")
	}
	fileImported, ok := importCmd().(interactiveSessionResultMsg)
	if !ok || fileImported.operation != "interactive-v3-connect-invite" || core.imported[len(core.imported)-1] != fileToken {
		t.Fatalf("file content did not route to v3 Core import: %#v", fileImported)
	}
	updated, _ = m.Update(fileImported)
	m = updated.(model)
	if m.pendingInvitationReview == nil {
		t.Fatal("file import skipped the v3 consent panel")
	}
	sendKey(&m, press(tea.KeyEscape, ""))

	// An explicit v3 file import must not route legacy content into the v3 Core API.
	legacyAddress := "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/" + responder.String()
	legacyToken, err := config.FormatConnectURI(responder, []string{legacyAddress})
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(t.TempDir(), "legacy-link.txt")
	if err := os.WriteFile(legacyPath, []byte(legacyToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.commandMode = true
	m.input.Set("invite import v3 \"" + legacyPath + "\"")
	updated, load = m.Update(press(tea.KeyEnter, ""))
	m = updated.(model)
	if load == nil {
		t.Fatal("explicit v3 file import did not start")
	}
	loaded, ok = load().(inviteImportResultMsg)
	if !ok || loaded.err != nil || loaded.protocol != "v3" {
		t.Fatalf("explicit v3 file import result = %#v", loaded)
	}
	priorImported := len(core.imported)
	updated, rejected := m.Update(loaded)
	m = updated.(model)
	if rejected != nil || len(core.imported) != priorImported || !strings.Contains(strings.Join(m.output, "\n"), "does not contain an Interactive Invite v3 URI") {
		t.Fatal("explicit v3 file import accepted legacy content or called the v3 Core importer")
	}
}

func TestInteractiveInviteV3ParserRejectsMalformedAndIncompleteCommands(t *testing.T) {
	core := &interactiveInviteV3FakeCore{fakeCore: testCore(testPeerID(t)), responder: testPeerID(t)}
	m := newModel(context.Background(), core, "test")
	for _, line := range []string{"invite v3 extra tokens", "invite import-v3", "invite import-accept-v3", "invite import-v3 not-a-uri", "invite import-v3 prnlconnect://session/v3/accept/wrong-kind", "invite nonsense", "invite nonsense extra", "invite nonsense extra words"} {
		m.commandMode = true
		m.input.Set(line)
		updated, cmd := m.Update(press(tea.KeyEnter, ""))
		m = updated.(model)
		if cmd != nil {
			t.Fatalf("invalid or incomplete command %q unexpectedly started work", line)
		}
	}
	output := strings.Join(m.output, "\n")
	for _, hint := range []string{"Usage: invite v3", "Usage: invite import-v3", "file does not contain a supported invitation URI", "expected a v3 Invite URI", "Unknown Invite action", "Unknown or incomplete Invite command"} {
		if !strings.Contains(output, hint) {
			t.Fatalf("incomplete/malformed command output omitted %q: %s", hint, output)
		}
	}
	if len(core.imported) != 0 {
		t.Fatal("malformed URI reached the v3 Core importer")
	}
	manual := issueCommandForTUI(t, &m, "invite 8.8.8.8 4401 -")
	if manual == nil {
		t.Fatal("existing manual public-endpoint Invite form was not preserved")
	}

	m.commandMode = true
	m.input.Set("invite import-v3 ")
	updated, _ := m.Update(tea.PasteMsg{Content: "prnlconnect://session/v3/invite/first\r\nsecond"})
	m = updated.(model)
	if m.input.String() != "invite import-v3 prnlconnect://session/v3/invite/firstsecond" {
		t.Fatal("recognized wrapped Invite URI was not normalized inside its encoded component")
	}
}

func issueCommandForTUI(t *testing.T, m *model, line string) tea.Cmd {
	t.Helper()
	m.commandMode = true
	m.input.Set(line)
	updated, cmd := m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	return cmd
}

func makeAdvancedInviteForTUI(t *testing.T) (peer.ID, config.AdvancedInvite, string) {
	t.Helper()
	localKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	localID, err := peer.IDFromPrivateKey(localKey)
	if err != nil {
		t.Fatal(err)
	}
	issuerKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	issuerID, err := peer.IDFromPrivateKey(issuerKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := config.InviteCandidate{Multiaddr: "/ip4/8.8.8.8/tcp/4101/p2p/" + issuerID.String(), Transport: "tcp", Family: "ipv4", Source: "listener", Claim: "observed-unverified", ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(config.AdvancedInviteLifetime).UnixMilli()}
	value, err := config.NewAdvancedInvite(issuerKey, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []config.InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	link, err := config.FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	return localID, value, link
}

func TestOverviewShowsUnknownNetworkGenerationWithoutInventingAChange(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.Network = node.NetworkStatus{State: "route-selected", IPv4Route: "selected", IPv6Route: "not selected", Generation: 1, Monitoring: "active"}
	m := newModel(context.Background(), core, "0.5.11.4")
	view := strings.Join(m.renderOverview(120), "\n")
	plainView := ansiEscapePattern.ReplaceAllString(view, "")
	if strings.Contains(strings.ToLower(plainView), "generation") || strings.Contains(plainView, "last network change") || !strings.Contains(plainView, "Network  unknown") || m.status.Network.Generation != 1 {
		t.Fatalf("initial network snapshot claimed a change that has not occurred:\n%s", view)
	}
}

func TestViewAdaptsToSmallTerminal(t *testing.T) {
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: testPeerID(t), Addresses: []string{"/ip4/127.0.0.1/tcp/4001"}})
	m := newModel(context.Background(), core, "0.2.2")
	for _, width := range []int{24, 40, 52, 100} {
		m.width, m.height = width, 18
		view := m.View()
		if !strings.Contains(view.Content, "PRNL CONNECT") || !strings.Contains(view.Content, "LOCAL NODE") {
			t.Fatalf("dashboard missing expected sections at width %d:\n%s", width, view.Content)
		}
		if len(strings.Split(view.Content, "\n")) > m.height {
			t.Fatalf("view has more than %d lines", m.height)
		}
		for i, line := range strings.Split(view.Content, "\n") {
			if lineWidth := lipgloss.Width(line); lineWidth > m.width {
				t.Errorf("view line %d has width %d, terminal width is %d: %q", i+1, lineWidth, m.width, line)
			}
		}
	}
}

func TestHeaderKeepsFullPeerIDOutOfTheMainView(t *testing.T) {
	id := testPeerID(t)
	m := newModel(context.Background(), testCore(id), "0.5.14.2.2")
	header := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderHeader(100), "\n"), "")
	if strings.Contains(header, id.String()) || !strings.Contains(header, "LOCAL · ") || !strings.Contains(header, topologySuffixes([]peer.ID{id})[id]) {
		t.Fatalf("header should show a compact local suffix, with full identity in details/diagnostics:\n%s", header)
	}
}

func TestTabsUseCompactNavigationWhenStripWouldClip(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.14.2.2")
	m.activeTab = tabTopology

	compact := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTabs(78), "\n"), "")
	if !strings.Contains(compact, "Topology") || !strings.Contains(compact, "7/9") {
		t.Fatalf("narrow tab strip should identify the active tab and position:\n%s", compact)
	}

	wide := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTabs(98), "\n"), "")
	if !strings.Contains(wide, "Settings") || strings.Contains(wide, "7/9") {
		t.Fatalf("wide tab strip should show all tabs:\n%s", wide)
	}
}

func TestFooterKeepsImportantActionsWithinTerminalWidth(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.14.2.3")
	for _, terminalWidth := range []int{40, 60, 80, 120, 160} {
		innerWidth := terminalWidth - 2
		m.width = terminalWidth
		m.setTab(tabTopology)
		footer := ansiEscapePattern.ReplaceAllString(m.renderFooter(innerWidth), "")
		if got := lipgloss.Width(footer); got > innerWidth {
			t.Fatalf("topology footer is %d cells at terminal width %d", got, terminalWidth)
		}
		for _, action := range []string{"Enter", "Esc", "Y"} {
			if !strings.Contains(footer, action) {
				t.Errorf("topology footer at width %d omitted %q: %s", terminalWidth, action, footer)
			}
		}
		if strings.Contains(footer, "ping") || strings.Contains(footer, "zoom") || strings.Contains(footer, "animate") {
			t.Errorf("topology footer at width %d exposes secondary shortcuts: %s", terminalWidth, footer)
		}
		m.setTab(tabSettings)
		footer = ansiEscapePattern.ReplaceAllString(m.renderFooter(innerWidth), "")
		if got := lipgloss.Width(footer); got > innerWidth {
			t.Fatalf("Settings footer is %d cells at terminal width %d", got, terminalWidth)
		}
		if strings.Contains(footer, "D details") {
			t.Errorf("Settings footer at width %d exposes a secondary shortcut: %s", terminalWidth, footer)
		}
		m.showClipboardActions = true
		m.clipboardActionInvitation = true
		footer = ansiEscapePattern.ReplaceAllString(m.renderFooter(innerWidth), "")
		if got := lipgloss.Width(footer); got > innerWidth {
			t.Fatalf("Invite Actions footer is %d cells at terminal width %d", got, terminalWidth)
		}
		for _, action := range []string{"C", "O", "F", "V"} {
			if !strings.Contains(footer, action) {
				t.Errorf("Invite Actions footer at width %d omitted %q: %s", terminalWidth, action, footer)
			}
		}
		m.showClipboardActions = false
	}

	m.width = 160
	m.setTab(tabTopology)
	help := strings.Join(m.renderHelp(158), "\n")
	for _, action := range []string{"ARROWS", "Enter       Open selection or confirm", "Esc", "Y", "P", "C", "D", "Space", "H", "zoom", "Moving dots are decorative"} {
		if !strings.Contains(help, action) {
			t.Errorf("Help omitted secondary action %q: %s", action, help)
		}
	}
}

func testCore(localID peer.ID, peers ...node.PeerSummary) *fakeCore {
	connected := 0
	for _, info := range peers {
		if info.Connected {
			connected++
		}
	}
	return &fakeCore{
		snapshot: node.Snapshot{
			PeerID:          localID,
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + localID.String()},
			Mode:            "auto-server",
			KnownPeers:      peers,
			ConnectedPeers:  connected,
			Roles:           []string{"peer"},
			ControlReady:    true,
			ControlRevision: 1,
		},
		events: make(chan node.Event, 8),
		rtt:    3 * time.Millisecond,
	}
}

func testPeerID(t *testing.T) peer.ID {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPingTimeoutIsReportedExplicitly(t *testing.T) {
	participant := testPeerID(t)
	core := testCore(testPeerID(t), node.PeerSummary{PeerID: participant, Connected: true})
	core.err = context.DeadlineExceeded
	m := newModel(context.Background(), core, "0.2.2")
	m.applyPingResult(pingResultMsg{peerID: participant, err: context.DeadlineExceeded})
	if !strings.Contains(strings.Join(m.output, "\n"), "Ping timed out") {
		t.Fatalf("timeout was not reported explicitly: %v", m.output)
	}
}

func TestEventHistoryIsBounded(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.2.2")
	for i := 0; i < maxEventHistory+7; i++ {
		m.handleNetworkEvent(node.Event{Kind: "peer-discovered", PeerID: testPeerID(t)})
	}
	if len(m.events) != maxEventHistory {
		t.Fatalf("event history has %d entries, want %d", len(m.events), maxEventHistory)
	}
}

func TestOverviewShowsRegistryRoutesRolesAndControl(t *testing.T) {
	local, first, second := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(local, node.PeerSummary{PeerID: first, Connected: true}, node.PeerSummary{PeerID: second})
	core.snapshot.Roles = []string{"peer", "bootstrap"}
	core.snapshot.Routes = []node.RouteSummary{{Route: node.RouteCandidate{Destination: first.String(), NextHop: first.String()}, Status: "direct"}}
	m := newModel(context.Background(), core, "0.3.4")
	text := strings.Join(m.renderOverview(100), "\n")
	for _, expected := range []string{"1 connected · 2 known", "1 candidates", "peer, bootstrap", "Control", "not configured"} {
		if !strings.Contains(text, expected) {
			t.Errorf("overview missing %q:\n%s", expected, text)
		}
	}
}

func TestPeerRegistryDetailsAndKnowledgeClasses(t *testing.T) {
	local, connected, indirect, historical := testPeerID(t), testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(local,
		node.PeerSummary{PeerID: connected, Connected: true, ActivePaths: []string{"Direct · QUIC · IPv6"},
			ActiveConnections: []node.PeerConnectionSummary{
				{ConnectionType: "Direct", Transport: "TCP", SecurityProtocol: "/noise"},
				{ConnectionType: "Relayed", Transport: "libp2p-relay-v2"},
			},
			Recovery: node.PeerRecoveryStatus{LastSuccessfulStrategy: "coordinated-quic", SelectedTransport: "quic-v1", CoordinationSession: "session-123"}},
		node.PeerSummary{PeerID: indirect},
		node.PeerSummary{PeerID: historical},
	)
	core.snapshot.PeerRecords = []node.PeerRecord{
		{PeerID: connected.String(), Version: "0.3.4", Roles: []string{"peer"}, Capabilities: []string{"dht", "control"}, Transports: []string{"libp2p-tcp"}, ControlProtocols: []string{"/pornaul/control/1.0.0"}, Source: connected.String(), Revision: 3, LastSeen: time.Now(), Confidence: "direct"},
		{PeerID: indirect.String(), Source: connected.String(), Confidence: "indirect"},
		{PeerID: historical.String(), Confidence: "historical"},
	}
	m := newModel(context.Background(), core, "0.3.4")
	m.width, m.height = 100, 28
	table := strings.Join(m.renderPeerTable(100), "\n")
	for _, expected := range []string{"connected", "indirect", "historical"} {
		if !strings.Contains(table, expected) {
			t.Errorf("peer table missing %q:\n%s", expected, table)
		}
	}
	details := strings.Join(m.renderPeerDetails(100, connected), "\n")
	for _, expected := range []string{connected.String(), "0.3.4", "dht, control", "libp2p-tcp", "/pornaul/control/1.0.0", "coordinated-quic", "quic-v1", "session-123", "Active path    Direct · QUIC · IPv6", "Security       /noise · Direct TCP", "Security       not reported (circuit) · Relayed libp2p-relay-v2", "Revision       3", "Last update"} {
		if !strings.Contains(details, expected) {
			t.Errorf("peer details missing %q:\n%s", expected, details)
		}
	}
}

func TestRoutesNavigationDetailsAndResize(t *testing.T) {
	local, first, second := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(local)
	core.snapshot.Routes = []node.RouteSummary{
		{Route: node.RouteCandidate{Destination: first.String(), NextHop: first.String(), LocalTransport: "libp2p-tcp", Plane: "control", Hops: 1, Cost: 2, Revision: 4, Expires: time.Now().Add(time.Minute)}, Status: "direct"},
		{Route: node.RouteCandidate{Destination: second.String(), NextHop: first.String(), LocalTransport: "libp2p-tcp", Plane: "control", Hops: 2, Cost: 5, Revision: 9, Expires: time.Now().Add(time.Minute)}, Status: "candidate"},
		{Route: node.RouteCandidate{Destination: second.String(), NextHop: second.String(), LocalTransport: "libp2p-tcp", Plane: "control", Hops: 1, Cost: 4, Revision: 10, Expires: time.Now().Add(-time.Minute)}, Status: "stale"},
	}
	m := newModel(context.Background(), core, "0.3.4")
	m.setTab(tabRoutes)
	m.width, m.height = 100, 25
	sendKey(&m, press(tea.KeyDown, ""))
	selected := m.selectedRoute
	core.snapshot.Routes[1].Status = "unavailable"
	m.refresh()
	if m.selectedRoute != selected {
		t.Fatal("network refresh reset selected route")
	}
	table := strings.Join(m.renderRoutes(100), "\n")
	for _, expected := range []string{"direct", "unavailable", "stale", "libp2p-tcp"} {
		if !strings.Contains(table, expected) {
			t.Errorf("routes missing %q:\n%s", expected, table)
		}
	}
	sendKey(&m, press(tea.KeyEnter, ""))
	if m.detailRoute != selected {
		t.Fatal("Enter did not open selected route")
	}
	details := strings.Join(m.renderRouteDetails(100, selected), "\n")
	for _, expected := range []string{second.String(), first.String(), "no multi-hop traffic forwarding", "Revision       9"} {
		if !strings.Contains(details, expected) {
			t.Errorf("route details missing %q:\n%s", expected, details)
		}
	}
	sendKey(&m, press(tea.KeyEscape, ""))
	if m.detailRoute != "" {
		t.Fatal("Esc did not close route details")
	}
	for _, width := range []int{24, 40, 80, 100} {
		m.width, m.height = width, 18
		view := m.View().Content
		for _, line := range strings.Split(view, "\n") {
			if lipgloss.Width(line) > width {
				t.Errorf("route view width %d exceeded: %q", width, line)
			}
		}
		if !strings.Contains(ansiEscapePattern.ReplaceAllString(view, ""), "Routes") {
			t.Errorf("active Routes tab hidden at width %d:\n%s", width, view)
		}
	}
}

func TestSettingsTogglesBootstrapWithoutBlockingNavigation(t *testing.T) {
	core := testCore(testPeerID(t))
	m := newModel(context.Background(), core, "0.3.4")
	m.setTab(tabSettings)
	sendKey(&m, press(tea.KeyDown, ""))
	cmd := sendKey(&m, press(tea.KeyEnter, ""))
	if cmd == nil || !m.rolePending {
		t.Fatal("Bootstrap toggle did not start")
	}
	sendKey(&m, press(tea.KeyLeft, ""))
	if m.activeTab != tabTopology {
		t.Fatal("role operation blocked navigation")
	}
	updated, _ := m.Update(cmd())
	m = updated.(model)
	if m.rolePending || !strings.Contains(strings.Join(m.status.Roles, ","), "bootstrap") || len(core.roleChanges) != 1 {
		t.Fatal("Bootstrap role was not enabled")
	}
	m.setTab(tabSettings)
	cmd = sendKey(&m, press(tea.KeyEnter, ""))
	updated, _ = m.Update(cmd())
	m = updated.(model)
	if strings.Contains(strings.Join(m.status.Roles, ","), "bootstrap") {
		t.Fatal("Bootstrap role was not disabled")
	}
	core.err = context.DeadlineExceeded
	cmd = sendKey(&m, press(tea.KeyEnter, ""))
	updated, _ = m.Update(cmd())
	m = updated.(model)
	if !strings.Contains(strings.Join(m.output, "\n"), "role change failed") || m.rolePending {
		t.Fatal("role error was not displayed")
	}
}

func TestRouteAndStateEventsAreReadableAndBounded(t *testing.T) {
	id, hop := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.3.4")
	for _, kind := range []string{"peer-indirect", "peer-state-changed", "route-added", "route-unavailable", "route-withdrawn"} {
		m.handleNetworkEvent(node.Event{Kind: kind, PeerID: id, NextHop: hop, Revision: 3})
	}
	all := strings.Join(m.events, "\n")
	for _, expected := range []string{"Indirect peer learned", "Peer state changed", "Route candidate added", "Route unavailable", "Route withdrawn"} {
		if !strings.Contains(all, expected) {
			t.Errorf("missing event %q: %s", expected, all)
		}
	}
	if len(m.events) > maxEventHistory {
		t.Fatal("event history exceeded limit")
	}
}

func TestPreferredAddressRemainsAValidMultiaddress(t *testing.T) {
	address := "/ip6/::1/tcp/4001"
	if got := preferredAddress([]string{address}); got != address {
		t.Fatalf("preferred address = %q, want complete multiaddress %q", got, address)
	}
}

func TestPreferredListenAddressChoosesNonLoopbackAddress(t *testing.T) {
	id := testPeerID(t).String()
	addresses := []string{
		"/ip4/127.0.0.1/tcp/4001/p2p/" + id,
		"/ip4/192.168.1.20/tcp/4001/p2p/" + id,
	}
	if got := preferredListenAddress(addresses); got != addresses[1] {
		t.Fatalf("preferred listen address = %q, want non-loopback %q", got, addresses[1])
	}
}

func TestKeyboardNavigationKeepsSelectionAndRunsContextActions(t *testing.T) {
	localID := testPeerID(t)
	first := node.PeerSummary{PeerID: testPeerID(t), Connected: true, Addresses: []string{"/ip4/127.0.0.1/tcp/4101"}}
	second := node.PeerSummary{PeerID: testPeerID(t), Addresses: []string{"/ip6/::1/tcp/4102"}}
	core := testCore(localID, first, second)
	m := newModel(context.Background(), core, "0.2.2")

	sendKey(&m, press(tea.KeyRight, ""))
	if m.activeTab != tabPeers {
		t.Fatalf("active tab = %v, want Peers", m.activeTab)
	}
	selected := m.selectedPeer
	sendKey(&m, press(tea.KeyDown, ""))
	if m.selectedPeer == selected || m.selectedPeer != second.PeerID {
		t.Fatalf("selected peer = %s, want second peer %s", m.selectedPeer, second.PeerID)
	}
	m.handleNetworkEvent(node.Event{Kind: "connected", PeerID: first.PeerID})
	if m.selectedPeer != second.PeerID {
		t.Fatalf("network update changed selected peer to %s", m.selectedPeer)
	}

	cmd := sendKey(&m, press('p', "p"))
	if cmd == nil {
		t.Fatal("P did not start ping")
	}
	cmd()
	if len(core.pings) != 1 || core.pings[0] != second.PeerID {
		t.Fatalf("ping targets = %v", core.pings)
	}
	cmd = sendKey(&m, press('c', "c"))
	if cmd == nil {
		t.Fatal("C did not start connect")
	}
	cmd()
	if len(core.connects) != 1 || core.connects[0] != second.PeerID {
		t.Fatalf("connect targets = %v", core.connects)
	}
	sendKey(&m, press(tea.KeyEnter, ""))
	if m.detailPeer != second.PeerID {
		t.Fatalf("Enter opened %s, want %s", m.detailPeer, second.PeerID)
	}
	sendKey(&m, press(tea.KeyEscape, ""))
	if m.detailPeer != "" {
		t.Fatal("Esc did not return from peer details")
	}
}

func TestTabsFocusManualCommandsAndQuitKeys(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.2.2")
	if strings.Contains(m.View().Content, "pornaul ›") {
		t.Fatal("command input should be hidden by default")
	}
	sendKey(&m, press(tea.KeyTab, ""))
	if !m.focusTabs {
		t.Fatal("Tab did not focus the tab strip")
	}
	sendKey(&m, tea.KeyPressMsg(tea.Key{Code: tea.KeyTab, Mod: tea.ModShift}))
	if m.focusTabs {
		t.Fatal("Shift+Tab did not move focus back")
	}
	sendKey(&m, press(':', ":"))
	if !m.commandMode || !strings.Contains(m.View().Content, "pornaul ›") {
		t.Fatal("colon did not open the command prompt")
	}
	for _, r := range "help" {
		sendKey(&m, press(r, string(r)))
	}
	cmd := sendKey(&m, press(tea.KeyEnter, ""))
	if m.commandMode || !strings.Contains(strings.Join(m.output, "\n"), "Peer numbers stay stable") {
		t.Fatalf("manual help command did not run: %v", m.output)
	}
	if cmd != nil {
		t.Fatal("help should not start a background operation")
	}
	cmd = sendKey(&m, press('q', "q"))
	if cmd == nil {
		t.Fatal("Q did not request program shutdown")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("Q command returned %T, want tea.QuitMsg", msg)
	}
	sendKey(&m, press('m', "m"))
	if !m.returnToMenu {
		t.Fatal("M did not request return to the startup menu")
	}
}

func TestTabsWrapAndListsScrollAcrossResize(t *testing.T) {
	core := testCore(testPeerID(t))
	m := newModel(context.Background(), core, "0.2.2")
	m.setTab(tabOverview - 1)
	if m.activeTab != tabConnectivityLab {
		t.Fatalf("previous tab wrapped to %v, want Connectivity Lab", m.activeTab)
	}
	m.setTab(tabSettings + 1)
	if m.activeTab != tabConnectivityLab {
		t.Fatalf("next tab from Settings = %v, want Connectivity Lab", m.activeTab)
	}
	m.setTab(tabConnectivityLab + 1)
	if m.activeTab != tabOverview {
		t.Fatalf("next tab wrapped to %v, want Overview", m.activeTab)
	}
	ids := make([]peer.ID, 30)
	for i := range ids {
		ids[i] = testPeerID(t)
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: ids[i]})
	}
	m.refresh()
	m.setTab(tabPeers)
	m.width, m.height = 48, 14
	for i := 0; i < 20; i++ {
		sendKey(&m, press(tea.KeyDown, ""))
	}
	if m.selectedPeer != ids[20] {
		t.Fatalf("after scrolling selection = %s, want %s", m.selectedPeer, ids[20])
	}
	view := m.View().Content
	if !strings.Contains(view, "earlier") && !strings.Contains(view, "more") {
		t.Fatalf("small viewport did not indicate list scrolling:\n%s", view)
	}
	if len(strings.Split(view, "\n")) > m.height {
		t.Fatalf("resized view exceeds terminal height %d", m.height)
	}
}

func TestBootstrapAddressCanBeCopied(t *testing.T) {
	local := testPeerID(t)
	core := testCore(local)
	core.snapshot.Mode = "bootstrap"
	loopback := "/ip4/127.0.0.1/tcp/4001/p2p/" + local.String()
	lan := "/ip4/192.168.1.2/tcp/4001/p2p/" + local.String()
	core.snapshot.ListenAddresses = []string{loopback, lan}
	m := newModel(context.Background(), core, "0.2.2")
	clipboard := &fakeClipboard{}
	m.clipboard = clipboard
	sendKey(&m, press(tea.KeyDown, ""))
	if m.selectedAddress != 1 {
		t.Fatal("address selection did not move")
	}
	core.snapshot.ListenAddresses = []string{lan, loopback}
	m.refresh()
	if m.selectedAddress != 0 {
		t.Fatal("address selection changed after a snapshot reorder")
	}
	cmd := sendKey(&m, press('y', "y"))
	if cmd == nil {
		t.Fatal("Y did not issue a clipboard command")
	}
	result, ok := cmd().(clipboardCopyResultMsg)
	if !ok || result.err != nil || clipboard.value != lan {
		t.Fatalf("clipboard result = %#v, value = %q", result, clipboard.value)
	}
	updated, _ := m.Update(result)
	m = updated.(model)
	if !strings.Contains(m.output[len(m.output)-1], "Copied to system clipboard") {
		t.Fatalf("copy confirmation missing: %v", m.output)
	}
}

func TestClipboardFailureDoesNotClaimSuccess(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.2.2")
	updated, _ := m.Update(clipboardCopyResultMsg{err: context.DeadlineExceeded})
	m = updated.(model)
	if strings.Contains(strings.Join(m.output, "\n"), "Copied to system clipboard") || !strings.Contains(strings.Join(m.output, "\n"), "Copy failed") {
		t.Fatalf("incorrect clipboard status: %v", m.output)
	}
}

func TestInvitationClipboardFailureOffersExplicitFallbackWithoutPrintingToken(t *testing.T) {
	token := "prnlconnect://session/v1/confirm/secret-token"
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.13.4.3")
	m.lastInvitationToken = token
	updated, _ := m.Update(clipboardCopyResultMsg{address: token, invitation: true, err: errors.New("no clipboard")})
	m = updated.(model)
	output := strings.Join(m.output, "\n")
	view := m.View().Content
	if !m.showClipboardActions || !strings.Contains(output, "System clipboard copy failed") || !strings.Contains(view, "OSC 52") || !strings.Contains(view, "Export latest invitation") || !strings.Contains(view, "View full latest invitation") || strings.Contains(output, token) || strings.Contains(view, token) {
		t.Fatalf("clipboard fallback was missing or exposed the token automatically: %v", m.output)
	}
	m.input.Set("invite show latest")
	if cmd := m.submit(); cmd != nil {
		t.Fatal("explicit invitation display unexpectedly started an async operation")
	}
	if !m.showInvitationToken || strings.Join(m.invitationTokenChunks(12), "") != token {
		t.Fatal("explicit show did not open a complete, scrollable invitation token view")
	}
	if !strings.Contains(m.View().Content, token[:12]) {
		t.Fatal("invitation token view omitted its first visible segment")
	}
	sendKey(&m, press(tea.KeyPgDown, ""))
	if m.invitationTokenOffset == 0 {
		t.Fatal("invitation token view did not scroll to later segments")
	}
	sendKey(&m, press(tea.KeyEscape, ""))
	if m.showInvitationToken {
		t.Fatal("Escape did not close the invitation token view")
	}
}

func TestInvitationExportCreatesNewFileAndNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invite token.txt")
	token := "prnlconnect://session/v1/accept/example"
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.13.4.3")
	m.lastInvitationToken = token
	m.input.Set("invite export latest \"" + path + "\"")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("invitation export was not scheduled")
	}
	result, ok := cmd().(inviteExportResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("invitation export failed: %#v", result)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != token+"\n" {
		t.Fatalf("exported invitation contents = %q", contents)
	}
	m.input.Set("invite export latest \"" + path + "\"")
	second, ok := m.submit()().(inviteExportResultMsg)
	if !ok || second.err == nil {
		t.Fatalf("existing invitation file was overwritten: %#v", second)
	}
	contents, err = os.ReadFile(path)
	if err != nil || string(contents) != token+"\n" {
		t.Fatalf("existing invitation file changed: contents=%q err=%v", contents, err)
	}
}

func TestWizardProfileMenuAndDirectSelection(t *testing.T) {
	setTestUserConfigDir(t)
	customIdentity := filepath.Join(t.TempDir(), "preserved-identity.key")
	profile := config.Config{
		Profile: "alpha", IdentityPath: customIdentity,
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/4211", "/ip4/0.0.0.0/udp/4212/quic-v1"},
		PortMappingMode: "disabled", RelayMode: "disabled", ExternalSTUNMode: "disabled",
		NetworkID: config.NetworkID, EntryPoints: []string{"/ip4/192.0.2.10/tcp/4001/p2p/" + testPeerID(t).String()},
	}
	if err := config.SaveLastRun(profile); err != nil {
		t.Fatal(err)
	}
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	view := m.View().Content
	for _, forbidden := range []string{"Bootstrap Node", "Peer Node", "bootstrap multiaddress", "Port Mapping", "External STUN"} {
		if strings.Contains(view, forbidden) {
			t.Fatalf("startup menu exposed configuration step %q:\n%s", forbidden, view)
		}
	}
	if !strings.Contains(view, "alpha") || !strings.Contains(view, "Create new profile") {
		t.Fatalf("startup menu omitted existing profile or create action:\n%s", view)
	}
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd == nil {
		t.Fatal("selecting an existing profile did not start profile loading")
	}
	msg := cmd()
	updated, quit := m.Update(msg)
	m = updated.(*wizardModel)
	if !m.selected || m.result.Profile != "alpha" || m.result.IdentityPath != customIdentity || !slices.Equal(m.result.ListenAddresses, profile.ListenAddresses) || !slices.Equal(m.result.EntryPoints, profile.EntryPoints) {
		t.Fatalf("existing profile was changed or not selected directly: %+v", m.result)
	}
	if quit == nil {
		t.Fatal("existing profile selection did not exit the chooser")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("profile selection command did not return a quit message")
	}
}

func TestWizardListsAndLoadsIncompleteProfileWithoutReplacingIdentity(t *testing.T) {
	setTestUserConfigDir(t)
	profileDir, err := config.ProfileDir("recoverable")
	if err != nil {
		t.Fatal(err)
	}
	identityPath := filepath.Join(profileDir, "identity.key")
	profile := config.Config{
		Profile: "recoverable", IdentityPath: identityPath,
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: config.NetworkID,
	}
	if err := config.SaveLastRun(profile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(identityPath, []byte("test-owned placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := config.RecentConfigPathFor(profile.Profile)
	if err != nil {
		t.Fatal(err)
	}
	incomplete, err := json.Marshal(map[string]any{
		"profile": profile.Profile, "identity_path": identityPath, "port_mapping_mode": "disabled",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, incomplete, 0600); err != nil {
		t.Fatal(err)
	}

	m := newWizardModel(context.Background(), "test", config.Config{}, false)
	if !strings.Contains(m.View().Content, "recoverable") {
		t.Fatalf("wizard omitted recoverable profile:\n%s", m.View().Content)
	}
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd == nil {
		t.Fatal("selecting recoverable profile did not start loading")
	}
	updated, quit := m.Update(cmd())
	loaded := updated.(*wizardModel)
	if !loaded.selected || loaded.result.IdentityPath != identityPath || len(loaded.result.ListenAddresses) == 0 || loaded.result.PortMappingMode != "disabled" {
		t.Fatalf("wizard did not restore valid profile state and defaults: %+v", loaded.result)
	}
	if quit == nil {
		t.Fatal("profile selection did not quit the wizard")
	}
}

func TestWizardCreatesPeerProfileUsingOnlyName(t *testing.T) {
	setTestUserConfigDir(t)
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardProfile {
		t.Fatal("Create profile did not open the name field")
	}
	m.profile.Set("new-peer")
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected {
		t.Fatalf("new named profile was not accepted: %s", m.message)
	}
	got := m.result
	if got.Profile != "new-peer" || got.Bootstrap || got.IdentityPath == "" || got.NetworkID != config.NetworkID {
		t.Fatalf("new profile defaults are incomplete or not an ordinary Peer: %+v", got)
	}
	if len(got.ListenAddresses) < 4 || got.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/0" || !slices.Contains(got.ListenAddresses, "/ip4/0.0.0.0/udp/0/quic-v1") {
		t.Fatalf("new profile did not request automatic TCP/UDP ports: %v", got.ListenAddresses)
	}
	if got.STUNMode != "auto" || got.ExternalSTUNMode != "auto" || got.ExternalSTUNAllowRussian || got.ExternalSTUNDenyRussian {
		t.Fatalf("new profile STUN defaults are incorrect: %+v", got)
	}
}

func TestWizardRejectsCreatingAnExistingOrBlockedProfile(t *testing.T) {
	setTestUserConfigDir(t)
	profile := config.Config{Profile: "busy", IdentityPath: filepath.Join(t.TempDir(), "busy.key"), ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}}
	if err := config.SaveLastRun(profile); err != nil {
		t.Fatal(err)
	}
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	m.blockedProfile = "busy"
	m.screen = wizardProfile
	m.profile.Set("busy")
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd != nil || m.selected || !strings.Contains(m.message, "already running") {
		t.Fatalf("locked profile was not rejected: selected=%t message=%q", m.selected, m.message)
	}
	m.screen = wizardMenu
	if len(m.visibleProfiles()) != 0 {
		t.Fatal("locked profile remained selectable")
	}
}

func TestWizardMenuShowsCreateFirstProfileWhenEmpty(t *testing.T) {
	setTestUserConfigDir(t)
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	view := m.View().Content
	if !strings.Contains(view, "Create first profile") || !strings.Contains(view, "Quit") {
		t.Fatalf("empty profile menu did not offer first profile creation:\n%s", view)
	}
}

func TestWizardProfilePaginationAndResize(t *testing.T) {
	setTestUserConfigDir(t)
	for _, count := range []int{0, 1, 10, 25, 50, 100} {
		profiles := make([]config.LocalProfile, count)
		for i := range profiles {
			profiles[i] = config.LocalProfile{Name: fmt.Sprintf("peer-%03d", i)}
		}
		for _, height := range []int{10, 24, 50} {
			m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
			m.profiles, m.width, m.height = profiles, 100, height
			view := m.View().Content
			if lines := strings.Split(view, "\n"); len(lines) > height {
				t.Fatalf("count=%d height=%d rendered %d lines", count, height, len(lines))
			}
			for _, required := range []string{"Create", "Quit", "PgUp/PgDn", "profiles"} {
				if !strings.Contains(view, required) {
					t.Fatalf("count=%d height=%d omitted %q:\n%s", count, height, required, view)
				}
			}
			if count == 0 {
				continue
			}
			m.handleKey(press(tea.KeyEnd, ""))
			view = m.View().Content
			if !strings.Contains(view, profiles[count-1].Name) {
				t.Fatalf("End did not keep last profile visible (count=%d height=%d):\n%s", count, height, view)
			}
			if !strings.Contains(view, fmt.Sprintf("%d profiles", count)) {
				t.Fatalf("profile total missing (count=%d height=%d):\n%s", count, height, view)
			}
			m.handleKey(press(tea.KeyHome, ""))
			if m.choices != 0 {
				t.Fatalf("Home selected %d, want first profile", m.choices)
			}
			m.handleKey(press(tea.KeyPgDown, ""))
			if count > m.profilePageSize() && m.currentProfilePage() != 1 {
				t.Fatalf("PageDown selected page %d, want 1 (count=%d height=%d)", m.currentProfilePage(), count, height)
			}
			m.handleKey(press(tea.KeyPgUp, ""))
			if m.currentProfilePage() != 0 {
				t.Fatalf("PageUp selected page %d, want 0", m.currentProfilePage())
			}
			m.choices = count - 1
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
			view = m.View().Content
			if !strings.Contains(view, profiles[count-1].Name) || len(strings.Split(view, "\n")) > 10 {
				t.Fatalf("resize hid selection or overflowed terminal (count=%d):\n%s", count, view)
			}
		}
	}
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	m.width, m.height = 180, 24
	if view := m.View().Content; !strings.Contains(view, "↑/↓ select · PgUp/PgDn page · Enter start · Del delete profile · Q quit") || !strings.Contains(view, "Del immediately removes identity, settings and local state.") {
		t.Fatalf("wide-terminal footer omitted required key help or deletion warning:\n%s", view)
	}
}

func TestWizardDeletesProfilesAndKeepsSelectionInRange(t *testing.T) {
	setTestUserConfigDir(t)
	var dirs []string
	for _, name := range []string{"alpha", "bravo", "charlie"} {
		cfg, err := config.NewPeerProfileConfig(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := config.SaveLastRun(cfg); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg.IdentityPath, []byte("test identity"), 0600); err != nil {
			t.Fatal(err)
		}
		dir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dir)
	}
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	if len(m.profiles) != 3 {
		t.Fatalf("profiles=%d, want 3", len(m.profiles))
	}
	m.choices = 0
	for _, want := range []string{"alpha", "bravo"} {
		selected := m.visibleProfiles()[m.choices].Name
		if selected != want {
			t.Fatalf("selected=%q, want %q", selected, want)
		}
		_, cmd := m.handleKey(press(tea.KeyDelete, ""))
		if cmd == nil || !m.deletePending {
			t.Fatal("Delete did not start profile deletion")
		}
		updated, _ := m.Update(cmd())
		m = updated.(*wizardModel)
	}
	if len(m.profiles) != 1 || m.profiles[0].Name != "charlie" || m.choices != 0 {
		t.Fatalf("profile list/cursor after consecutive deletion: names=%v choice=%d", profileNames(m.profiles), m.choices)
	}
	if _, err := os.Stat(dirs[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first selected profile still exists: %v", err)
	}
	if _, err := os.Stat(dirs[1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second selected profile still exists: %v", err)
	}
	if _, err := os.Stat(dirs[2]); err != nil {
		t.Fatalf("neighbor profile was removed: %v", err)
	}
	_, cmd := m.handleKey(press(tea.KeyDelete, ""))
	if cmd == nil {
		t.Fatal("Delete did not remove the last profile")
	}
	updated, _ := m.Update(cmd())
	m = updated.(*wizardModel)
	if len(m.profiles) != 0 || m.choices != 0 {
		t.Fatalf("single-profile deletion left stale selection: profiles=%d choice=%d", len(m.profiles), m.choices)
	}
	if !strings.Contains(m.View().Content, "Create first profile") || !strings.Contains(m.View().Content, "Quit") {
		t.Fatal("empty profile chooser lost create or quit actions")
	}
}

func TestWizardDeleteReportsBusyProfileWithoutRemovingIt(t *testing.T) {
	setTestUserConfigDir(t)
	cfg, err := config.NewPeerProfileConfig("busy")
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.IdentityPath, []byte("test identity"), 0600); err != nil {
		t.Fatal(err)
	}
	release, err := identity.AcquireProfileLock(cfg.IdentityPath)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	m := newWizardModel(context.Background(), "0.5.16.2", config.Config{}, false)
	_, cmd := m.handleKey(press(tea.KeyDelete, ""))
	updated, _ := m.Update(cmd())
	m = updated.(*wizardModel)
	if len(m.profiles) != 1 || !strings.Contains(strings.ToLower(m.message), "in use") {
		t.Fatalf("busy profile deletion not reported safely: profiles=%d message=%q", len(m.profiles), m.message)
	}
	if _, err := os.Stat(cfg.IdentityPath); err != nil {
		t.Fatalf("busy profile identity was removed: %v", err)
	}
}

func profileNames(profiles []config.LocalProfile) []string {
	names := make([]string, len(profiles))
	for i, profile := range profiles {
		names[i] = profile.Name
	}
	return names
}

func TestCommandPasteDoesNotTriggerNavigation(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.2.2")
	sendKey(&m, press(':', ":"))
	updated, _ := m.Update(tea.PasteMsg{Content: "status"})
	m = updated.(model)
	sendKey(&m, press('q', "q"))
	if !m.commandMode || m.input.String() != "statusq" {
		t.Fatalf("command field lost paste or intercepted q: %q", m.input.String())
	}
}

func TestTUIImportsAndExportsNetworkInvitation(t *testing.T) {
	setTestUserConfigDir(t)
	entry := "/ip4/203.0.113.9/tcp/4001/p2p/" + testPeerID(t).String()
	path := filepath.Join(t.TempDir(), "join-network.json")
	if err := config.WriteNetworkConfig(path, config.DefaultNetworkConfig([]string{entry})); err != nil {
		t.Fatal(err)
	}
	core := testCore(testPeerID(t))
	m := newModel(context.Background(), core, "0.5.5", config.Config{NetworkID: config.NetworkID})
	m.input.Set("network import " + path)
	if msg := m.submit()(); msg == nil {
		t.Fatal("network import returned no result")
	} else {
		updated, _ := m.Update(msg)
		m = updated.(model)
	}
	if !slices.Contains(core.imported, entry) || !slices.Contains(m.settings.EntryPoints, entry) {
		t.Fatalf("entry point was not imported: core=%v settings=%v", core.imported, m.settings.EntryPoints)
	}

	core.exportable = []string{"/ip4/198.51.100.12/tcp/4001/p2p/" + testPeerID(t).String()}
	exportPath := filepath.Join(t.TempDir(), "export.json")
	m.input.Set("network export " + exportPath)
	updated, _ := m.Update(m.submit()())
	m = updated.(model)
	exported, err := config.ReadNetworkConfig(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(exported.EntryPoints, core.exportable[0]) || slices.Contains(exported.EntryPoints, entry) == false {
		t.Fatalf("unexpected exported invitation: %+v", exported)
	}
}

func TestSTUNDiagnosticCommandRequiresExplicitFlag(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true})
	m := newModel(context.Background(), core, "0.5.7")
	m.commandMode = true
	m.status.STUNDiagnostic = false
	m.input.Set("stun 1")
	if cmd := m.submit(); cmd != nil || !strings.Contains(strings.Join(m.output, " "), "disabled") {
		t.Fatalf("diagnostic command should be rejected when the opt-in flag is absent: output=%v", m.output)
	}
	m.status.STUNDiagnostic = true
	m.input.Set("stun 1")
	cmd := m.submit()
	if cmd == nil {
		t.Fatal("enabled diagnostic command did not start")
	}
	msg := cmd()
	result, ok := msg.(stunProbeResultMsg)
	if !ok || result.err != nil || result.peerID != remoteID || len(core.stunProbes) != 1 {
		t.Fatalf("unexpected diagnostic result: %#v; probes=%v", msg, core.stunProbes)
	}
}

func TestOverviewSeparatesConfiguredAndActiveListeners(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.ConfiguredListenAddresses = []string{"/ip4/0.0.0.0/udp/0/quic-v1"}
	core.snapshot.ListeningAddresses = []string{"/ip4/0.0.0.0/udp/45678/quic-v1/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"}
	m := newModel(context.Background(), core, "0.5.7")
	view := strings.Join(m.renderOverview(100), "\n")
	if strings.Contains(view, "/udp/0/quic-v1") || strings.Contains(view, "/udp/45678/quic-v1") || len(m.status.ConfiguredListenAddresses) != 1 || len(m.status.ListeningAddresses) != 1 {
		t.Fatalf("Overview exposed listener diagnostics or Snapshot data changed:\n%s", view)
	}
}

func TestOverviewExplainsAutomaticServiceEligibility(t *testing.T) {
	core := testCore(testPeerID(t))
	core.snapshot.Relay.Mode = "auto"
	core.snapshot.Relay.PolicyReason = "waiting for confirmed public reachability"
	core.snapshot.STUN.PublicQUICCandidates = 0
	core.snapshot.STUN.PolicyReason = "waiting for per-address AutoNAT confirmation of a public UDP/QUIC endpoint"
	m := newModel(context.Background(), core, "0.5.10")
	view := strings.Join(m.renderOverview(120), "\n")
	for _, detail := range []string{"Relay Auto eligibility", "waiting for confirmed public reachability", "STUN public UDP paths", "waiting for per-address AutoNAT confirmation"} {
		if strings.Contains(view, detail) {
			t.Errorf("concise Overview leaked service policy diagnostics %q:\n%s", detail, view)
		}
	}
	if m.status.Relay.PolicyReason == "" || m.status.STUN.PolicyReason == "" {
		t.Fatal("policy diagnostics were removed from the network Snapshot")
	}
	if event := formatEvent(time.Now(), node.Event{Kind: "relay-policy-wait", Err: errors.New("resource threshold reached")}); !strings.Contains(event, "resource threshold reached") {
		t.Fatalf("Relay policy wait reason is missing from Events: %s", event)
	}
}

func TestSTUNDiagnosticDisplaysSubMillisecondRTT(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID), "0.5.7")
	updated, _ := m.Update(stunProbeResultMsg{
		peerID: remoteID,
		result: node.STUNObservation{Endpoint: "192.168.1.20:43122", RTT: 300 * time.Microsecond},
	})
	m = updated.(model)
	output := strings.Join(m.output, " ")
	if !strings.Contains(output, "RTT 300µs") || strings.Contains(output, "RTT 0s") {
		t.Fatalf("sub-millisecond RTT was rounded to zero: %s", output)
	}
}

func press(code rune, text string) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code, Text: text})
}

func sendKey(m *model, msg tea.KeyPressMsg) tea.Cmd {
	_, cmd := m.handleKey(msg)
	return cmd
}

func TestWizardViewFitsResizedTerminal(t *testing.T) {
	setTestUserConfigDir(t)
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.width, m.height = 38, 10
	for i := 0; i < 100; i++ {
		m.profiles = append(m.profiles, config.LocalProfile{Name: fmt.Sprintf("profile-%03d", i)})
	}
	m.choices = 42
	view := m.View()
	if len(strings.Split(view.Content, "\n")) > m.height {
		t.Fatalf("wizard has more than %d lines:\n%s", m.height, view.Content)
	}
	if !strings.Contains(view.Content, "profile-042") {
		t.Fatalf("compact view hid the selected profile or current page:\n%s", view.Content)
	}
	for _, required := range []string{"Create new profile", "Quit", "Page", "Del", "identity", "local state"} {
		if !strings.Contains(view.Content, required) {
			t.Fatalf("compact view omitted %q:\n%s", required, view.Content)
		}
	}
	for i, line := range strings.Split(view.Content, "\n") {
		if width := lipgloss.Width(line); width > m.width {
			t.Errorf("wizard line %d width=%d exceeds terminal width=%d", i+1, width, m.width)
		}
	}
}

func TestExternalProviderSummaryShowsPolicyGroups(t *testing.T) {
	got := externalProviderSummary(node.ExternalSTUNPolicy{})
	for _, want := range []string{"Auto: Cloudflare, Google, STUNProtocol, XCALLY", "optional/manual:", "Flashdance", "Twilio", "Nextcloud", "Telnyx", "FreeSWITCH", "sip.us", "RU: SIPNET", "Russian off", "custom providers are manual only"} {
		if !strings.Contains(got, want) {
			t.Errorf("provider summary %q does not contain %q", got, want)
		}
	}
	allowed := externalProviderSummary(node.ExternalSTUNPolicy{AllowRussian: true, CustomServers: []string{"custom.example:3478"}})
	if !strings.Contains(allowed, "custom.example:3478") || strings.Contains(allowed, "Russian off") {
		t.Fatalf("provider summary did not reflect custom/Russian policy: %q", allowed)
	}
}

func TestCommandOutputWrapsAndScrollsFullDiagnostics(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "test")
	m.activeTab = tabOverview
	m.width, m.height = 36, 14
	diagnostic := "dial failure: " + strings.Repeat("candidate-no-route/", 12) + "context deadline exceeded"
	m.addOutput(errorStyle.Render(diagnostic))

	width := m.width - 2
	rendered := m.renderAllOutput(width)
	plain := make([]string, len(rendered))
	for i, line := range rendered {
		plain[i] = ansiEscapePattern.ReplaceAllString(line, "")
		if got := lipgloss.Width(line); got > width {
			t.Errorf("command output line %d has width %d, exceeds %d", i+1, got, width)
		}
	}
	if got := strings.ReplaceAll(strings.Join(plain[1:], "\n"), "\n", ""); got != diagnostic {
		t.Fatalf("wrapped command output lost diagnostic text: %q", got)
	}

	overviewLineCount := len(m.renderOverview(width))
	m.overviewScroll = overviewLineCount
	view := ansiEscapePattern.ReplaceAllString(m.View().Content, "")
	if !strings.Contains(view, "dial failure:") {
		t.Fatalf("Overview scroll did not expose the beginning of the diagnostic:\n%s", view)
	}

	m.overviewScroll = overviewLineCount + len(rendered)
	view = ansiEscapePattern.ReplaceAllString(m.View().Content, "")
	if !strings.Contains(view, "context deadline exceeded") {
		t.Fatalf("Overview scroll did not expose the end of the diagnostic:\n%s", view)
	}
}

func TestSettingsExposeClockUncertaintyAndProvenance(t *testing.T) {
	offset := 5 * time.Minute
	uncertainty := 150 * time.Millisecond
	m := model{
		status: node.Snapshot{Clock: networkclock.Snapshot{
			Status: "uncertain", PeerState: "peer-consensus", Confidence: "peer agreement only · untrusted as UTC", SourceProvenance: "authenticated PRNL peers · not an absolute UTC source",
			PeerSources: 3, AcceptedObservations: 5, RejectedObservations: 2, ConflictingSources: 1,
			UTCAnchored: false, EstimatedOffset: &offset, Uncertainty: &uncertainty,
			LastPeerObservation: time.Date(2026, 12, 4, 11, 55, 0, 0, time.UTC),
			DetectedJumps:       2, LastJumpAt: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), LastJumpDelta: -5 * time.Minute,
		}},
		settingsDetails: true,
	}
	plain := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderSettings(140), "\n"), "")
	for _, want := range []string{"Clock · local uncertain · peers peer-consensus", "Peer-relative offset · 5m0s", "Measurement uncertainty · 150ms", "Authenticated peer IDs · 3 · independence unproven", "Observations · 5 accepted · 2 rejected", "Conflicting sources · 1", "Trusted UTC anchor · disabled", "untrusted and never verifies UTC", "Detected clock jumps · 2"} {
		if !strings.Contains(plain, want) {
			t.Errorf("Settings clock diagnostics missing %q:\n%s", want, plain)
		}
	}
}

func TestClockDiscontinuityEventIsVisibleInEnglish(t *testing.T) {
	event := node.Event{Kind: "clock-discontinuity-detected", ConnectionDetail: "wall clock diverged from monotonic elapsed by -6h; cause unknown"}
	plain := ansiEscapePattern.ReplaceAllString(formatEvent(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), event), "")
	if !strings.Contains(plain, "Clock discontinuity detected") || !strings.Contains(plain, "-6h") || !strings.Contains(plain, "cause unknown") {
		t.Fatalf("clock event is not informative: %q", plain)
	}
}
