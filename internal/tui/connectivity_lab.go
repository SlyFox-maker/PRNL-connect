package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/connectivitylab"
	"github.com/pornaul/pornaul/internal/control"
)

func (m *model) startConnectivityLab() tea.Cmd {
	if m.labRunning {
		return nil
	}
	runCtx, cancel := context.WithCancel(m.ctx)
	m.labCancel = cancel
	m.labRunning = true
	m.labDetails = false
	m.labReport = connectivitylab.NewReport(time.Now())
	messages := make(chan connectivityLabMsg, 24)
	m.labMessages = messages
	done := make(chan struct{})
	m.labWorkerDone = done
	current, _ := m.core.(connectivitylab.InspectorCore)
	recorder, _ := m.core.(connectivitylab.Recorder)
	go func() {
		defer close(done)
		defer close(messages)
		report := connectivitylab.Run(runCtx, current, recorder, func(stage connectivitylab.Stage) {
			// Keep the bounded queue lossless. In particular, terminal cleanup
			// and cancellation states must not be dropped behind long-stage updates.
			select {
			case messages <- connectivityLabStageMsg{stage: stage}:
			case <-m.ctx.Done():
			}
		})
		select {
		case messages <- connectivityLabDoneMsg{report: report}:
		case <-m.ctx.Done():
		}
	}()
	return waitConnectivityLabMessage(m.ctx, m.labMessages)
}

func waitConnectivityLabMessage(ctx context.Context, messages <-chan connectivityLabMsg) tea.Cmd {
	if messages == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-messages:
			if !ok {
				return nil
			}
			return msg
		}
	}
}

func (m *model) applyConnectivityLabStage(stage connectivitylab.Stage) {
	for i := range m.labReport.Stages {
		if m.labReport.Stages[i].ID == stage.ID {
			m.labReport.Stages[i] = stage
			return
		}
	}
	m.labReport.Stages = append(m.labReport.Stages, stage)
}

func (m *model) stopConnectivityLabAndWait() {
	if m.labCancel != nil {
		m.labCancel()
	}
	if m.labWorkerDone != nil {
		<-m.labWorkerDone
	}
}

func (m *model) handleConnectivityLabKey(key tea.Key) (bool, tea.Cmd) {
	text := strings.ToLower(topologyKeyText(key))
	if m.labAssistedPrompt {
		switch {
		case key.Code == tea.KeyEscape || text == "n":
			m.labAssistedPrompt = false
			m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: "The local operator declined the assisted WAN check."})
		case text == "y":
			m.labAssistedPrompt = false
			return true, m.startAssistedWANCheck()
		}
		return true, nil
	}
	if m.labPeerPicker {
		switch {
		case key.Code == tea.KeyEscape:
			m.labPeerPicker = false
		case key.Code == tea.KeyUp:
			m.moveSelection(-1)
		case key.Code == tea.KeyDown:
			m.moveSelection(1)
		case text == "t":
			m.labPeerPicker = false
			return true, m.testSelectedLabPeer()
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
			m.labPeerPicker = false
		}
		return true, nil
	}
	switch {
	case key.Code == tea.KeyEscape && m.labDetails:
		m.labDetails = false
		return true, nil
	case key.Code == tea.KeyEscape && m.labRunning:
		if m.labCancel != nil {
			m.labCancel()
		}
		return true, nil
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		m.labDetails = !m.labDetails
		return true, nil
	case text == "s":
		return true, m.startConnectivityLab()
	case text == "c" && m.labRunning:
		if m.labCancel != nil {
			m.labCancel()
		}
		return true, nil
	case text == "d":
		m.labDetails = !m.labDetails
		return true, nil
	case text == "y":
		return true, m.copyConnectivityLabReport()
	case text == "x":
		if m.labReport.StartedAt.IsZero() {
			m.addOutput(warningStyle.Render("Run Full Connectivity Test before exporting a report."))
			return true, nil
		}
		m.commandMode, m.labExportPrompt = true, true
		m.input.Set(filepath.Join(os.TempDir(), fmt.Sprintf("pornaul-connectivity-%s.zip", time.Now().Format("20060102-150405"))))
		return true, nil
	case text == "i":
		m.commandMode = true
		m.input.Set("connect ")
		m.addOutput("Paste an Invite/Accept value or use the terminal paste shortcut. Enter continues through the existing Invite v7 signature, peer-review, consent, and connectivity lifecycle.")
		return true, nil
	case text == "p":
		if len(m.peerIDs) == 0 {
			m.addOutput(warningStyle.Render("No known peers are available to select. Import a signed Invite with I."))
			return true, nil
		}
		if m.labSelectedPeer == "" {
			m.labSelectedPeer = m.peerIDs[0]
		}
		m.labPeerPicker = true
		return true, nil
	case text == "t" && m.labSelectedPeer != "":
		return true, m.testSelectedLabPeer()
	case text == "a":
		return true, m.requestAssistedWANConsent()
	case key.Code == tea.KeyUp:
		m.moveSelection(-1)
		return true, nil
	case key.Code == tea.KeyDown:
		m.moveSelection(1)
		return true, nil
	}
	return false, nil
}

