//go:build linux

package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	wanAgentTransferBudget = int64(161 << 20) // 1 + 10 + 50 + 100 MiB, at most once per direction.
	wanAgentSampleInterval = time.Second
)

// TestThroughputWANAgent runs a temporary, test-only worker over the existing
// Core. One side initiates Interactive Invite v2; the other only accepts it.
func TestThroughputWANAgent(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_WAN_AGENT") != "1" {
		return
	}
	startedAt := time.Now()
	dir := os.Getenv("PRNL_THROUGHPUT_WAN_DIR")
	role := os.Getenv("PRNL_THROUGHPUT_WAN_ROLE")
	if dir == "" || (role != "initiator" && role != "responder") {
		t.Fatal("WAN research directory and initiator/responder role are required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := loadOrCreateResearchIdentity(filepath.Join(dir, "identity.key"))
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "identity-error", "error_class": wanErrorClass(err)})
		return
	}
	token, err := os.ReadFile(filepath.Join(dir, "stream-token.bin"))
	if err != nil || len(token) != 32 {
		writeWANStatus(dir, map[string]any{"stage": "token-error"})
		return
	}

	// This research agent deliberately makes the already-reviewed Cloudflare
	// endpoint the only automatic external fallback. It does not change the
	// production provider catalog or query Russian/optional providers.
	previousCatalog := externalSTUNCatalog
	externalSTUNCatalog = []ExternalSTUNCatalogEntry{{Endpoint: "stun.cloudflare.com:3478", Operator: "Cloudflare", Group: ExternalSTUNGroupAutomatic}}
	defer func() { externalSTUNCatalog = previousCatalog }()

	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"},
		RegistryPath:    filepath.Join(dir, "network-state.json"), PortMappingMode: "disabled",
		RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "auto", DenyRussian: true},
	})
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "node-start-error", "error_class": wanErrorClass(err)})
		return
	}
	defer n.Close()
	networkWait := time.Now()
	if err := waitWANNetworkBaseline(n, 5*time.Second); err != nil {
		writeWANStatus(dir, map[string]any{"stage": "network-baseline-error", "error_class": wanErrorClass(err), "diagnostics": wanAgentDiagnostics(n, startedAt, err)})
		return
	}
	installThroughputHandler(t, n, token, 0)
	writeWANStatus(dir, map[string]any{"stage": "ready", "role": role, "network_baseline_wait_ms": time.Since(networkWait).Milliseconds(), "diagnostics": wanAgentDiagnostics(n, startedAt, nil)})

	var sessionID string
	var remoteID peer.ID
	if role == "initiator" {
		inviteCtx, cancel := context.WithTimeout(n.ctx, 45*time.Second)
		uri, session, createErr := n.CreateInteractiveInviteV2(inviteCtx)
		cancel()
		if createErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-error", "error_class": wanErrorClass(createErr), "elapsed_ms": time.Since(startedAt).Milliseconds(), "diagnostics": wanAgentDiagnostics(n, startedAt, createErr)})
			return
		}
		sessionID = session.ID
		if err := writeWANFile(dir, "invite.uri", []byte(uri)); err != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-write-error", "error_class": wanErrorClass(err)})
			return
		}
		parsed, parseErr := invite.ParseInteractiveInviteV2URI(uri, time.Now())
		if parseErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-parse-self-error", "error_class": wanErrorClass(parseErr)})
			return
		}
		inviteSummary := wanInviteCandidatesSummary(parsed.State.Candidates)
		writeWANStatus(dir, map[string]any{"stage": "invite-ready", "role": role, "session_id_redacted": true, "candidate_count": session.CandidateCount, "candidate_fresh_until": session.CandidateFreshUntil, "invite_candidates": inviteSummary, "diagnostics": wanAgentDiagnostics(n, startedAt, nil)})
		acceptBytes, waitErr := waitWANFile(n.ctx, filepath.Join(dir, "accept.uri"), 10*time.Minute)
		if waitErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "accept-wait-error", "error_class": wanErrorClass(waitErr), "diagnostics": wanAgentDiagnostics(n, startedAt, waitErr)})
			return
		}
		importCtx, importCancel := context.WithTimeout(n.ctx, 2*time.Minute)
		updateURI, imported, importErr := n.ImportInteractiveAcceptV2(importCtx, string(acceptBytes))
		importCancel()
		if importErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "accept-import-error", "error_class": wanErrorClass(importErr), "diagnostics": wanAgentDiagnostics(n, startedAt, importErr)})
			return
		}
		remoteID, err = peer.Decode(imported.PeerID)
		if err != nil {
			writeWANStatus(dir, map[string]any{"stage": "accept-peer-error", "error_class": wanErrorClass(err)})
			return
		}
		if updateURI != "" {
			if err := writeWANFile(dir, "candidate-update.uri", []byte(updateURI)); err != nil {
				writeWANStatus(dir, map[string]any{"stage": "candidate-update-write-error", "error_class": wanErrorClass(err)})
				return
			}
		}
	} else {
		inviteBytes, waitErr := waitWANFile(n.ctx, filepath.Join(dir, "invite.uri"), 10*time.Minute)
		if waitErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-wait-error", "error_class": wanErrorClass(waitErr), "diagnostics": wanAgentDiagnostics(n, startedAt, waitErr)})
			return
		}
		parsed, parseErr := invite.ParseInteractiveInviteV2URI(string(inviteBytes), time.Now())
		if parseErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-parse-error", "error_class": wanErrorClass(parseErr)})
			return
		}
		remoteID, err = peer.Decode(parsed.State.PeerID)
		if err != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-peer-error", "error_class": wanErrorClass(err)})
			return
		}
		sessionID = parsed.SessionID
		inviteSummary := wanInviteCandidatesSummary(parsed.State.Candidates)
		acceptCtx, cancel := context.WithTimeout(n.ctx, 2*time.Minute)
		acceptURI, accepted, acceptErr := n.AcceptInteractiveInviteV2(acceptCtx, string(inviteBytes))
		cancel()
		if acceptErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "invite-accept-error", "error_class": wanErrorClass(acceptErr), "diagnostics": wanAgentDiagnostics(n, startedAt, acceptErr)})
			return
		}
		if err := writeWANFile(dir, "accept.uri", []byte(acceptURI)); err != nil {
			writeWANStatus(dir, map[string]any{"stage": "accept-write-error", "error_class": wanErrorClass(err)})
			return
		}
		acceptedValue, decodeErr := invite.DecodeInteractiveAcceptV2URI(acceptURI)
		if decodeErr != nil {
			writeWANStatus(dir, map[string]any{"stage": "accept-self-decode-error", "error_class": wanErrorClass(decodeErr)})
			return
		}
		writeWANStatus(dir, map[string]any{"stage": "accept-ready", "role": role, "session_id_redacted": true, "candidate_count": accepted.CandidateCount, "candidate_fresh_until": accepted.CandidateFreshUntil, "invite_candidates": inviteSummary, "accept_candidates": wanInviteCandidatesSummary(acceptedValue.State.Candidates), "diagnostics": wanAgentDiagnostics(n, startedAt, nil)})
	}

	stopSamples := startWANResourceSampler(dir, n, remoteID)
	defer stopSamples()
	connectDeadline := time.NewTimer(2 * time.Minute)
	connectTicker := time.NewTicker(250 * time.Millisecond)
	connected := false
	var connectErr error
	for !connected {
		if role == "responder" {
			if update, readErr := os.ReadFile(filepath.Join(dir, "candidate-update.uri")); readErr == nil {
				_ = os.Remove(filepath.Join(dir, "candidate-update.uri"))
				if _, applyErr := n.ApplyInteractiveCandidateUpdateV2(string(update)); applyErr != nil {
					writeWANStatus(dir, map[string]any{"stage": "candidate-update-error", "error_class": wanErrorClass(applyErr), "diagnostics": wanAgentDiagnostics(n, startedAt, applyErr)})
					connectTicker.Stop()
					connectDeadline.Stop()
					return
				}
				_ = writeWANFile(dir, "candidate-update-applied", []byte("ok"))
			}
		}
		for _, current := range n.interactiveSnapshot() {
			if current.ID == sessionID && current.ControlValidated && n.Connected(remoteID) {
				connected = true
				break
			}
		}
		if connected {
			break
		}
		select {
		case <-n.ctx.Done():
			connectErr = n.ctx.Err()
		case <-connectDeadline.C:
			connectErr = context.DeadlineExceeded
		case <-connectTicker.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				connectErr = context.Canceled
			}
		}
		if connectErr != nil {
			break
		}
	}
	connectTicker.Stop()
	if !connectDeadline.Stop() {
		select {
		case <-connectDeadline.C:
		default:
		}
	}
	if !connected {
		writeWANStatus(dir, map[string]any{"stage": "connect-failed", "error_class": wanErrorClass(connectErr), "session": findWANSession(n.interactiveSnapshot(), sessionID), "diagnostics": wanAgentDiagnostics(n, startedAt, connectErr)})
		return
	}

	ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
	state, controlErr := n.ControlState(ctx, remoteID)
	pingRTT, pingErr := n.Ping(ctx, remoteID)
	cancel()
	if controlErr != nil || state.PeerID != remoteID.String() || pingErr != nil {
		cause := controlErr
		if cause == nil {
			cause = pingErr
		}
		writeWANStatus(dir, map[string]any{"stage": "post-connect-validation-failed", "error_class": wanErrorClass(cause), "diagnostics": wanAgentDiagnostics(n, startedAt, cause)})
		return
	}
	connection := wanConnectionSummary(n, remoteID)
	if connection["type"] != "Direct" {
		writeWANStatus(dir, map[string]any{"stage": "not-direct", "connection": connection, "diagnostics": wanAgentDiagnostics(n, startedAt, nil)})
		return
	}
	writeWANStatus(dir, map[string]any{"stage": "connected", "role": role, "connection": connection, "control_ok": true, "ping_ms": float64(pingRTT.Microseconds()) / 1000, "external_stun": wanExternalSTUNSummary(n), "session": findWANSession(n.interactiveSnapshot(), sessionID), "diagnostics": wanAgentDiagnostics(n, startedAt, nil)})

	var bytesSent int64
	for {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		commandPath := filepath.Join(dir, "transfer.txt")
		if data, err := os.ReadFile(commandPath); err == nil {
			_ = os.Remove(commandPath)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 || !validWANTransferID(lines[0]) {
				writeWANStatus(dir, map[string]any{"stage": "invalid-transfer-command"})
				continue
			}
			sizes := strings.Split(lines[1], ",")
			if len(sizes) != 1 {
				writeWANStatus(dir, map[string]any{"stage": "invalid-transfer-command", "reason": "issue one size per command"})
				continue
			}
			mib := 0
			if _, err := fmt.Sscanf(sizes[0], "%d", &mib); err != nil || (mib != 1 && mib != 10 && mib != 50 && mib != 100) {
				writeWANStatus(dir, map[string]any{"stage": "invalid-transfer-command", "reason": "allowed sizes are 1, 10, 50, or 100 MiB"})
				continue
			}
			size := int64(mib) << 20
			if bytesSent+size > wanAgentTransferBudget {
				writeWANStatus(dir, map[string]any{"stage": "wan-budget-reached", "bytes_sent": bytesSent, "budget_bytes": wanAgentTransferBudget})
				continue
			}
			before := readThroughputMetrics(n)
			pingBefore, pingBeforeErr := wanPing(n, remoteID)
			sampler := startThroughputSampler(n)
			start := time.Now()
			transferCtx, transferCancel := context.WithTimeout(n.ctx, 10*time.Minute)
			sent, digest, transferErr := sendThroughputStream(transferCtx, n, remoteID, token, size)
			transferCancel()
			elapsed := time.Since(start)
			peak := sampler.finish()
			after := readThroughputMetrics(n)
			bytesSent += sent
			pingAfter, pingAfterErr := wanPing(n, remoteID)
			result := map[string]any{
				"id": lines[0], "role": role, "direction": role + "->remote", "size_mib": mib,
				"bytes_sent": sent, "bytes_received_verified": sent, "duration_ms": elapsed.Milliseconds(),
				"verified": transferErr == nil && sent == size, "connection": wanConnectionSummary(n, remoteID),
				"ping_before_ms": pingBefore, "ping_before_error_class": wanErrorClass(pingBeforeErr),
				"ping_after_ms": pingAfter, "ping_after_error_class": wanErrorClass(pingAfterErr),
				"resources_before": before, "resources_peak": peak, "resources_after": after,
				"external_stun_requests": n.Snapshot().ExternalSTUN.Requests,
				"control_ok":             wanControlState(n, remoteID), "cumulative_payload_bytes": bytesSent,
			}
			if transferErr == nil {
				result["sha256"] = fmt.Sprintf("%x", digest)
				if elapsed > 0 {
					result["mib_per_second"] = float64(sent) / (1 << 20) / elapsed.Seconds()
				}
			} else {
				result["error_class"] = wanErrorClass(transferErr)
			}
			encoded, marshalErr := json.Marshal(result)
			if marshalErr != nil || writeWANFile(dir, "transfer-result-"+lines[0]+".json", encoded) != nil {
				writeWANStatus(dir, map[string]any{"stage": "transfer-result-write-error"})
				return
			}
			writeWANStatus(dir, map[string]any{"stage": "connected", "role": role, "last_transfer_id": lines[0], "last_transfer_verified": transferErr == nil && sent == size, "cumulative_payload_bytes": bytesSent, "connection": wanConnectionSummary(n, remoteID), "ping_ms": pingAfter, "external_stun": wanExternalSTUNSummary(n)})
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestThroughputQUIC100StreamLimitDiagnostic repeats only the previously
// failing QUIC concurrency point and records the default Resource Manager cap.
func TestThroughputQUIC100StreamLimitDiagnostic(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_QUIC100_DIAGNOSTIC") != "1" {
		return
	}
	if err := throughputResourceGuard(); err != nil {
		t.Fatalf("resource guard: %v", err)
	}
	pair := startThroughputPair(t, "/ip4/127.0.0.1/udp/0/quic-v1")
	token := randomThroughputToken(t)
	installThroughputHandler(t, pair.b, token, 0)
	if err := connectThroughputPair(pair); err != nil {
		t.Fatalf("connect diagnostic pair: %v", err)
	}
	limits := rcmgr.DefaultLimits.AutoScale().ToPartialLimitConfig()
	protocolPeerLimit := int(limits.ProtocolPeerDefault.StreamsInbound)
	protocolPeerMemoryLimit := int64(limits.ProtocolPeerDefault.Memory)
	var peakSystem, peakPeer, peakProtocol int
	var peakSystemMemory, peakPeerMemory, peakProtocolMemory int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				stats := readWANResourceScopes(pair.b, pair.a.host.ID())
				peakSystem = max(peakSystem, stats.System.NumStreamsInbound)
				peakPeer = max(peakPeer, stats.Peer.NumStreamsInbound)
				peakProtocol = max(peakProtocol, stats.Protocol.NumStreamsInbound)
				peakSystemMemory = max(peakSystemMemory, stats.System.Memory)
				peakPeerMemory = max(peakPeerMemory, stats.Peer.Memory)
				peakProtocolMemory = max(peakProtocolMemory, stats.Protocol.Memory)
			}
		}
	}()
	baseline := readThroughputMetrics(pair.nodes()...)
	record := runConcurrentThroughput(t, pair, token, "quic-v1", 100, 10<<20, baseline)
	close(stop)
	<-done
	if !isLibp2pStreamResourceLimit(record.Error) {
		t.Fatalf("expected the existing 100-stream resource limit, got outcome=%q bytes=%d error_class=%q", record.Outcome, record.BytesSent, wanErrorClass(errors.New(record.Error)))
	}
	t.Logf("QUIC100 diagnostic: bytes=%d protocol_peer_default_inbound_limit=%d sampled_protocol_inbound_peak=%d sampled_peer_inbound_peak=%d sampled_system_inbound_peak=%d protocol_peer_default_memory_limit=%d sampled_protocol_memory_peak=%d sampled_peer_memory_peak=%d sampled_system_memory_peak=%d reset_code=0x1002", record.BytesSent, protocolPeerLimit, peakProtocol, peakPeer, peakSystem, protocolPeerMemoryLimit, peakProtocolMemory, peakPeerMemory, peakSystemMemory)
}

