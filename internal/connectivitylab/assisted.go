package connectivitylab

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	assistedConsentPrefix  = "Connectivity Lab consent "
	assistedPollInterval   = time.Second
	assistedOperationLimit = 10 * time.Second
)

var errAssistedConsentDeclined = errors.New("remote operator declined the Assisted WAN check")

// AssistedWANCore exposes only existing Core operations needed to inspect an
// already-authenticated v7 path. Callers must obtain local operator consent
// before invoking RunAssistedWAN. All network calls use libp2p's no-dial
// context, so a concurrent disconnect cannot turn this check into a new dial.
type AssistedWANCore interface {
	Snapshot() node.Snapshot
	ControlState(context.Context, peer.ID) (control.State, error)
	Ping(context.Context, peer.ID) (time.Duration, error)
	SendChat(context.Context, peer.ID, string) (chat.Message, error)
	ChatHistory(peer.ID) []chat.Message
}

// AssistedWANPrerequisite describes whether a selected peer has a live,
// locally authorized Invite v7 session with completed local proof state.
// Candidate freshness is deliberately not a prerequisite for checking a path
// that is already authenticated and connected.
func AssistedWANPrerequisite(snapshot node.Snapshot, target peer.ID, now time.Time) (invite.InteractiveSession, bool, string) {
	if target == "" {
		return invite.InteractiveSession{}, false, "Select a peer with a current authenticated connection."
	}
	connected := false
	for _, item := range snapshot.KnownPeers {
		if item.PeerID == target {
			connected = item.Connected && len(item.ActiveConnections) > 0
			break
		}
	}
	if !connected {
		return invite.InteractiveSession{}, false, "The selected peer has no current authenticated connection; import a signed Invite with I and complete its normal review first."
	}
	for _, session := range snapshot.InteractiveSessions {
		if session.ProtocolVersion != invite.InteractiveSessionV7Schema || session.PeerID != target.String() {
			continue
		}
		if !strings.Contains(strings.ToLower(session.AuthorizationState), "confirmed locally") {
			continue
		}
		proof := strings.ToLower(session.ProofState)
		proofComplete := strings.Contains(proof, "verified locally") || strings.Contains(proof, "sent · peer receipt unknown") || proof == "verified"
		if !proofComplete {
			continue
		}
		if session.ExpiresAt.IsZero() || !now.Before(session.ExpiresAt) {
			continue
		}
		return session, true, ""
	}
	return invite.InteractiveSession{}, false, "No unexpired, locally authorized Invite v7 session with completed local proof is present for this peer."
}

