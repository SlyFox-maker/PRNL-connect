package tui

import (
	"context"
	"errors"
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
	"github.com/pornaul/pornaul/internal/invite"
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
	return nil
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

func TestSettingsExplainsStartupOnlyChanges(t *testing.T) {
	core := testCore(testPeerID(t))
	m := newModel(context.Background(), core, "0.5.14.3", config.Config{Profile: "local", PortMappingMode: "disabled", EnableLANDiscovery: true})
	m.setTab(tabSettings)
	settings := strings.Join(m.renderSettings(120), "\n")
	for _, value := range []string{"Port Mapping · disabled", "LAN Discovery · enabled", "M returns to the Startup Wizard"} {
		if !strings.Contains(settings, value) {
			t.Fatalf("Settings omitted %q:\n%s", value, settings)
		}
	}
	m.selectedSetting = 7
	m.toggleSelectedRole()
	if len(m.output) == 0 || !strings.Contains(m.output[len(m.output)-1], "Configure this profile") {
		t.Fatalf("startup-only setting did not explain how to change it: %v", m.output)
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
	if !strings.Contains(compact, "Topology") || !strings.Contains(compact, "7/8") {
		t.Fatalf("narrow tab strip should identify the active tab and position:\n%s", compact)
	}

	wide := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTabs(98), "\n"), "")
	if !strings.Contains(wide, "Settings") || strings.Contains(wide, "7/8") {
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
		node.PeerSummary{PeerID: connected, Connected: true, ActivePaths: []string{"Direct · QUIC · IPv6"}, Recovery: node.PeerRecoveryStatus{LastSuccessfulStrategy: "coordinated-quic", SelectedTransport: "quic-v1", CoordinationSession: "session-123"}},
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
	for _, expected := range []string{connected.String(), "0.3.4", "dht, control", "libp2p-tcp", "/pornaul/control/1.0.0", "coordinated-quic", "quic-v1", "session-123", "Active path    Direct · QUIC · IPv6", "Revision       3", "Last update"} {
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
	if m.activeTab != tabSettings {
		t.Fatalf("previous tab wrapped to %v, want Settings", m.activeTab)
	}
	m.setTab(tabSettings + 1)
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

func TestWizardPasteAndEditBootstrapAddress(t *testing.T) {
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.screen = wizardBootstrapAddress
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + testPeerID(t).String()
	m.Update(tea.PasteMsg{Content: address + "\n"})
	if got := m.address.String(); got != address {
		t.Fatalf("pasted address = %q", got)
	}
	m.Update(press(tea.KeyLeft, ""))
	m.Update(press(tea.KeyDelete, ""))
	m.Update(press('q', "q"))
	if m.quit || !strings.HasSuffix(m.address.String(), "q") {
		t.Fatal("typing inside address field triggered global quit")
	}
	m.Update(press(tea.KeyBackspace, ""))
	m.Update(tea.PasteMsg{Content: address[len(address)-1:]})
	if got := m.address.String(); got != address {
		t.Fatalf("edited address = %q", got)
	}
	m.Update(press(tea.KeyEnter, ""))
	wizardContinueToConfirm(t, m)
	if m.screen != wizardConfirm || m.port.String() != "0" {
		t.Fatalf("pasted address rejected: %s", m.message)
	}
}

func TestWizardDirectSystemClipboardPaste(t *testing.T) {
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.screen = wizardBootstrapAddress
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + testPeerID(t).String()
	m.clipboard = &fakeClipboard{value: address}
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModCtrl}))
	if cmd == nil {
		t.Fatal("Ctrl+V did not request system clipboard")
	}
	m.Update(cmd())
	if got := m.address.String(); got != address {
		t.Fatalf("system clipboard paste = %q, want %q", got, address)
	}
	if m.quit {
		t.Fatal("clipboard paste triggered global quit")
	}
}

func TestWizardIgnoresClipboardResultAfterLeavingField(t *testing.T) {
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.screen = wizardBootstrapAddress
	m.clipboard = &fakeClipboard{value: "stale address"}
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModCtrl}))
	m.Update(press(tea.KeyEscape, ""))
	m.Update(cmd())
	if m.address.String() != "" || m.screen != wizardMode {
		t.Fatal("stale clipboard response changed the wizard")
	}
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

func TestWizardBootstrapFlowUsesPersistentIdentityAndDefaultPort(t *testing.T) {
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.screen = wizardMode
	m.profileName = "bootstrap"
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardPort || m.port.String() != "4001" {
		t.Fatalf("bootstrap choice screen=%v port=%q", m.screen, m.port.String())
	}
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardOptions {
		t.Fatalf("port confirmation moved to screen %v", m.screen)
	}
	wizardContinueToConfirm(t, m)
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.IdentityPath != m.identityPath || m.result.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/4001" || !m.result.Bootstrap {
		t.Fatalf("unexpected wizard config: %#v", m.result)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("confirmed wizard did not exit")
	}
}