func wanAgentDiagnostics(n *Node, startedAt time.Time, cause error) map[string]any {
	snapshot := n.Snapshot()
	listeners := map[string]int{"tcp": 0, "quic": 0, "other": 0}
	for _, address := range n.host.Network().ListenAddresses() {
		value := address.String()
		switch {
		case strings.Contains(value, "/quic-v1"):
			listeners["quic"]++
		case strings.Contains(value, "/tcp/"):
			listeners["tcp"]++
		default:
			listeners["other"]++
		}
	}
	observedSources := map[string]int{}
	for _, observation := range snapshot.ObservedExternalAddresses {
		observedSources[observation.Provenance]++
	}
	candidateSources, candidateTransports := map[string]int{}, map[string]int{}
	for _, candidate := range n.CandidateSnapshot(time.Now()) {
		candidateSources[string(candidate.Source)]++
		candidateTransports[candidate.Transport]++
	}
	return map[string]any{
		"elapsed_ms": time.Since(startedAt).Milliseconds(), "operation_error_class": wanErrorClass(cause),
		"node_context_error_class": wanErrorClass(n.ctx.Err()), "listeners": listeners,
		"network_monitoring": snapshot.Network.Monitoring, "network_generation": snapshot.Network.Generation,
		"network_state":   snapshot.Network.State,
		"connected_peers": snapshot.ConnectedPeers, "known_peers": len(snapshot.KnownPeers),
		"reachability":    map[string]any{"global": snapshot.Reachability, "ipv4": snapshot.IPv4Reachability, "ipv6": snapshot.IPv6Reachability, "source": snapshot.ReachabilitySource, "observations": observedSources},
		"candidate_hints": map[string]any{"sources": candidateSources, "transports": candidateTransports},
		"external_stun":   wanExternalSTUNSummary(n), "recent_event_kinds": wanRecentEventKinds(n),
		"resources": readThroughputMetrics(n),
	}
}