// RunAssistedWAN performs a consent-gated check over one existing v7 session.
// The remote operator proves participation by replying to a one-time Chat
// challenge bound to this local session. It does not create a Core, refresh
// candidates, start Genesis, reconnect, disconnect, or change planner state.
func RunAssistedWAN(ctx context.Context, current AssistedWANCore, target peer.ID, independentNetworkAttested bool) Stage {
	started := time.Now()
	stage := Stage{ID: "remote-wan", Name: "Assisted WAN · existing authenticated v7 path", Status: Running, startedAt: started}
	finish := func(status Status, summary string) Stage {
		stage.Status = status
		stage.Summary = summary
		stage.ElapsedMillis = max(int64(0), time.Since(started).Milliseconds())
		return stage
	}
	if ctx == nil {
		return finish(Unknown, "Assisted WAN check requires a cancellable operation context.")
	}
	if err := ctx.Err(); err != nil {
		return finish(Unknown, "Assisted WAN check was canceled before any network operation began.")
	}
	if current == nil {
		return finish(NotRun, "The running Core does not expose the supported assisted diagnostic operations.")
	}
	if !independentNetworkAttested {
		return finish(NotRun, "No operator confirmation that the remote participant is on an independent network was recorded.")
	}
	initial := current.Snapshot()
	session, ok, reason := AssistedWANPrerequisite(initial, target, time.Now())
	if !ok {
		return finish(NotRun, reason)
	}
	connection, pathCount, connected := assistedConnection(initial, target)
	if !connected {
		return finish(NotRun, "The selected peer disconnected before the assisted check began; no dial was attempted.")
	}
	stage.Details = append(stage.Details,
		"Invite v7 role: "+safeCategory(session.Direction, "unknown"),
		"Local authorization state: "+safeCategory(session.AuthorizationState, "unknown"),
		"Local session proof state: "+safeCategory(session.ProofState, "unknown"),
		"Actual active connection direction: "+safeCategory(connection.Direction, "unknown"),
		"Current path: "+assistedPathType(connection.ConnectionType)+" over "+assistedTransport(connection.Transport)+".",
		fmt.Sprintf("Signed v7 candidate snapshot count: %d; revision sequence: %d.", session.CandidateCount, session.CandidateSequence),
		"ICE planner decision: "+safeCategory(session.ICEPlanDecision, "unknown")+"; skip reason: "+safeCategory(session.ICEPlanSkipReason, "none reported")+"; state: "+safeCategory(session.ICEStatus, "unknown")+"; nominated: "+fmt.Sprint(session.ICENominated)+".",
		"Selected predictor: "+safeCategory(session.ICESelectedPredictionModel, "none reported")+"; strategy trace: "+safeCategory(session.ConnectivityStrategyTrace, "not available")+".",
		fmt.Sprintf("Active authenticated connections to this peer: %d.", pathCount),
		fmt.Sprintf("Local network generation at start: %d.", initial.Network.Generation),
		assistedCandidateFreshness(session.CandidateFreshUntil, time.Now()),
		"The test does not refresh or reuse expired candidate hints; it checks only the already-established path.",
		"Ping is initiated from this Core only. Reverse Ping, a new inbound dial, and Recovery are not part of this Assisted action.",
		"The current session snapshot does not expose the socket generation used by the established connection.")
	if session.ICEPairCountersAvailable {
		stage.Details = append(stage.Details, fmt.Sprintf("ICE pair counters reported by Core: requests sent=%d, received=%d; responses sent=%d, received=%d.", session.ICEPairRequestsSent, session.ICEPairRequestsReceived, session.ICEPairResponsesSent, session.ICEPairResponsesReceived))
	} else {
		stage.Details = append(stage.Details, "ICE pair counters: not available in the current session snapshot; missing counters are not interpreted as zero network activity.")
	}
	if independentNetworkAttested {
		stage.Details = append(stage.Details, "Remote network independence was confirmed by the local operator; the application cannot independently verify the remote site's network.")
	}

	// Convert the session's remaining wall-clock lifetime once, then let the
	// derived timeout run on Go's monotonic clock. Do not extend the session or
	// let a later wall-clock jump alter this bounded wait.
	remainingSession := time.Until(session.ExpiresAt)
	if remainingSession <= 0 {
		return finish(NotRun, "The parent Invite v7 session expired before the consent request could be sent.")
	}
	parentCtx, parentCancel := context.WithTimeout(ctx, remainingSession)
	defer parentCancel()
	code, err := assistedConsentCode(session.ID)
	if err != nil {
		return finish(Fail, "Could not create the one-time consent challenge; no diagnostic probes were sent.")
	}
	consentReply := assistedConsentPrefix + code
	request := "Connectivity Lab participation request. If your operator agrees to a bounded check of this existing authenticated session (Control, outbound Ping, and Chat), reply exactly \"" + consentReply + "\". Otherwise ignore this message."
	sentAt := time.Now()
	sendCtx, sendCancel := context.WithTimeout(parentCtx, assistedOperationLimit)
	sendCtx = network.WithNoDial(sendCtx, "Connectivity Lab only checks the existing authenticated session")
	message, err := current.SendChat(sendCtx, target, request)
	sendCancel()
	if err != nil || message.Status != "delivered" {
		if status, summary, detail, stopped := assistedOperationStopped(ctx, parentCtx, current, target, session.ID, initial, "consent Chat"); stopped {
			if detail != "" {
				stage.Details = append(stage.Details, detail)
			}
			stage.Details = append(stage.Details, "Consent Chat was not delivered; Control and Ping were not started.")
			return finish(status, summary)
		}
		stage.Details = append(stage.Details, "Consent request was not delivered over Chat; Control and Ping were not started.")
		if err != nil {
			stage.Details = append(stage.Details, "Chat result: "+SanitizeText(err.Error()))
		}
		return finish(Fail, "The existing Chat path could not deliver the consent request without opening a new connection.")
	}
	stage.Summary = "Waiting for the authenticated peer's one-time Chat consent reply; no connectivity probes are running."
	stage.Details = append(stage.Details, "Consent request delivered through the existing Chat service. No Peer ID, Invite value, endpoint, or candidate was added to the report.")
	if err := waitForAssistedConsent(parentCtx, current, target, consentReply, sentAt); err != nil {
		if ctx.Err() != nil {
			return finish(Unknown, "Assisted WAN check canceled while waiting for remote operator consent; no Control or Ping probe was started.")
		}
		if errors.Is(err, errAssistedConsentDeclined) {
			return finish(NotRun, "The remote participant declined the Assisted WAN check; no Control or Ping probe was started.")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return finish(NotRun, "No matching consent reply arrived before the parent Invite v7 session expired; no Control or Ping probe was started.")
		}
		return finish(Fail, "The remote consent reply could not be verified in the authenticated Chat history.")
	}
	stage.Details = append(stage.Details, "Remote participant sent the exact one-time reply over Chat authenticated as the selected peer; remote operator action is asserted by that participant.")

	beforeChecks := current.Snapshot()
	if !assistedSessionStillValid(beforeChecks, target, session.ID, time.Now()) {
		return finish(Inconclusive, "The v7 session or authenticated peer state changed after consent; no further checks were run.")
	}
	if beforeChecks.Network.Generation != initial.Network.Generation {
		return finish(Inconclusive, "The local network generation changed while waiting for consent; the check stopped without reusing the old path assumptions.")
	}
	if changed, detail := assistedPathChanged(initial, beforeChecks, target); changed {
		stage.Details = append(stage.Details, detail)
		return finish(Inconclusive, "The active connection set changed while waiting for consent; transport attribution is inconclusive.")
	}

	controlCtx, controlCancel := context.WithTimeout(parentCtx, assistedOperationLimit)
	controlCtx = network.WithNoDial(controlCtx, "Connectivity Lab does not reconnect peers")
	controlState, err := current.ControlState(controlCtx, target)
	controlCancel()
	if err != nil {
		if status, summary, detail, stopped := assistedOperationStopped(ctx, parentCtx, current, target, session.ID, beforeChecks, "Control"); stopped {
			if detail != "" {
				stage.Details = append(stage.Details, detail)
			}
			return finish(status, summary)
		}
		stage.Details = append(stage.Details, "Control check failed on the existing connection: "+SanitizeText(err.Error()))
		return finish(Fail, "The authenticated peer's Control state could not be read over the current connection.")
	}
	if controlState.PeerID != target.String() {
		return finish(Fail, "Control returned a state not bound to the selected authenticated peer; the result was rejected.")
	}
	stage.Details = append(stage.Details, "Control: PASS; returned state was bound to the selected authenticated Peer ID.")

	pingCtx, pingCancel := context.WithTimeout(parentCtx, assistedOperationLimit)
	pingCtx = network.WithNoDial(pingCtx, "Connectivity Lab does not reconnect peers")
	rtt, err := current.Ping(pingCtx, target)
	pingCancel()
	if err != nil {
		if status, summary, detail, stopped := assistedOperationStopped(ctx, parentCtx, current, target, session.ID, beforeChecks, "Ping"); stopped {
			if detail != "" {
				stage.Details = append(stage.Details, detail)
			}
			return finish(status, summary)
		}
		stage.Details = append(stage.Details, "Ping failed on the existing connection: "+SanitizeText(err.Error()))
		return finish(Fail, "Authenticated Ping did not complete over the existing connection.")
	}
	stage.Details = append(stage.Details, fmt.Sprintf("Ping: PASS; round trip %s.", rtt.Round(time.Millisecond)))

	chatCtx, chatCancel := context.WithTimeout(parentCtx, assistedOperationLimit)
	chatCtx = network.WithNoDial(chatCtx, "Connectivity Lab does not reconnect peers")
	chatResult, err := current.SendChat(chatCtx, target, "Connectivity Lab application path check · no action required.")
	chatCancel()
	if err != nil || chatResult.Status != "delivered" {
		if status, summary, detail, stopped := assistedOperationStopped(ctx, parentCtx, current, target, session.ID, beforeChecks, "application Chat"); stopped {
			if detail != "" {
				stage.Details = append(stage.Details, detail)
			}
			return finish(status, summary)
		}
		if err != nil {
			stage.Details = append(stage.Details, "Application Chat check: "+SanitizeText(err.Error()))
		}
		return finish(Fail, "The bounded application Chat check did not receive its authenticated protocol acknowledgement.")
	}
	stage.Details = append(stage.Details, "Application Chat: PASS; the remote Chat service accepted the message and returned its authenticated acknowledgement. The earlier consent reply also confirmed peer-to-local Chat delivery.")

	final := current.Snapshot()
	if !assistedSessionStillValid(final, target, session.ID, time.Now()) || final.Network.Generation != initial.Network.Generation {
		return finish(Inconclusive, "Application checks completed, but the v7 session or local network generation changed before final attribution.")
	}
	if changed, detail := assistedPathChanged(initial, final, target); changed {
		stage.Details = append(stage.Details, detail)
		return finish(Inconclusive, "Application checks completed, but the authenticated connection set changed during the test.")
	}
	if pathCount != 1 {
		return finish(Inconclusive, "Control, Ping, and Chat passed on the authenticated peer connection set, but multiple active connections prevent exact per-stream transport attribution.")
	}
	return finish(Pass, "Authenticated Control, Ping, and bidirectional Chat checks passed over the unchanged existing v7 path. This does not test a new inbound dial, reverse connection, or cold join.")
}