func (m *model) requestAssistedWANConsent() tea.Cmd {
	if m.labRunning {
		m.addOutput(warningStyle.Render("Wait for the current Connectivity Lab stage to finish or cancel it first."))
		return nil
	}
	if m.labSelectedPeer == "" {
		m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: "No participant is selected. Choose a connected peer with P or import and connect to a signed Invite with I."})
		return nil
	}
	current, ok := m.core.(connectivitylab.AssistedWANCore)
	if !ok {
		m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: "The running Core does not expose bounded Chat, Control, Ping, and session diagnostics."})
		return nil
	}
	_, ready, reason := connectivitylab.AssistedWANPrerequisite(current.Snapshot(), m.labSelectedPeer, time.Now())
	if !ready {
		m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: reason})
		return nil
	}
	m.labAssistedPrompt = true
	return nil
}

func (m *model) startAssistedWANCheck() tea.Cmd {
	if m.labRunning {
		return nil
	}
	current, ok := m.core.(connectivitylab.AssistedWANCore)
	if !ok {
		m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: "The running Core does not expose the required bounded diagnostics."})
		return nil
	}
	target := m.labSelectedPeer
	if _, ready, reason := connectivitylab.AssistedWANPrerequisite(current.Snapshot(), target, time.Now()); !ready {
		m.setLabAssistedResult(connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.NotRun, Summary: reason})
		return nil
	}
	if m.labReport.StartedAt.IsZero() {
		m.labReport = newAssistedWANReport(time.Now())
	}
	started := time.Now()
	reportStartedAt := m.labReport.StartedAt
	stage := connectivitylab.Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: connectivitylab.Running,
		Summary: "Sending a one-time Chat consent request over the existing connection; no connectivity probes run until the selected peer replies.", StartedElapsed: started.Sub(reportStartedAt).Milliseconds()}
	m.applyConnectivityLabStage(stage)
	m.labReport.FinishedAt = time.Time{}
	m.labReport.Outcome = "ASSISTED WAN CHECK RUNNING · WAITING FOR REMOTE OPERATOR CONSENT"
	m.labRunning = true
	ctx, cancel := context.WithCancel(m.ctx)
	m.labCancel = cancel
	done := make(chan struct{})
	m.labWorkerDone = done
	return func() tea.Msg {
		defer close(done)
		defer cancel()
		result := connectivitylab.RunAssistedWAN(ctx, current, target, true)
		result.StartedElapsed = started.Sub(reportStartedAt).Milliseconds()
		return labPeerResultMsg{stage: result}
	}
}