func waitWANNetworkBaseline(n *Node, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	var generation uint64
	var readySince time.Time
	for {
		snapshot := n.Snapshot()
		if snapshot.Network.Monitoring == "active" && snapshot.Network.Generation > 0 {
			if snapshot.Network.Generation != generation {
				generation = snapshot.Network.Generation
				readySince = time.Now()
			} else if time.Since(readySince) >= 500*time.Millisecond {
				return nil
			}
		}
		select {
		case <-n.ctx.Done():
			return n.ctx.Err()
		case <-deadline.C:
			return errors.New("network monitor did not establish an initial baseline within the test deadline")
		case <-ticker.C:
		}
	}
}

func wanInviteCandidatesSummary(candidates []invite.InviteCandidate) map[string]any {
	sources, transports, families, claims := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	minimumFreshness := time.Duration(0)
	now := time.Now()
	for _, candidate := range candidates {
		sources[candidate.Source]++
		transports[candidate.Transport]++
		families[candidate.Family]++
		claims[candidate.Claim]++
		freshFor := time.UnixMilli(candidate.ExpiresAt).Sub(now)
		if minimumFreshness == 0 || freshFor < minimumFreshness {
			minimumFreshness = freshFor
		}
	}
	return map[string]any{"count": len(candidates), "sources": sources, "transports": transports, "families": families, "claims": claims, "minimum_freshness_ms": minimumFreshness.Milliseconds()}
}

