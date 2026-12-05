package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

// tuiClipboard is deliberately shared by both model instances, matching a
// user's system clipboard while keeping the test independent of desktop APIs.
type tuiClipboard struct{ value string }

func (c *tuiClipboard) Copy(_ context.Context, value string) (string, error) {
	c.value = value
	return "test clipboard", nil
}

func (c *tuiClipboard) Paste(context.Context) (string, error) { return c.value, nil }

func TestInteractiveInviteV3TwoNodeTUIParserAndDispatcherFlow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	coreA, idA := startTUIV3Core(t, ctx)
	coreB, idB := startTUIV3Core(t, ctx)
	if idA == idB {
		t.Fatal("isolated TUI test cores unexpectedly share an identity")
	}
	if err := waitTUIUntil(ctx, func() bool {
		a, b := coreA.Snapshot(), coreB.Snapshot()
		return a.Network.Generation > 0 && b.Network.Generation > 0 && len(a.ListeningAddresses) > 0 && len(b.ListeningAddresses) > 0
	}); err != nil {
		t.Fatalf("test cores did not become ready: %v", err)
	}

	clipboard := &tuiClipboard{}
	modelA := newModel(ctx, coreA, "test")
	modelB := newModel(ctx, coreB, "test")
	modelA.clipboard, modelB.clipboard = clipboard, clipboard
	modelA.width, modelB.width = 120, 120
	modelA.height, modelB.height = 40, 40

	// Direction A -> B, pinned. Create a true Interactive v3 Invite, then use
	// only `connect <URI>` plus the explicit review action on each side.
	issuedMsg := runTUICommand(t, &modelA, "invite interactive-v3 "+idB.String())
	issued, ok := issuedMsg.(inviteCreateResultMsg)
	if !ok || issued.err != nil || issued.operation != "interactive-v3-created" || !strings.Contains(clipboard.value, "/v3/invite/") {
		t.Fatalf("pinned Interactive Invite creation/copy failed: %#v", issuedMsg)
	}
	tampered := issued.token
	if tampered[len(tampered)-1] == 'A' {
		tampered = tampered[:len(tampered)-1] + "B"
	} else {
		tampered = tampered[:len(tampered)-1] + "A"
	}
	badImport := runTUICommand(t, &modelB, "connect "+tampered)
	badResult, ok := badImport.(interactiveSessionResultMsg)
	if !ok || badResult.err == nil || modelB.pendingInvitationReview != nil || coreB.Connected(idA) {
		t.Fatalf("corrupted signed Invite did not fail closed before review/dial: %#v", badImport)
	}
	if strings.Contains(strings.Join(modelB.output, "\n"), tampered) {
		t.Fatal("corrupted Invite token was written to command history")
	}
	importMsg := runTUIClipboardCommand(t, &modelB, "connect ")
	imported, ok := importMsg.(interactiveSessionResultMsg)
	if !ok || imported.err != nil || imported.operation != "interactive-v3-connect-invite" || imported.session.State != "pending explicit accept" || modelB.pendingInvitationReview == nil {
		t.Fatalf("connect did not route v3 Invite to its identity review panel: %#v", importMsg)
	}
	if coreB.Connected(idA) {
		t.Fatal("importing a v3 Invite initiated a connection before explicit acceptance")
	}
	acceptMsg := runTUIReview(t, &modelB)
	accepted, ok := acceptMsg.(inviteCreateResultMsg)
	if !ok || accepted.err != nil || accepted.operation != "interactive-v3-accepted" || !strings.Contains(clipboard.value, "/v3/accept/") {
		t.Fatalf("explicit Accept creation/copy failed: %#v", acceptMsg)
	}
	acceptImport := runTUIClipboardCommand(t, &modelA, "connect ")
	acceptSession, ok := acceptImport.(interactiveSessionResultMsg)
	if !ok || acceptSession.err != nil || acceptSession.operation != "interactive-v3-connect-accept" {
		t.Fatalf("pinned Accept through connect failed: %#v", acceptImport)
	}
	if err := waitTUIUntil(ctx, func() bool {
		return tuiSessionState(coreA, issued.session.ID) == "session authenticated" && tuiDirectConnected(coreA, idB) && tuiDirectConnected(coreB, idA)
	}); err != nil {
		t.Fatalf("pinned TUI exchange did not authenticate a Direct connection: %v · A=%+v", err, coreA.Snapshot().InteractiveSessions)
	}
	if err := waitTUIUntil(ctx, func() bool {
		return !tuiSessionChecksRunning(coreA, issued.session.ID) && !tuiSessionChecksRunning(coreB, issued.session.ID)
	}); err != nil {
		t.Fatalf("pinned connectivity checks did not settle before follow-up actions: %v · A=%+v · B=%+v", err, coreA.Snapshot().InteractiveSessions, coreB.Snapshot().InteractiveSessions)
	}
	if err := waitTUIControl(ctx, coreA, coreB, idA, idB); err != nil {
		t.Fatalf("Control state did not synchronize: %v · A=%+v · B=%+v", err, coreA.Snapshot().ControlRemoteStateCache, coreB.Snapshot().ControlRemoteStateCache)
	}
	assertTUIPing(t, &modelA, idB)
	assertTUIPing(t, &modelB, idA)
	assertTUIChat(t, &modelA, coreB, idA, idB, "v3 TUI · Привет · hello")
	assertTUIChat(t, &modelB, coreA, idB, idA, "reverse · Обратная связь")

	// Direction B -> A, unpinned. The responder's full Peer ID must be shown;
	// the initiator explicitly confirms that exact identity before proof.
	unpinnedMsg := runTUICommand(t, &modelB, "invite interactive-v3")
	unpinned, ok := unpinnedMsg.(inviteCreateResultMsg)
	if !ok || unpinned.err != nil || unpinned.operation != "interactive-v3-created" {
		t.Fatalf("compatibility alias did not create an unpinned Invite: %#v", unpinnedMsg)
	}
	unpinnedImport := runTUIClipboardCommand(t, &modelA, "connect ")
	unpinnedSession, ok := unpinnedImport.(interactiveSessionResultMsg)
	if !ok || unpinnedSession.err != nil || unpinnedSession.session.State != "pending explicit accept" || modelA.pendingInvitationReview == nil {
		t.Fatalf("v3 Invite did not open explicit consent review: %#v", unpinnedImport)
	}
	if !strings.Contains(strings.Join(modelA.output, "\n"), idB.String()) {
		t.Fatal("Invite review did not display the full peer identity")
	}
	unpinnedAccept := runTUIReview(t, &modelA)
	accept, ok := unpinnedAccept.(inviteCreateResultMsg)
	if !ok || accept.err != nil {
		t.Fatalf("unpinned explicit Accept failed: %#v", unpinnedAccept)
	}
	unpinnedImportAccept := runTUIClipboardCommand(t, &modelB, "connect ")
	needsConfirm, ok := unpinnedImportAccept.(interactiveSessionResultMsg)
	if !ok || needsConfirm.err != nil || needsConfirm.session.State != "awaiting responder identity confirmation" || modelB.pendingInvitationReview == nil {
		t.Fatalf("unpinned Accept bypassed explicit identity confirmation: %#v", unpinnedImportAccept)
	}
	confirm := runTUIReview(t, &modelB)
	confirmed, ok := confirm.(interactiveSessionResultMsg)
	if !ok || confirmed.err != nil || confirmed.operation != "interactive-v3-confirm-responder" {
		t.Fatalf("explicit responder identity confirmation failed: %#v", confirm)
	}
	if err := waitTUIUntil(ctx, func() bool { return tuiSessionState(coreB, unpinned.session.ID) == "session authenticated" }); err != nil {
		t.Fatalf("unpinned TUI flow did not complete proof after explicit confirmation: %v", err)
	}
	assertTUIPing(t, &modelA, idB)
	assertTUIPing(t, &modelB, idA)

	// Exercise Candidate Update create/import/approval and authenticated send.
	updateMsg := runTUICommand(t, &modelA, "invite update-v3 create "+issued.session.ID)
	updateCreated, ok := updateMsg.(inviteCreateResultMsg)
	if !ok || updateCreated.err != nil || updateCreated.operation != "interactive-v3-update-created" || !strings.Contains(clipboard.value, "/v3/candidate-update/") {
		t.Fatalf("Candidate Update creation/copy failed: %#v", updateMsg)
	}
	priorAttempts := tuiSessionAttempts(coreB, issued.session.ID)
	updateImport := runTUIClipboardCommand(t, &modelB, "connect ")
	updatePending, ok := updateImport.(interactiveSessionResultMsg)
	if !ok || updatePending.err != nil || updatePending.session.State != "candidate update awaiting local consent" || modelB.pendingInvitationReview == nil {
		t.Fatalf("Candidate Update import did not remain pending approval: %#v", updateImport)
	}
	if got := tuiSessionAttempts(coreB, issued.session.ID); got != priorAttempts {
		t.Fatalf("importing a Candidate Update dialed before approval: attempts %d -> %d", priorAttempts, got)
	}
	approved := runTUIReview(t, &modelB)
	if result, ok := approved.(interactiveSessionResultMsg); !ok || result.err != nil {
		t.Fatalf("explicit Candidate Update approval failed: %#v", approved)
	}
	if err := waitTUIUntil(ctx, func() bool { return !tuiSessionChecksRunning(coreB, issued.session.ID) }); err != nil {
		t.Fatalf("checks after Candidate Update approval did not settle: %v", err)
	}

	// A new update from B is sent only over the authenticated existing path.
	sent := runTUICommand(t, &modelB, "invite update-v3 send "+issued.session.ID)
	if result, ok := sent.(interactiveSessionResultMsg); !ok || result.err != nil {
		if ok {
			t.Fatalf("authenticated Candidate Update send failed: %v · B state=%+v", result.err, coreB.Snapshot().InteractiveSessions)
		}
		t.Fatalf("authenticated Candidate Update send was not dispatched: %#v · B state=%+v", sent, coreB.Snapshot().InteractiveSessions)
	}
	updateCtx, updateCancel := context.WithTimeout(ctx, 15*time.Second)
	defer updateCancel()
	if err := waitTUIUntil(updateCtx, func() bool {
		for _, session := range coreA.Snapshot().InteractiveSessions {
			if session.ID == issued.session.ID && session.CandidateSequence >= 1 && session.State == "candidate update awaiting local consent" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("sent Candidate Update did not arrive as an unapproved update: %v · A=%+v · B=%+v · A_output=%v · B_output=%v", err, coreA.Snapshot().InteractiveSessions, coreB.Snapshot().InteractiveSessions, modelA.output, modelB.output)
	}
	approved = runTUICommand(t, &modelA, "invite update-v3 approve "+issued.session.ID)
	if result, ok := approved.(interactiveSessionResultMsg); !ok || result.err != nil {
		t.Fatalf("locally received Candidate Update approval failed: %#v", approved)
	}

	for name, modelValue := range map[string]*model{"A": &modelA, "B": &modelB} {
		output := strings.Join(modelValue.output, "\n")
		for _, token := range []string{issued.token, accepted.token, unpinned.token, accept.token, updateCreated.token} {
			if token != "" && strings.Contains(output, token) {
				t.Fatalf("%s TUI output leaked a signed URI token", name)
			}
		}
	}
}

func startTUIV3Core(t *testing.T, ctx context.Context) (*node.Node, peer.ID) {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	core, err := node.StartWithOptions(ctx, key, node.Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		PortMappingMode: "disabled", RelayMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", DisableHolePunching: true, Version: "tui-integration-test",
		RegistryPath: filepath.Join(t.TempDir(), "network-state.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	return core, id
}

func typeTUICommand(t *testing.T, m *model, line string) {
	t.Helper()
	updated, _ := m.Update(press(':', ":"))
	*m = updated.(model)
	if !m.commandMode {
		t.Fatal("colon did not open the TUI command field")
	}
	for _, r := range line {
		updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: r, Text: string(r)}))
		*m = updated.(model)
	}
}

