package tui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/connectivitylab"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/node"
)

func TestConnectivityLabRendersActualProgressAndIndeterminateETA(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.activeTab = tabConnectivityLab
	m.labReport = connectivitylab.NewReport(time.Now().Add(-12 * time.Second))
	m.labReport.Stages[0].Status, m.labReport.Stages[0].ElapsedMillis = connectivitylab.Pass, 1000
	m.labReport.Stages[1].Status, m.labReport.Stages[1].ElapsedMillis = connectivitylab.Pass, 2000
	m.labReport.Stages[2].Status = connectivitylab.Running
	m.labReport.Stages[2].ProgressKnown, m.labReport.Stages[2].ProgressDone, m.labReport.Stages[2].ProgressTotal = true, 2, 7
	m.labRunning = true
	view := strings.Join(m.renderConnectivityLab(120), "\n")
	if !strings.Contains(view, "Progress") || !strings.Contains(view, "2/7") || !strings.Contains(view, "Estimated remaining: about") {
		t.Fatalf("Connectivity Lab progress was not based on completed stages/substeps:\n%s", view)
	}
	if strings.Contains(view, "99%") || strings.Contains(view, "100%") {
		t.Fatalf("progress displayed a fabricated percentage:\n%s", view)
	}
}

func TestConnectivityLabWarnsAboutExternalSTUNScopeAndRequests(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	view := strings.Join(m.renderConnectivityLab(160), "\n")
	for _, want := range []string{"up to four short-lived test Cores", "source public IP/UDP endpoint and request timing", "no PRNL Peer ID or application payload", "cannot prove WAN reachability"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Connectivity Lab consent/privacy disclosure omitted %q:\n%s", want, view)
		}
	}
}

func TestConnectivityLabDoesNotShowCompleteBeforeFinalReport(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.activeTab = tabConnectivityLab
	m.labReport = connectivitylab.NewReport(time.Now().Add(-time.Second))
	for i := range m.labReport.Stages {
		m.labReport.Stages[i].Status = connectivitylab.Pass
	}
	m.labRunning = true
	view := strings.Join(m.renderConnectivityLab(120), "\n")
	if strings.Contains(view, fmt.Sprintf("stages %d/%d", len(m.labReport.Stages), len(m.labReport.Stages))) {
		t.Fatalf("the UI showed all stages complete before receiving the final report:\n%s", view)
	}
	m.labReport.Outcome = "INCONCLUSIVE"
	m.labReport.FinishedAt = time.Now()
	m.labRunning = false
	view = strings.Join(m.renderConnectivityLab(120), "\n")
	if !strings.Contains(view, fmt.Sprintf("stages %d/%d", len(m.labReport.Stages), len(m.labReport.Stages))) {
		t.Fatalf("the UI did not show completion after receiving the final report:\n%s", view)
	}
}

func TestConnectivityLabElapsedStopsAtFinishedAt(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	started := time.Now().Add(-time.Minute).Round(time.Second)
	m.labReport = connectivitylab.NewReport(started)
	m.labReport.Outcome = "INCONCLUSIVE"
	m.labReport.FinishedAt = started.Add(7 * time.Second)
	m.labRunning = false
	view := strings.Join(m.renderConnectivityLab(120), "\n")
	if !strings.Contains(view, "elapsed 7s") || !strings.Contains(view, "Finished in 7s") {
		t.Fatalf("finished test elapsed continued past its recorded completion:\n%s", view)
	}
}

func TestConnectivityLabTabRemainsVisibleOnNarrowAndWideLayouts(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.activeTab = tabConnectivityLab
	ansiCodes := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	for _, width := range []int{42, 80, 100, 160} {
		lines := m.renderTabs(width)
		if len(lines) == 0 || !strings.Contains(ansiCodes.ReplaceAllString(lines[0], ""), "Connectivity Lab") {
			t.Fatalf("active Connectivity Lab tab is not visible at width %d: %v", width, lines)
		}
		if lipgloss.Width(lines[0]) > width {
			t.Fatalf("tab bar exceeds width %d: width=%d text=%q", width, lipgloss.Width(lines[0]), lines[0])
		}
	}
}