func wanExternalSTUNSummary(n *Node) map[string]any {
	state := n.Snapshot().ExternalSTUN
	return map[string]any{
		"mode": state.Policy.Mode, "deny_russian": state.Policy.DenyRussian,
		"requests": state.Requests, "observations": len(state.Observations), "last_result": state.LastResult,
		"last_error_class": wanErrorClass(errors.New(state.LastError)), "fallback_cause": state.FallbackCause,
		"in_flight": state.InFlight,
	}
}

func wanRecentEventKinds(n *Node) []string {
	events := n.RecentEvents(32)
	result := make([]string, 0, len(events))
	start := max(0, len(events)-12)
	for _, event := range events[start:] {
		result = append(result, event.Kind)
	}
	return result
}

func wanErrorClass(err error) string {
	if err == nil || err.Error() == "" {
		return ""
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "context-cancellation"
	case errors.Is(err, context.DeadlineExceeded):
		return "connection-timeout"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "unsupported interactive session schema"):
		return "unsupported-version"
	case strings.Contains(message, "payload is malformed or oversized") || strings.Contains(message, "base64"):
		return "invalid-encoding"
	case strings.Contains(message, "expected prnlconnect://session") ||
		strings.Contains(message, "interactive uri must be") ||
		strings.Contains(message, "decode interactive") ||
		strings.Contains(message, "trailing json data") ||
		strings.Contains(message, "json is not canonical"):
		return "invalid-wire-format"
	case strings.Contains(message, "message type does not match"):
		return "unexpected-message-type"
	case strings.Contains(message, "signature") || strings.Contains(message, "public key does not match"):
		return "invalid-signature"
	case strings.Contains(message, "candidate") &&
		(strings.Contains(message, "stale") || strings.Contains(message, "fresh") || strings.Contains(message, "expired")):
		return "candidate-freshness"
	case strings.Contains(message, "session") &&
		(strings.Contains(message, "invalid") || strings.Contains(message, "does not match") || strings.Contains(message, "transcript") || strings.Contains(message, "already used")) ||
		strings.Contains(message, "not bound to this exact invite") ||
		strings.Contains(message, "no live local v2 invite matches") ||
		(strings.Contains(message, "candidate update") && strings.Contains(message, "transcript")):
		return "session-mismatch"
	case strings.Contains(message, "different network") || strings.Contains(message, "incompatible pornaul network"):
		return "network-mismatch"
	case strings.Contains(message, "peer id") || strings.Contains(message, "identity") || strings.Contains(message, "signer"):
		return "identity-mismatch"
	case strings.Contains(message, "single line") || strings.Contains(message, "one complete token") ||
		strings.Contains(message, "trailing whitespace") || strings.Contains(message, "utf-8 bom"):
		return "input-framing"
	case strings.Contains(message, "expired"):
		return "expired-invitation"
	case strings.Contains(message, "no eligible public candidate"):
		return "no-eligible-public-candidate"
	case strings.Contains(message, "authenticated peer connection or request cancellation"):
		return "cancelled-on-authenticated-peer-or-request"
	case strings.Contains(message, "no addresses"):
		return "no-addresses"
	case strings.Contains(message, "resource limit") || strings.Contains(message, "0x1002"):
		return "resource-limit"
	case strings.Contains(message, "refused"):
		return "connection-refused"
	case strings.Contains(message, "timeout") || strings.Contains(message, "deadline"):
		return "connection-timeout"
	default:
		return "unknown"
	}
}

