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
	"github.com/pornaul/pornaul/internal/connectivitylab"
	"github.com/pornaul/pornaul/internal/control"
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