func (m *model) testSelectedLabPeer() tea.Cmd {
	if m.labRunning {
		m.addOutput(warningStyle.Render("Wait for the current Full Connectivity Test to finish or cancel it first."))
		return nil
	}
	id := m.labSelectedPeer
	if id == "" {
		m.addOutput(warningStyle.Render("Select a peer with P before starting a peer check."))
		return nil
	}
	peerStatus, exists := m.peers[id]
	if !exists || !peerStatus.Connected {
		m.setLabPeerResult(connectivitylab.NotRun, "The selected peer has no current authenticated connection. Import a signed Invite to use the standard consent-reviewed lifecycle.", nil)
		return nil
	}
	if state, ok := m.core.(interface {
		ControlState(context.Context, peer.ID) (control.State, error)
	}); ok {
		m.labRunning = true
		if m.labReport.StartedAt.IsZero() {
			m.labReport = newExistingPeerReport(time.Now())
		}
		started := time.Now()
		startedElapsed := started.Sub(m.labReport.StartedAt).Milliseconds()
		peerDetails := m.labPeerDetails(id)
		m.applyConnectivityLabStage(connectivitylab.Stage{ID: "remote-peer", Name: "Selected authenticated peer", Status: connectivitylab.Running,
			Summary:        "Checking the existing authenticated path; this does not create or replace a connection.",
			StartedElapsed: startedElapsed})
		ctx, cancel := context.WithCancel(m.ctx)
		m.labCancel = cancel
		done := make(chan struct{})
		m.labWorkerDone = done
		return func() tea.Msg {
			defer close(done)
			defer cancel()
			stage := connectivitylab.Stage{ID: "remote-peer", Name: "Selected authenticated peer", Status: connectivitylab.Running, Summary: "Checking the existing authenticated path; this does not create or replace a connection."}
			stage.StartedElapsed = startedElapsed
			finish := func() tea.Msg {
				stage.ElapsedMillis = time.Since(started).Milliseconds()
				stage.Details = append(stage.Details, peerDetails...)
				stage.Details = append(stage.Details, "No existing connection was closed or replaced.")
				return labPeerResultMsg{stage: stage}
			}
			controlCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			controlCtx = network.WithNoDial(controlCtx, "Connectivity Lab peer checks use the current authenticated connection only")
			_, err := state.ControlState(controlCtx, id)
			cancel()
			if err != nil {
				stage.Details = append(stage.Details, "Control diagnostic: "+connectivitylab.SanitizeText(err.Error()))
				if ctx.Err() != nil {
					stage.Status, stage.Summary = connectivitylab.Unknown, "Existing-peer diagnostic canceled; the connection was left intact."
				} else {
					stage.Status, stage.Summary = connectivitylab.Fail, "Control check failed on the existing peer connection."
				}
				return finish()
			} else {
				pingCtx, stop := context.WithTimeout(ctx, 10*time.Second)
				pingCtx = network.WithNoDial(pingCtx, "Connectivity Lab peer checks use the current authenticated connection only")
				_, err = m.core.Ping(pingCtx, id)
				stop()
				if err != nil {
					stage.Details = append(stage.Details, "Ping diagnostic: "+connectivitylab.SanitizeText(err.Error()))
					if ctx.Err() != nil {
						stage.Status, stage.Summary = connectivitylab.Unknown, "Existing-peer diagnostic canceled; the connection was left intact."
					} else {
						stage.Status, stage.Summary = connectivitylab.Fail, "Ping failed on the existing authenticated peer connection."
					}
				} else {
					stage.Status, stage.Summary = connectivitylab.Pass, "Control and outbound Ping passed on the existing authenticated connection."
					stage.Details = append(stage.Details, "Inbound Ping and Chat are not run: the remote peer has not separately consented to a diagnostic message exchange.")
				}
			}
			return finish()
		}
	}
	m.setLabPeerResult(connectivitylab.Unknown, "The running Core does not expose Control state diagnostics.", nil)
	return nil
}

func (m *model) labPeerDetails(id peer.ID) []string {
	details := []string{}
	if summary, ok := m.peers[id]; ok {
		if len(summary.ActiveConnections) == 0 {
			details = append(details, "Authenticated connection direction: unknown; no active connection record is available.")
		}
		for _, connection := range summary.ActiveConnections {
			details = append(details, fmt.Sprintf("Actual connection: %s %s, %s.", nonempty(connection.ConnectionType), nonempty(connection.Transport), nonempty(connection.Direction)))
		}
	}
	found := false
	for _, session := range m.status.InteractiveSessions {
		if session.PeerID != id.String() {
			continue
		}
		found = true
		details = append(details, fmt.Sprintf("Invite v%d role=%s; local state=%s; authorization=%s; proof=%s.", session.ProtocolVersion, nonempty(session.Direction), nonempty(session.State), nonempty(session.AuthorizationState), nonempty(session.ProofState)))
		if session.ProtocolVersion == 7 {
			details = append(details, fmt.Sprintf("v7 candidates=%d, attempts=%d, ICE=%s, nominated=%t, selected predictor=%s.", session.CandidateCount, session.Attempts, nonempty(session.ICEStatus), session.ICENominated, nonempty(session.ICESelectedPredictionModel)))
		}
	}
	if !found {
		details = append(details, "Invite role and session proof: UNKNOWN; no matching local Invite session is present in the current Core snapshot.")
	}
	return details
}