func TestWANErrorClassStructuredInviteDiagnostics(t *testing.T) {
	cases := map[string]string{
		"unsupported interactive session schema 99":                         "unsupported-version",
		"interactive v2 payload is malformed or oversized":                  "invalid-encoding",
		"expected prnlconnect://session/v2/<invite>/<payload>":              "invalid-wire-format",
		"interactive v2 message type does not match its URI":                "unexpected-message-type",
		"interactive message signature is invalid":                          "invalid-signature",
		"interactive candidate is stale or expired":                         "candidate-freshness",
		"candidate update does not bind the exact Invite/Accept transcript": "session-mismatch",
		"no live local v2 Invite matches this Accept":                       "session-mismatch",
		"interactive message belongs to an incompatible Pornaul network":    "network-mismatch",
		"interactive candidate Peer ID does not match its signer":           "identity-mismatch",
		"interactive v2 session has expired":                                "expired-invitation",
		"decode interactive Invite v2: invalid character":                   "invalid-wire-format",
		"context canceled":                     "context-cancellation",
		"context deadline exceeded":            "connection-timeout",
		"libp2p stream resource limit reached": "resource-limit",
		"opaque parser rejection 0x73":         "unknown",
	}
	for message, want := range cases {
		var err error = errors.New(message)
		if message == "context canceled" {
			err = context.Canceled
		} else if message == "context deadline exceeded" {
			err = context.DeadlineExceeded
		}
		if got := wanErrorClass(err); got != want {
			t.Errorf("wanErrorClass(%q) = %q, want %q", message, got, want)
		}
	}
}