func runTUICommand(t *testing.T, m *model, line string) tea.Msg {
	t.Helper()
	typeTUICommand(t, m, line)
	updated, cmd := m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	if cmd == nil {
		return nil
	}
	return runTUICommandEffect(t, m, cmd)
}

func runTUIReview(t *testing.T, m *model) tea.Msg {
	t.Helper()
	if m.pendingInvitationReview == nil {
		t.Fatal("no Interactive v3 review is awaiting user consent")
	}
	updated, cmd := m.Update(press('y', "y"))
	*m = updated.(model)
	if cmd == nil {
		t.Fatal("Y did not dispatch the reviewed Interactive v3 action")
	}
	return runTUICommandEffect(t, m, cmd)
}

func runTUIClipboardCommand(t *testing.T, m *model, prefix string) tea.Msg {
	t.Helper()
	typeTUICommand(t, m, prefix)
	updated, paste := m.Update(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModCtrl | tea.ModShift}))
	*m = updated.(model)
	if paste == nil {
		t.Fatal("Ctrl+Shift+V did not request the application clipboard")
	}
	updated, _ = m.Update(paste())
	*m = updated.(model)
	updated, dispatch := m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	if dispatch == nil {
		t.Fatal("pasted invitation was not dispatched by the TUI command parser")
	}
	return runTUICommandEffect(t, m, dispatch)
}