type labPeerResultMsg struct{ stage connectivitylab.Stage }

func (m *model) setLabPeerResult(status connectivitylab.Status, summary string, details []string) {
	stage := connectivitylab.Stage{ID: "remote-peer", Name: "Selected authenticated peer", Status: status, Summary: summary, Details: details}
	if m.labReport.StartedAt.IsZero() {
		m.labReport = newExistingPeerReport(time.Now())
	} else {
		for _, existing := range m.labReport.Stages {
			if existing.ID != "remote-peer" && existing.Status != connectivitylab.Pending {
				if m.labReport.Scope == "LOCAL + EXTERNAL SELF" {
					m.labReport.Scope = "LOCAL + EXTERNAL SELF + EXISTING PEER"
				} else {
					m.labReport.Scope = "LOCAL + EXISTING PEER"
				}
				break
			}
		}
		if m.labReport.Scope == "" || m.labReport.Scope == "LOCAL" {
			m.labReport.Scope = "EXISTING PEER"
		}
	}
	m.applyConnectivityLabStage(stage)
	peerOnlyReport := m.labReport.Scope == "EXISTING PEER" && len(m.labReport.Stages) == 1 && m.labReport.Stages[0].ID == "remote-peer"
	if peerOnlyReport {
		m.labReport.FinishedAt = time.Now()
		switch status {
		case connectivitylab.Pass:
			m.labReport.Outcome = "EXISTING PEER CHECK COMPLETE"
		case connectivitylab.Fail:
			m.labReport.Outcome = "EXISTING PEER CHECK FOUND AN ISSUE"
		default:
			m.labReport.Outcome = "EXISTING PEER CHECK · " + string(status)
		}
	} else if m.labReport.Scope == "LOCAL + EXISTING PEER" || m.labReport.Scope == "LOCAL + EXTERNAL SELF + EXISTING PEER" {
		m.labReport.FinishedAt = time.Now()
		switch status {
		case connectivitylab.Pass:
			m.labReport.Outcome = "LOCAL CHECKS COMPLETE · EXISTING PEER HEALTH PASS · COLD/WAN STILL UNPROVEN"
		case connectivitylab.Fail:
			m.labReport.Outcome = "LOCAL CHECKS COMPLETE · EXISTING PEER ISSUE FOUND"
		default:
			m.labReport.Outcome = "LOCAL CHECKS COMPLETE · EXISTING PEER CHECK · " + string(status)
		}
	}
}

func (m *model) setLabAssistedResult(stage connectivitylab.Stage) {
	if stage.ID == "" {
		stage.ID = "remote-wan"
	}
	if stage.Name == "" {
		stage.Name = "Assisted WAN · existing authenticated v7 path"
	}
	if m.labReport.StartedAt.IsZero() {
		m.labReport = newAssistedWANReport(time.Now())
	}
	if m.labReport.Scope == "" || m.labReport.Scope == "LOCAL" {
		m.labReport.Scope = "LOCAL + ASSISTED WAN"
	} else if !strings.Contains(m.labReport.Scope, "ASSISTED WAN") {
		m.labReport.Scope += " + ASSISTED WAN"
	}
	m.applyConnectivityLabStage(stage)
	m.labReport.FinishedAt = time.Now()
	switch stage.Status {
	case connectivitylab.Pass:
		m.labReport.Outcome = "ASSISTED EXISTING-PATH CHECK PASS · REVERSE DIAL AND COLD JOIN NOT PROVEN"
	case connectivitylab.Fail:
		m.labReport.Outcome = "ASSISTED EXISTING-PATH CHECK FOUND AN ISSUE"
	case connectivitylab.Inconclusive:
		m.labReport.Outcome = "ASSISTED EXISTING-PATH CHECK · INCONCLUSIVE"
	default:
		m.labReport.Outcome = "ASSISTED EXISTING-PATH CHECK · " + string(stage.Status)
	}
}