func assistedOperationStopped(ctx, parent context.Context, current AssistedWANCore, target peer.ID, sessionID string, before node.Snapshot, operation string) (Status, string, string, bool) {
	if ctx.Err() != nil {
		return Unknown, "Assisted WAN check was canceled during " + operation + "; the operation is not classified as a network failure.", "", true
	}
	if parent.Err() != nil {
		return NotRun, "The parent Invite v7 session expired during " + operation + "; no further checks were run.", "", true
	}
	after := current.Snapshot()
	if !assistedSessionStillValid(after, target, sessionID, time.Now()) {
		return Inconclusive, "The v7 session or local authorization changed during a failed operation; the failure is not attributed to the network path.", "Session/proof state changed while the no-dial operation was in progress.", true
	}
	if after.Network.Generation != before.Network.Generation {
		return Inconclusive, "The local network generation changed during a failed operation; the failure is not attributed to the previous path.", "Local network generation changed during the check.", true
	}
	if changed, detail := assistedPathChanged(before, after, target); changed {
		return Inconclusive, "The active connection set changed during a failed no-dial operation; the failure is not classified as a transport failure.", detail, true
	}
	return "", "", "", false
}

func assistedConsentCode(sessionID string) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	mac := sha256.Sum256(append(nonce[:], []byte(sessionID)...))
	return hex.EncodeToString(mac[:16]), nil
}