func runTUICommandEffect(t *testing.T, m *model, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msg := cmd()
	if msg == nil {
		return nil
	}
	updated, followup := m.Update(msg)
	*m = updated.(model)
	if followup != nil {
		runTUICommandEffect(t, m, followup)
	}
	return msg
}

func assertTUIPing(t *testing.T, m *model, id peer.ID) {
	t.Helper()
	msg := runTUICommand(t, m, "ping "+id.String())
	if result, ok := msg.(pingResultMsg); !ok || result.err != nil {
		t.Fatalf("TUI ping failed: %#v", msg)
	}
	if !strings.Contains(strings.Join(m.output, "\n"), "Ping succeeded: "+id.String()) {
		t.Fatalf("successful TUI ping was not reported: %s", strings.Join(m.output, "\n"))
	}
}

func assertTUIChat(t *testing.T, m *model, receiver *node.Node, senderID, id peer.ID, payload string) {
	t.Helper()
	for m.activeTab != tabChat {
		updated, _ := m.Update(press(tea.KeyRight, ""))
		*m = updated.(model)
	}
	m.selectedChatPeer = id
	updated, _ := m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	updated, _ = m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	if !m.chatComposer {
		t.Fatal("Enter did not open the chat composer")
	}
	updated, _ = m.Update(tea.PasteMsg{Content: payload})
	*m = updated.(model)
	updated, cmd := m.Update(press(tea.KeyEnter, ""))
	*m = updated.(model)
	if cmd == nil {
		t.Fatal("Enter did not dispatch the chat message")
	}
	msg := cmd()
	updated, _ = m.Update(msg)
	*m = updated.(model)
	if result, ok := msg.(chatSendResultMsg); !ok || result.err != nil || m.chatNotice != "Delivered · application ACK received" {
		t.Fatalf("TUI chat did not receive the application ACK: %#v notice=%q", msg, m.chatNotice)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := waitTUIUntil(waitCtx, func() bool {
		messages := receiver.ChatHistory(senderID)
		return len(messages) > 0 && messages[len(messages)-1].Payload == payload
	}); err != nil {
		t.Fatalf("remote Chat did not receive the exact Unicode payload %q: %v", payload, err)
	}
}

func tuiDirectConnected(core *node.Node, id peer.ID) bool {
	for _, info := range core.Snapshot().KnownPeers {
		if info.PeerID == id {
			return info.Connected && info.ConnectionType == "Direct"
		}
	}
	return false
}

func waitTUIControl(ctx context.Context, a, b *node.Node, idA, idB peer.ID) error {
	return waitTUIUntil(ctx, func() bool {
		left, right := a.Snapshot(), b.Snapshot()
		return left.ControlReady && right.ControlReady && left.ControlRemoteStateCache.Current > 0 && right.ControlRemoteStateCache.Current > 0 && a.Connected(idB) && b.Connected(idA)
	})
}

func tuiSessionState(core *node.Node, id string) string {
	for _, session := range core.Snapshot().InteractiveSessions {
		if session.ID == id {
			return session.State
		}
	}
	return ""
}

func tuiSessionAttempts(core *node.Node, id string) int {
	for _, session := range core.Snapshot().InteractiveSessions {
		if session.ID == id {
			return session.Attempts
		}
	}
	return -1
}

func tuiSessionChecksRunning(core *node.Node, id string) bool {
	for _, session := range core.Snapshot().InteractiveSessions {
		if session.ID == id {
			return session.ChecksRunning
		}
	}
	return false
}

func waitTUIUntil(ctx context.Context, condition func() bool) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("condition not reached before deadline: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