func TestConnectivityLabCancelAndDetailsKeys(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.activeTab = tabConnectivityLab
	m.labReport = connectivitylab.NewReport(time.Now())
	m.labRunning = true
	canceled := false
	m.labCancel = func() { canceled = true }
	updated, _ := m.Update(press('c', "c"))
	m = updated.(model)
	if !canceled || !m.labRunning {
		t.Fatal("Cancel did not request worker cancellation while preserving the partial report state")
	}
	updated, _ = m.Update(press('d', "d"))
	m = updated.(model)
	if !m.labDetails {
		t.Fatal("Details key did not open the selected stage details")
	}
}

func TestConnectivityLabExportPromptCanCancel(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.activeTab = tabConnectivityLab
	m.commandMode, m.labExportPrompt = true, true
	m.input.Set("/tmp/pornaul-connectivity-test.zip")
	updated, _ := m.Update(press(tea.KeyEscape, "esc"))
	m = updated.(model)
	if m.commandMode || m.labExportPrompt || m.input.String() != "" {
		t.Fatalf("Escape did not fully cancel the export prompt: command=%t export=%t input=%q", m.commandMode, m.labExportPrompt, m.input.String())
	}
}

func TestConnectivityLabStagesRemainMachineReadableAndSanitized(t *testing.T) {
	stage := connectivitylab.Stage{ID: "remote-peer", Name: "Selected peer", Status: connectivitylab.NotRun, Summary: "No remote participant selected."}
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.labReport = connectivitylab.NewReport(time.Now())
	m.applyConnectivityLabStage(stage)
	found := false
	for _, current := range m.labReport.Stages {
		if current.ID == stage.ID {
			found = current.Status == connectivitylab.NotRun
		}
	}
	if !found {
		t.Fatalf("machine-readable stage update failed: %+v", m.labReport.Stages)
	}
	text := connectivitylab.TextReport(m.labReport)
	if strings.Contains(text, "12D3KooW") || strings.Contains(text, "/ip4/") {
		t.Fatalf("sanitized report included endpoint or identity material: %s", text)
	}
}

type blockingPeerHealthCore struct {
	*fakeCore
	started chan struct{}
}

func (c *blockingPeerHealthCore) ControlState(ctx context.Context, _ peer.ID) (control.State, error) {
	close(c.started)
	<-ctx.Done()
	return control.State{}, ctx.Err()
}