func TestWizardPeerFlowValidatesBootstrapAndPort(t *testing.T) {
	m := newWizardModel(context.Background(), "0.2.2", config.Config{IdentityPath: "state/node.key"}, false)
	m.screen = wizardMode
	m.Update(press(tea.KeyDown, ""))
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardBootstrapAddress {
		t.Fatalf("peer choice screen = %v", m.screen)
	}
	m.address.Set("invalid")
	m.Update(press(tea.KeyEnter, ""))
	if m.message == "" || m.screen != wizardBootstrapAddress {
		t.Fatal("wizard accepted an invalid bootstrap multiaddress")
	}
	bootstrapID := testPeerID(t)
	m.address.Set("/ip4/127.0.0.1/tcp/4001/p2p/" + bootstrapID.String())
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardOptions || m.port.String() != "0" {
		t.Fatal("peer did not choose automatic port")
	}
	wizardContinueToConfirm(t, m)
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.Bootstrap || m.result.BootstrapPeer != "/ip4/127.0.0.1/tcp/4001/p2p/"+bootstrapID.String() || m.result.IdentityPath != "state/node.key" {
		t.Fatalf("unexpected peer wizard result: %#v", m.result)
	}
}

func TestWizardPeerFlowAcceptsConnectURIWithMultipleAddresses(t *testing.T) {
	bootstrapID := testPeerID(t)
	addresses := []string{
		"/ip4/203.0.113.12/tcp/4101/p2p/" + bootstrapID.String(),
		"/ip6/2001:db8::12/udp/4102/quic-v1/p2p/" + bootstrapID.String(),
	}
	link, err := config.FormatConnectURI(bootstrapID, addresses)
	if err != nil {
		t.Fatal(err)
	}
	m := newWizardModel(context.Background(), "0.5.11.10.1", config.Config{IdentityPath: "state/node.key"}, false)
	m.screen = wizardMode
	m.Update(press(tea.KeyDown, ""))
	m.Update(press(tea.KeyEnter, ""))
	m.address.Set(link)
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardOptions {
		t.Fatalf("wizard did not accept connect link settings: screen=%v message=%q", m.screen, m.message)
	}
	wizardContinueToConfirm(t, m)
	if m.screen != wizardConfirm {
		t.Fatalf("wizard did not accept connect link: screen=%v message=%q", m.screen, m.message)
	}
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.BootstrapPeer != addresses[0] || !slices.Equal(m.result.EntryPoints, addresses) {
		t.Fatalf("wizard invitation config = %#v, want all link endpoints", m.result)
	}
}

func TestWizardPeerFlowReviewsSignedV2AndKeepsInviteEphemeral(t *testing.T) {
	_, value, link := makeAdvancedInviteForTUI(t)
	m := newWizardModel(context.Background(), "0.5.13.2", config.Config{IdentityPath: "state/node.key"}, false)
	m.screen = wizardMode
	m.Update(press(tea.KeyDown, ""))
	m.Update(press(tea.KeyEnter, ""))
	m.address.Set(link)
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardOptions || m.advancedInvite == nil {
		t.Fatalf("wizard did not stage the v2 invite: screen=%d message=%q", m.screen, m.message)
	}
	wizardContinueToConfirm(t, m)
	view := m.View().Content
	for _, want := range []string{"signature valid", value.PeerID, "Observed", "claims unverified locally", "does not prove reachability"} {
		if !strings.Contains(view, want) {
			t.Fatalf("wizard confirmation omitted %q:\n%s", want, view)
		}
	}
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.AdvancedInvite == nil || m.result.BootstrapPeer != "" || len(m.result.EntryPoints) != 0 {
		t.Fatalf("wizard persisted v2 hints as plain entry points: %#v", m.result)
	}
}

func TestWizardOffersPreviousConfiguration(t *testing.T) {
	previous := config.Config{ListenAddresses: []string{"/ip4/0.0.0.0/tcp/4101"}, IdentityPath: "state/id.key", Bootstrap: true}
	m := newWizardModel(context.Background(), "0.2.2", previous, true)
	m.screen = wizardPrevious
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.IdentityPath != previous.IdentityPath || m.result.ListenAddresses[0] != previous.ListenAddresses[0] {
		t.Fatalf("previous configuration was not reused: %#v", m.result)
	}
}

func TestWizardLoadsNamedProfile(t *testing.T) {
	setTestUserConfigDir(t)
	previous := config.Config{Profile: "alpha", Bootstrap: true, ListenAddresses: []string{"/ip4/0.0.0.0/tcp/4201"}, IdentityPath: "ignored"}
	if err := config.SaveLastRun(previous); err != nil {
		t.Fatal(err)
	}
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardProfile {
		t.Fatal("profile field did not open")
	}
	m.profile.Set("alpha")
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd == nil {
		t.Fatal("profile load did not start")
	}
	m.Update(cmd())
	if m.screen != wizardPrevious || m.last.Profile != "alpha" {
		t.Fatalf("profile not loaded: %#v", m.last)
	}
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.IdentityPath == "ignored" || m.result.Profile != "alpha" {
		t.Fatalf("wrong profile identity: %#v", m.result)
	}
}