func waitForAssistedConsent(ctx context.Context, current AssistedWANCore, target peer.ID, expected string, after time.Time) error {
	ticker := time.NewTicker(assistedPollInterval)
	defer ticker.Stop()
	for {
		for _, message := range current.ChatHistory(target) {
			if message.PeerID != target.String() || message.Direction != "incoming" || message.Status != "received" || message.Timestamp.Before(after) {
				continue
			}
			if message.Payload == expected {
				return nil
			}
			switch strings.ToLower(strings.TrimSpace(message.Payload)) {
			case "no", "decline", "declined", "stop":
				return errAssistedConsentDeclined
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func assistedSessionStillValid(snapshot node.Snapshot, target peer.ID, sessionID string, now time.Time) bool {
	for _, session := range snapshot.InteractiveSessions {
		if session.ID == sessionID && session.PeerID == target.String() && session.ProtocolVersion == invite.InteractiveSessionV7Schema && now.Before(session.ExpiresAt) {
			proof := strings.ToLower(session.ProofState)
			return strings.Contains(strings.ToLower(session.AuthorizationState), "confirmed locally") &&
				(strings.Contains(proof, "verified locally") || strings.Contains(proof, "sent · peer receipt unknown") || proof == "verified")
		}
	}
	return false
}

func assistedConnection(snapshot node.Snapshot, target peer.ID) (node.PeerConnectionSummary, int, bool) {
	for _, item := range snapshot.KnownPeers {
		if item.PeerID == target && item.Connected && len(item.ActiveConnections) > 0 {
			return item.ActiveConnections[0], len(item.ActiveConnections), true
		}
	}
	return node.PeerConnectionSummary{}, 0, false
}

func assistedPathChanged(before, after node.Snapshot, target peer.ID) (bool, string) {
	first, firstCount, firstOK := assistedConnection(before, target)
	last, lastCount, lastOK := assistedConnection(after, target)
	if !firstOK || !lastOK || firstCount != lastCount || first.ConnectionType != last.ConnectionType || first.Transport != last.Transport || first.Direction != last.Direction || !first.Opened.Equal(last.Opened) {
		return true, "The active path descriptor changed or disappeared during the check."
	}
	return false, ""
}

func assistedPathType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "direct":
		return "Direct"
	case "relayed", "relay":
		return "Relayed"
	default:
		return "unclassified"
	}
}

func assistedTransport(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "quic", "libp2p-quic-v1":
		return "QUIC"
	case "tcp", "libp2p-tcp":
		return "TCP"
	case "wss", "libp2p-wss":
		return "WSS"
	case "webrtc", "webrtc-direct", "libp2p-webrtc-direct":
		return "WebRTC"
	default:
		return "other or unknown"
	}
}

func assistedCandidateFreshness(until, now time.Time) string {
	if until.IsZero() {
		return "Candidate freshness: unknown in this session snapshot."
	}
	if !until.After(now) {
		return "Candidate freshness: expired at check start; the established authenticated connection was checked without reusing those hints."
	}
	return fmt.Sprintf("Candidate freshness: about %s remains at check start.", until.Sub(now).Round(time.Second))
}

func safeCategory(value, fallback string) string {
	value = SanitizeText(value)
	if value == "" {
		return fallback
	}
	return value
}