func newAssistedWANReport(now time.Time) connectivitylab.Report {
	return connectivitylab.Report{SchemaVersion: connectivitylab.SchemaVersion, Scope: "ASSISTED WAN", Outcome: "RUNNING", StartedAt: now}
}

func newExistingPeerReport(now time.Time) connectivitylab.Report {
	report := connectivitylab.NewReport(now)
	report.Scope = "EXISTING PEER"
	report.Stages = []connectivitylab.Stage{{ID: "remote-peer", Name: "Selected authenticated peer", Status: connectivitylab.Pending}}
	return report
}

func (m *model) renderConnectivityLab(width int) []string {
	lines := []string{headingStyle.Render("FULL CONNECTIVITY TEST"),
		"A complete local diagnostic uses temporary identities and random listeners. Existing profile connections remain untouched.",
		"LOCAL loopback success is not WAN or NAT traversal evidence.", ""}
	if m.labReport.StartedAt.IsZero() {
		lines = append(lines, connectedStyle.Render("Ready · press S to start the full test."),
			"The test reads the current Core, runs NAT Inspector under its existing policy, checks signed external candidates in both Invite directions with fresh disposable identities when allowed, validates isolated v7 transports, then runs separate Relay/DCUtR and Recovery checks.",
			"A remote peer is optional. Import one with I; the standard Invite v7 consent and identity review still applies.",
			warningStyle.Render("If allowed by the profile, Full Test may contact the approved External STUN provider from the running Core and up to four short-lived test Cores (two per Invite direction). The provider sees the source public IP/UDP endpoint and request timing; the Binding request carries no PRNL Peer ID or application payload. Same-device success cannot prove WAN reachability."), "")
	} else {
		completed, total, running := 0, len(m.labReport.Stages), false
		for _, stage := range m.labReport.Stages {
			if stage.Status == connectivitylab.Running {
				running = true
			}
			if stage.Status != connectivitylab.Pending && stage.Status != connectivitylab.Running {
				completed++
			}
		}
		// The worker emits the completed cleanup stage immediately before it
		// publishes the formed report. Keep the bar below full until that final
		// report message arrives.
		if m.labRunning && total > 0 && completed == total {
			completed--
		}
		elapsedUntil := time.Now()
		if !m.labReport.FinishedAt.IsZero() {
			elapsedUntil = m.labReport.FinishedAt
		}
		elapsed := elapsedUntil.Sub(m.labReport.StartedAt).Round(time.Second)
		if elapsed < 0 {
			elapsed = 0
		}
		lines = append(lines, fmt.Sprintf("%s · elapsed %s · stages %d/%d", m.labReport.Outcome, elapsed, completed, total))
		if running {
			lines = append(lines, renderLabProgress(completed, total, width))
			lines = append(lines, "Estimated remaining: "+estimateLabRemaining(m.labReport, completed, total))
			if m.labRunning {
				lines = append(lines, warningStyle.Render("Full test is running; C cancels and waits for temporary workers to clean up."))
			}
		} else if !m.labReport.FinishedAt.IsZero() {
			lines = append(lines, fmt.Sprintf("Finished in %s. Remote/WAN claims require a separate consented participant.", m.labReport.FinishedAt.Sub(m.labReport.StartedAt).Round(time.Second)))
		}
		lines = append(lines, "")
		for i, stage := range m.labReport.Stages {
			prefix := "  "
			if i == m.labSelectedStage && !m.labPeerPicker {
				prefix = "> "
			}
			style := styleForLabStatus(stage.Status)
			line := fmt.Sprintf("%s%-9s %-39s", prefix, stage.Status, stage.Name)
			if stage.Status == connectivitylab.Running && stage.ProgressKnown && stage.ProgressTotal > 0 {
				line += fmt.Sprintf(" %d/%d", stage.ProgressDone, stage.ProgressTotal)
			}
			if stage.Status == connectivitylab.Running {
				age := time.Since(m.labReport.StartedAt) - time.Duration(stage.StartedElapsed)*time.Millisecond
				if age > 0 {
					line += fmt.Sprintf(" · %s", age.Round(time.Second))
				}
			}
			if stage.Summary != "" {
				line += " · " + stage.Summary
			}
			lines = append(lines, truncateStyled(style.Render(line), width))
		}
		if m.labDetails && len(m.labReport.Stages) > 0 {
			stage := m.labReport.Stages[clamp(m.labSelectedStage, 0, len(m.labReport.Stages)-1)]
			lines = append(lines, "", headingStyle.Render("DETAILS · "+stage.Name))
			if stage.Summary != "" {
				lines = append(lines, stage.Summary)
			}
			for _, detail := range stage.Details {
				lines = append(lines, "  "+detail)
			}
			if stage.ProgressKnown && stage.ProgressTotal > 0 {
				lines = append(lines, fmt.Sprintf("Stage work completed: %d/%d known steps.", stage.ProgressDone, stage.ProgressTotal))
			} else if stage.Status == connectivitylab.Running {
				lines = append(lines, "Stage progress: indeterminate; this operation does not expose safe substep counts.")
			}
		}
	}
	if m.labPeerPicker {
		lines = append(lines, "", headingStyle.Render("SELECT EXISTING PEER · ↑/↓ then T"))
		for i, id := range m.peerIDs {
			p := m.peers[id]
			marker := "  "
			if id == m.labSelectedPeer {
				marker = "> "
			}
			state := "not connected"
			if p.Connected {
				state = p.ConnectionType
			}
			lines = append(lines, fmt.Sprintf("%s%s · %s", marker, shortID(id), nonempty(state)))
			if i >= 7 {
				break
			}
		}
	}
	lines = append(lines, "", mutedStyle.Render("S Start Full Test · C Cancel · ↑/↓ select · Enter/D Details · P peer · T peer check · A Assisted WAN · I Invite · Y copy · X Export ZIP"))
	if m.labAssistedPrompt {
		lines = append(lines, "", headingStyle.Render("ASSISTED WAN CONSENT"),
			warningStyle.Render("Continue only if the selected peer is on an independent network and its operator explicitly agreed to this test."),
			"Y sends one ordinary Chat consent request on the already connected Invite v7 session. Control/Ping/Chat checks start only after an exact one-time reply from that authenticated peer.",
			"No new dial, candidate refresh, Recovery action, or connection change is performed. N/Esc declines.")
		if summary, ok := m.peers[m.labSelectedPeer]; ok {
			connection := "path unknown"
			if len(summary.ActiveConnections) > 0 {
				active := summary.ActiveConnections[0]
				connection = fmt.Sprintf("%s %s · %s", nonempty(active.ConnectionType), nonempty(active.Transport), nonempty(active.Direction))
			}
			lines = append(lines, warningStyle.Render(fmt.Sprintf("Selected peer %s · current path %s", shortID(m.labSelectedPeer), connection)))
		}
	}
	if len(m.status.InteractiveSessions) > 0 {
		lines = append(lines, "", headingStyle.Render("LIVE INVITE SESSION OBSERVATIONS"))
		for _, session := range m.status.InteractiveSessions {
			if session.ProtocolVersion != 7 {
				continue
			}
			direction := "unknown"
			if id, err := peer.Decode(session.PeerID); err == nil {
				if p, ok := m.peers[id]; ok && len(p.ActiveConnections) > 0 {
					direction = p.ActiveConnections[0].Direction
				}
			}
			lines = append(lines, fmt.Sprintf("v7 · role %s · path %s · dial %s · proof %s · attempts %d", session.Direction, nonempty(session.Transport), direction, nonempty(session.ProofState), session.Attempts))
		}
	}
	return lines
}