func TestWizardRejectsLockedProfileAndAllowsAnotherProfile(t *testing.T) {
	m := newWizardModel(context.Background(), "0.5.5", config.Config{}, false)
	m.screen = wizardProfile
	m.blockedProfile = "busy"
	m.profile.Set("busy")
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd != nil || m.screen != wizardProfile || !strings.Contains(m.message, "already running") {
		t.Fatalf("wizard did not reject locked profile: screen=%v message=%q", m.screen, m.message)
	}
	m.profile.Set("new-peer")
	_, cmd = m.Update(press(tea.KeyEnter, ""))
	if cmd == nil || m.message != "Loading profile…" {
		t.Fatalf("wizard did not allow selecting a different profile: message=%q", m.message)
	}
}

func TestWizardImportsPortableNetworkInvitation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.json")
	invitation := config.DefaultNetworkConfig([]string{"/ip4/203.0.113.8/tcp/4001/p2p/" + testPeerID(t).String()})
	if err := config.WriteNetworkConfig(path, invitation); err != nil {
		t.Fatal(err)
	}
	m := newWizardModel(context.Background(), "0.5.5", config.Config{}, false)
	m.screen = wizardNetworkPath
	m.networkPath.Set(path)
	_, cmd := m.Update(press(tea.KeyEnter, ""))
	if cmd == nil {
		t.Fatal("network file validation did not start")
	}
	m.Update(cmd())
	if m.screen != wizardOptions || m.network.NetworkID != config.NetworkID {
		t.Fatalf("invitation not loaded: screen=%d error=%q network=%+v", m.screen, m.message, m.network)
	}
	wizardContinueToConfirm(t, m)
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected || m.result.NetworkID != invitation.NetworkID || !slices.Equal(m.result.EntryPoints, invitation.EntryPoints) || m.result.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/0" {
		t.Fatalf("unexpected imported wizard config: %+v", m.result)
	}
}

func wizardContinueToConfirm(t *testing.T, m *wizardModel) {
	t.Helper()
	if m.screen != wizardOptions {
		t.Fatalf("expected startup options screen, got %d", m.screen)
	}
	for m.choices < 6 {
		m.Update(press(tea.KeyDown, ""))
	}
	m.Update(press(tea.KeyEnter, ""))
	if m.screen != wizardConfirm {
		t.Fatalf("startup options did not continue to confirmation: screen=%d message=%q", m.screen, m.message)
	}
}

func TestWizardStartupOptionsPersistInConfirmedConfig(t *testing.T) {
	setTestUserConfigDir(t)
	m := newWizardModel(context.Background(), "0.5.14.3", config.Config{
		Profile: "opts", IdentityPath: "state/opts.key", Bootstrap: true,
		PortMappingMode: "disabled", RelayMode: "disabled", ExternalSTUNMode: "auto",
		ExternalSTUNDenyRussian: true, EnableLANDiscovery: true,
	}, true)
	m.profileName = "opts"
	m.bootstrap = true
	m.port.Set("4001")
	m.screen = wizardOptions
	m.choices = 3
	m.Update(press(tea.KeyEnter, "")) // Allow Russian providers.
	m.choices = 6
	m.Update(press(tea.KeyEnter, ""))
	m.Update(press(tea.KeyEnter, ""))
	if !m.selected {
		t.Fatalf("wizard did not confirm options: %s", m.message)
	}
	got := m.result
	if got.PortMappingMode != "disabled" || got.RelayMode != "disabled" || got.Relay || got.ExternalSTUNMode != "auto" || !got.ExternalSTUNDenyRussian || !got.ExternalSTUNAllowRussian || !got.EnableLANDiscovery {
		t.Fatalf("startup options lost or changed: %+v", got)
	}
	if err := config.SaveLastRun(got); err != nil {
		t.Fatal(err)
	}
	restored, found, err := config.LoadProfile("opts")
	if err != nil || !found {
		t.Fatalf("restore saved options: found=%t err=%v", found, err)
	}
	if restored.PortMappingMode != got.PortMappingMode || restored.RelayMode != got.RelayMode || restored.ExternalSTUNMode != got.ExternalSTUNMode || restored.ExternalSTUNDenyRussian != got.ExternalSTUNDenyRussian || restored.ExternalSTUNAllowRussian != got.ExternalSTUNAllowRussian || restored.EnableLANDiscovery != got.EnableLANDiscovery {
		t.Fatalf("confirmed startup options did not persist: got=%+v restored=%+v", got, restored)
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
	m := newWizardModel(context.Background(), "0.2.2", config.Config{}, false)
	m.width, m.height = 38, 10
	view := m.View()
	if len(strings.Split(view.Content, "\n")) > m.height {
		t.Fatalf("wizard has more than %d lines:\n%s", m.height, view.Content)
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