func findWANSession(sessions []invite.InteractiveSession, id string) map[string]any {
	for _, session := range sessions {
		if session.ID == id {
			return map[string]any{"state": session.State, "control_validated": session.ControlValidated, "candidate_count": session.CandidateCount, "candidate_sequence": session.CandidateSequence, "last_error_class": wanErrorClass(errors.New(session.LastError))}
		}
	}
	return map[string]any{"state": "missing"}
}

func wanPing(n *Node, remote peer.ID) (float64, error) {
	ctx, cancel := context.WithTimeout(n.ctx, 15*time.Second)
	defer cancel()
	rtt, err := n.Ping(ctx, remote)
	if err != nil {
		return 0, err
	}
	return float64(rtt.Microseconds()) / 1000, nil
}

func wanControlState(n *Node, remote peer.ID) bool {
	ctx, cancel := context.WithTimeout(n.ctx, 15*time.Second)
	defer cancel()
	state, err := n.ControlState(ctx, remote)
	return err == nil && state.PeerID == remote.String()
}

func validWANTransferID(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func startWANResourceSampler(dir string, n *Node, remote peer.ID) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	var samples []map[string]any
	var sampleMu = make(chan struct{}, 1)
	sampleMu <- struct{}{}
	appendSample := func() {
		<-sampleMu
		if len(samples) < 1200 {
			samples = append(samples, wanResourceSample(n, remote))
		}
		sampleMu <- struct{}{}
	}
	appendSample()
	go func() {
		defer close(done)
		ticker := time.NewTicker(wanAgentSampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				appendSample()
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		appendSample()
		<-sampleMu
		defer func() { sampleMu <- struct{}{} }()
		var builder strings.Builder
		for _, sample := range samples {
			encoded, err := json.Marshal(sample)
			if err == nil {
				builder.Write(encoded)
				builder.WriteByte('\n')
			}
		}
		_ = writeWANFile(dir, "resource-samples.jsonl", []byte(builder.String()))
	}
}

func wanResourceSample(n *Node, remote peer.ID) map[string]any {
	stats := readWANResourceScopes(n, remote)
	return map[string]any{"at": time.Now().UTC(), "process": readThroughputMetrics(n), "resource_manager": map[string]any{
		"system": stats.System, "protocol": stats.Protocol, "peer": stats.Peer,
	}}
}

type wanResourceScopes struct {
	System   network.ScopeStat
	Protocol network.ScopeStat
	Peer     network.ScopeStat
}

func readWANResourceScopes(n *Node, remote peer.ID) wanResourceScopes {
	resources := n.host.Network().ResourceManager()
	var result wanResourceScopes
	_ = resources.ViewSystem(func(scope network.ResourceScope) error { result.System = scope.Stat(); return nil })
	_ = resources.ViewProtocol(throughputTestProtocol, func(scope network.ProtocolScope) error { result.Protocol = scope.Stat(); return nil })
	_ = resources.ViewPeer(remote, func(scope network.PeerScope) error { result.Peer = scope.Stat(); return nil })
	return result
}

func loadOrCreateResearchIdentity(path string) (crypto.PrivKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		return crypto.UnmarshalPrivateKey(data)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		return nil, err
	}
	data, err := crypto.MarshalPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func writeWANFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeWANStatus(dir string, value any) {
	data, err := json.Marshal(value)
	if err == nil {
		_ = writeWANFile(dir, "status.json", data)
	}
}

func waitWANFile(ctx context.Context, path string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(path); err == nil {
			return data, nil
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "stop")); err == nil {
			return nil, context.Canceled
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func wanConnectionSummary(n *Node, id peer.ID) map[string]any {
	transports, families := map[string]int{}, map[string]int{}
	for _, conn := range n.host.Network().ConnsToPeer(id) {
		transports[transportFor(conn.RemoteMultiaddr())]++
		if strings.Contains(conn.RemoteMultiaddr().String(), "/ip6/") {
			families["ipv6"]++
		} else {
			families["ipv4"]++
		}
	}
	return map[string]any{"type": n.connectionType(id), "transports": transports, "ip_families": families}
}