func renderLabProgress(done, total, width int) string {
	if total <= 0 {
		return mutedStyle.Render("Progress: indeterminate")
	}
	blocks := max(1, min(30, width-24))
	filled := blocks * done / total
	return fmt.Sprintf("Progress  [%s%s] %d/%d stages complete", strings.Repeat("█", filled), strings.Repeat("░", blocks-filled), done, total)
}

func estimateLabRemaining(report connectivitylab.Report, completed, total int) string {
	if completed < 2 || total <= completed {
		return "indeterminate"
	}
	var elapsed int64
	var samples int64
	for _, stage := range report.Stages {
		if stage.Status != connectivitylab.Pending && stage.Status != connectivitylab.Running && stage.ElapsedMillis > 0 {
			elapsed += stage.ElapsedMillis
			samples++
		}
	}
	if samples < 2 {
		return "indeterminate"
	}
	average := time.Duration(elapsed/samples) * time.Millisecond
	remaining := average * time.Duration(total-completed)
	for _, stage := range report.Stages {
		if stage.Status == connectivitylab.Running {
			age := time.Since(report.StartedAt) - time.Duration(stage.StartedElapsed)*time.Millisecond
			remaining -= min(age, average)
			break
		}
	}
	if remaining < 0 {
		remaining = 0
	}
	return "about " + remaining.Round(time.Second).String() + " (based on completed local stages)"
}