func TestConnectivityLabSelectedPeerCheckCancelsAndJoins(t *testing.T) {
	id := peer.ID("diagnostic-peer")
	core := &blockingPeerHealthCore{fakeCore: &fakeCore{events: make(chan node.Event)}, started: make(chan struct{})}
	m := newModel(context.Background(), core, "test")
	m.activeTab = tabConnectivityLab
	m.labSelectedPeer = id
	m.peers[id] = node.PeerSummary{PeerID: id, Connected: true, ConnectionType: "Direct", ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", Direction: "outbound"}}}
	cmd := m.testSelectedLabPeer()
	if cmd == nil || m.labCancel == nil || m.labWorkerDone == nil || !m.labRunning {
		t.Fatal("selected-peer diagnostic did not register its cancellable worker")
	}
	message := make(chan tea.Msg, 1)
	go func() { message <- cmd() }()
	select {
	case <-core.started:
	case <-time.After(time.Second):
		t.Fatal("Control check did not start")
	}
	updated, _ := m.Update(press('c', "c"))
	m = updated.(model)
	select {
	case msg := <-message:
		updated, _ = m.Update(msg)
		m = updated.(model)
	case <-time.After(time.Second):
		t.Fatal("canceled peer check did not return")
	}
	if m.labRunning || m.labCancel != nil || m.labWorkerDone != nil {
		t.Fatal("selected-peer worker did not finish and release its cancellation state")
	}
	if len(m.labReport.Stages) != 1 || !strings.Contains(m.labReport.Stages[0].Summary, "canceled") {
		t.Fatalf("partial peer diagnostic was not retained: %+v", m.labReport.Stages)
	}
}

func TestExistingPeerReportUsesExplicitScope(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.setLabPeerResult(connectivitylab.NotRun, "No connected peer was selected.", nil)
	if m.labReport.Scope != "EXISTING PEER" || len(m.labReport.Stages) != 1 || m.labReport.Stages[0].ID != "remote-peer" {
		t.Fatalf("peer-only diagnostic was mixed with local full-test stages: %+v", m.labReport)
	}
	text := connectivitylab.TextReport(m.labReport)
	if !strings.Contains(text, "EXISTING PEER") || !strings.Contains(text, "does not prove cold private-to-private Genesis") {
		t.Fatalf("peer-only report lacks scope boundaries: %s", text)
	}
}

type assistedConsentFakeCore struct {
	*fakeCore
	target      peer.ID
	chatPayload []string
	controlCall int
	pingCall    int
	history     []p2pchat.Message
}

func (c *assistedConsentFakeCore) ControlState(context.Context, peer.ID) (control.State, error) {
	c.controlCall++
	return control.State{PeerID: c.target.String()}, nil
}

func (c *assistedConsentFakeCore) Ping(context.Context, peer.ID) (time.Duration, error) {
	c.pingCall++
	return 4 * time.Millisecond, nil
}

func (c *assistedConsentFakeCore) SendChat(_ context.Context, id peer.ID, payload string) (p2pchat.Message, error) {
	c.chatPayload = append(c.chatPayload, payload)
	message := p2pchat.Message{PeerID: id.String(), Direction: "outgoing", Payload: payload, Timestamp: time.Now(), Status: "delivered"}
	if strings.Contains(payload, "participation request") {
		start := strings.Index(payload, "reply exactly \"") + len("reply exactly \"")
		end := strings.Index(payload[start:], "\"")
		if start >= len("reply exactly \"") && end >= 0 {
			c.history = append(c.history, p2pchat.Message{PeerID: id.String(), Direction: "incoming", Payload: payload[start : start+end], Timestamp: time.Now().Add(time.Millisecond), Status: "received"})
		}
	}
	return message, nil
}

func (c *assistedConsentFakeCore) ChatHistory(peer.ID) []p2pchat.Message {
	return append([]p2pchat.Message(nil), c.history...)
}

func TestConnectivityLabAssistedWANRequiresConsentBeforeAnyChat(t *testing.T) {
	id := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedConsentFakeCore{fakeCore: &fakeCore{events: make(chan node.Event)}, target: id}
	now := time.Now()
	core.snapshot = validTUIAssistedSnapshot(id, now)
	m := newModel(context.Background(), core, "test")
	m.activeTab = tabConnectivityLab
	m.labSelectedPeer = id
	m.peers[id] = node.PeerSummary{PeerID: id, Connected: true, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", Direction: "outbound"}}}
	updated, _ := m.Update(press('a', "a"))
	m = updated.(model)
	if !m.labAssistedPrompt || m.labRunning || len(core.chatPayload) != 0 || core.controlCall != 0 || core.pingCall != 0 {
		t.Fatal("Assisted WAN prompt initiated traffic before local consent")
	}
	view := strings.Join(m.renderConnectivityLab(120), "\n")
	for _, text := range []string{"independent network", "explicitly agreed", "exact one-time reply", "No new dial", "current path Direct QUIC · outbound"} {
		if !strings.Contains(view, text) {
			t.Fatalf("assisted consent prompt omitted %q:\n%s", text, view)
		}
	}
	updated, _ = m.Update(press('n', "n"))
	m = updated.(model)
	if m.labAssistedPrompt || m.labRunning || len(core.chatPayload) != 0 {
		t.Fatal("declining the consent prompt did not stop before network activity")
	}
	stage := connectivityLabStage(&m.labReport, "remote-wan")
	if stage == nil || stage.Status != connectivitylab.NotRun {
		t.Fatalf("declined assisted run was not preserved as NOT RUN: %+v", m.labReport)
	}
}

func TestConnectivityLabAssistedWANResumesAfterFullTestWithoutRerunningIt(t *testing.T) {
	id := peer.ID("12D3KooWJ7bVwP6ZXkvm9B1EG1gZgqSx9F6y8Qw4rT2u3a5b6c7d")
	core := &assistedConsentFakeCore{fakeCore: &fakeCore{events: make(chan node.Event)}, target: id}
	now := time.Now()
	core.snapshot = validTUIAssistedSnapshot(id, now)
	m := newModel(context.Background(), core, "test")
	m.activeTab = tabConnectivityLab
	m.labSelectedPeer = id
	m.labReport = connectivitylab.NewReport(now.Add(-time.Minute))
	m.labReport.Scope = "LOCAL + EXTERNAL SELF"
	m.labReport.Stages[0] = connectivitylab.Stage{ID: "local-core", Name: "Local Core and listeners", Status: connectivitylab.Pass}
	m.labReport.FinishedAt = now
	m.labReport.Outcome = "LOCAL CHECKS COMPLETE"
	updated, _ := m.Update(press('a', "a"))
	m = updated.(model)
	if !m.labAssistedPrompt {
		t.Fatal("a current authenticated v7 peer did not open the assisted consent prompt")
	}
	updated, cmd := m.Update(press('y', "y"))
	m = updated.(model)
	if cmd == nil || !m.labRunning || m.labReport.FinishedAt.IsZero() == false {
		t.Fatal("consent did not resume the report with an active assisted stage")
	}
	result := cmd()
	updated, _ = m.Update(result)
	m = updated.(model)
	if m.labRunning || core.controlCall != 1 || core.pingCall != 1 || len(core.chatPayload) != 2 {
		t.Fatalf("resumed assisted run did not perform its bounded checks: running=%t control=%d ping=%d chats=%d", m.labRunning, core.controlCall, core.pingCall, len(core.chatPayload))
	}
	if len(m.labReport.Stages) < 2 || m.labReport.Stages[0].ID != "local-core" {
		t.Fatalf("assisted check replaced prior Full Test evidence: %+v", m.labReport.Stages)
	}
	stage := connectivityLabStage(&m.labReport, "remote-wan")
	if stage == nil || stage.Status != connectivitylab.Pass || !strings.Contains(m.labReport.Outcome, "REVERSE DIAL AND COLD JOIN NOT PROVEN") {
		t.Fatalf("assisted result overstated or lost its limitation: stage=%+v report=%+v", stage, m.labReport)
	}
}

func validTUIAssistedSnapshot(id peer.ID, now time.Time) node.Snapshot {
	return node.Snapshot{
		Network: node.NetworkStatus{Generation: 3},
		KnownPeers: []node.PeerSummary{{PeerID: id, Connected: true, ActiveConnections: []node.PeerConnectionSummary{{
			ConnectionType: "Direct", Transport: "QUIC", Direction: "outbound", Opened: now.Add(-time.Minute),
		}}}},
		InteractiveSessions: []invite.InteractiveSession{{
			ID: "tui-v7-session", ProtocolVersion: invite.InteractiveSessionV7Schema, PeerID: id.String(), Direction: "initiator",
			AuthorizationState: "responder Peer ID confirmed locally", ProofState: "response verified locally",
			ExpiresAt: now.Add(time.Minute), CandidateFreshUntil: now.Add(time.Second),
		}},
	}
}

func TestExternalSelfScopeIsPreservedAndExplainsItsLimit(t *testing.T) {
	m := newModel(context.Background(), &fakeCore{events: make(chan node.Event)}, "test")
	m.labReport = connectivitylab.NewReport(time.Now())
	m.labReport.Scope = "LOCAL + EXTERNAL SELF"
	externalStage := connectivityLabStage(&m.labReport, "external-self-test")
	if externalStage == nil {
		t.Fatal("External Self-Test stage is missing from Full Test")
	}
	externalStage.Status = connectivitylab.Unknown
	externalStage.Summary = "same-device public-candidate path"
	text := connectivitylab.TextReport(m.labReport)
	if !strings.Contains(text, "LOCAL + EXTERNAL SELF") || !strings.Contains(text, "cannot prove that packets crossed an external NAT") {
		t.Fatalf("external self report omitted scope limitation: %q", text)
	}
}

func connectivityLabStage(report *connectivitylab.Report, id string) *connectivitylab.Stage {
	for i := range report.Stages {
		if report.Stages[i].ID == id {
			return &report.Stages[i]
		}
	}
	return nil
}