func styleForLabStatus(status connectivitylab.Status) lipgloss.Style {
	switch status {
	case connectivitylab.Pass:
		return connectedStyle
	case connectivitylab.Fail:
		return errorStyle
	case connectivitylab.Inconclusive:
		return warningStyle
	case connectivitylab.Running:
		return warningStyle
	case connectivitylab.Skipped, connectivitylab.NotRun, connectivitylab.Pending:
		return mutedStyle
	default:
		return warningStyle
	}
}

func (m *model) copyConnectivityLabReport() tea.Cmd {
	if m.labReport.StartedAt.IsZero() {
		m.addOutput(warningStyle.Render("No Connectivity Lab report is available yet."))
		return nil
	}
	value := connectivitylab.TextReport(m.labReport)
	ctx, clipboard := m.ctx, m.clipboard
	return func() tea.Msg {
		c, cancel := context.WithTimeout(ctx, clipboardTimeout)
		defer cancel()
		method, err := clipboard.Copy(c, value)
		return connectivityLabCopyMsg{method: method, err: err}
	}
}

type connectivityLabCopyMsg struct {
	method string
	err    error
}

func (m *model) exportConnectivityLab(path string) tea.Cmd {
	if strings.TrimSpace(path) == "" {
		m.addOutput(warningStyle.Render("Export canceled: enter a destination path."))
		return nil
	}
	report := m.labReport
	core := m.core
	return func() tea.Msg {
		var bundle []byte
		recorderStatus := "The running Core does not expose NAT Inspector recorder export."
		if exporter, ok := core.(interface{ ExportNATDiagnostics(string, string) error }); ok {
			temp, err := os.CreateTemp("", "pornaul-connectivity-recorder-*.zip")
			if err == nil {
				tempPath := temp.Name()
				defer os.Remove(tempPath)
				if closeErr := temp.Close(); closeErr != nil {
					recorderStatus = "Could not prepare a temporary recorder archive."
				} else if removeErr := os.Remove(tempPath); removeErr != nil {
					recorderStatus = "Could not prepare a new temporary recorder archive."
				} else {
					if err = exporter.ExportNATDiagnostics(tempPath, "unknown"); err == nil {
						bundle, err = connectivitylab.ReadBounded(tempPath)
						if err != nil {
							recorderStatus = "NAT Inspector recorder archive could not be read within the export size limit."
						} else if len(bundle) > 0 {
							recorderStatus = "Included the existing sanitized NAT Inspector recorder archive."
						} else {
							recorderStatus = "NAT Inspector returned an empty recorder archive."
						}
					} else {
						recorderStatus = "NAT Inspector recorder export failed."
					}
				}
			} else {
				recorderStatus = "Could not create a temporary recorder archive."
			}
		}
		err := connectivitylab.ExportZIPWithRecorderStatus(path, report, bundle, recorderStatus)
		return connectivityLabExportMsg{path: path, err: err}
	}
}

func (m *model) runInviteFromConnectivityLab() tea.Cmd {
	m.commandMode = true
	m.input.Set("connect ")
	return nil
}

func (m *model) peerSummary(id peer.ID) (string, bool) {
	p, ok := m.peers[id]
	if !ok {
		return "unknown", false
	}
	return p.ConnectionType, p.Connected
}
