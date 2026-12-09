//go:build pornaul_lab

package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	labTraceSchemaVersion   = "prnl-connectivity-trace-v1"
	labTraceMaxEvents       = 2048
	labTraceMaxBytes        = 1 << 20
	labTraceMaxPeers        = 256
	labTraceMaxEndpoints    = 512
	labTraceMaxOpenRequests = 128
)

type labTraceRecoveryCandidate struct {
	id                peer.ID
	addresses         []ma.Multiaddr
	priority          uint8
	pathRank          uint8
	pathRankAvailable bool
	source            string
	confidence        string
	directPath        bool
	relayPath         bool
	lastSuccess       time.Time
	observedAt        time.Time
}

// labTrace is process-local, bounded, sanitized instrumentation for isolated
// laboratory builds. It is not exposed through IPC or production diagnostics.
type labTrace struct {
	mu              sync.Mutex
	file            *os.File
	started         time.Time
	bytes           int
	events          int
	sequence        uint64
	requestSequence uint64
	profile         string
	role            string
	closed          bool
	peers           map[peer.ID]string
	endpoints       map[string]string
	activeConnects  map[peer.ID]int
	requests        map[uint64]labTraceRequest
}

type labTraceRequest struct {
	startedAt time.Time
	source    string
}

func newLabTrace() (*labTrace, error) {
	path := os.Getenv("PRNL_LAB_DIAL_TRACE_PATH")
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("lab dial trace path must be an absolute clean task path")
	}
	profile := os.Getenv("PRNL_LAB_TRACE_PROFILE")
	if !labTraceLabel(profile) {
		return nil, errors.New("lab dial trace profile label is invalid")
	}
	role := os.Getenv("PRNL_LAB_TRACE_ROLE")
	if role != "participant-a" && role != "participant-b" && role != "invite-initiator" &&
		role != "invite-responder" && role != "coordinator" {
		return nil, errors.New("lab dial trace role is invalid")
	}
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("lab dial trace parent must be an existing private directory")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create task-owned lab dial trace: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, errors.New("set private permissions on lab dial trace")
	}
	trace := &labTrace{
		file: file, started: time.Now(), profile: profile, role: role,
		peers: make(map[peer.ID]string), endpoints: make(map[string]string),
		activeConnects: make(map[peer.ID]int), requests: make(map[uint64]labTraceRequest),
	}
	trace.writeLocked("trace_started", map[string]any{
		"profile_ref": profile, "role": role,
		"per_address_dial_start_available": false,
		"per_address_dial_start_reason":    "pinned go-libp2p swarm MetricsTracer exposes FailedDialing after completion and aggregate DialCompleted, but no per-address start callback",
	})
	return trace, nil
}

func (t *labTrace) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.writeLocked("trace_stopped", map[string]any{"event_count_before_stop": t.events})
	t.closed = true
	return t.file.Close()
}

func (t *labTrace) hostConnectStarted(info peer.AddrInfo, source string, generation uint64, sockets map[string]uint64) uint64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || len(t.requests) >= labTraceMaxOpenRequests || t.events >= labTraceMaxEvents-1 || t.bytes >= labTraceMaxBytes {
		return 0
	}
	t.requestSequence++
	request := t.requestSequence
	t.activeConnects[info.ID]++
	t.requests[request] = labTraceRequest{startedAt: time.Now(), source: traceLabelOrOther(source)}
	addresses := make([]map[string]any, 0, min(len(info.Addrs), recoveryMaxAddressesPerPeer))
	for index, address := range info.Addrs[:min(len(info.Addrs), recoveryMaxAddressesPerPeer)] {
		endpointRef, transport, family := t.endpointLocked(address)
		addresses = append(addresses, map[string]any{"candidate_index": index, "endpoint_ref": endpointRef,
			"transport": transport, "address_family": family})
	}
	t.writeLocked("host_connect_requested", map[string]any{
		"request_ref": fmt.Sprintf("request-%d", request), "peer_ref": t.peerLocked(info.ID),
		"source":          traceLabelOrOther(source),
		"candidate_count": len(info.Addrs), "candidates": addresses,
		"candidate_order_kind": "PRNL_input_order_only",
		"network_generation":   generation, "socket_generations": socketGenerationValues(sockets),
	})
	return request
}

func (t *labTrace) hostConnectFinished(request uint64, id peer.ID, err error, authenticated bool) {
	if t == nil || request == 0 {
		return
	}
	category := traceErrorCategory(err)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if count := t.activeConnects[id]; count <= 1 {
		delete(t.activeConnects, id)
	} else {
		t.activeConnects[id] = count - 1
	}
	requestData := t.requests[request]
	duration := int64(0)
	if !requestData.startedAt.IsZero() {
		duration = time.Since(requestData.startedAt).Milliseconds()
	}
	delete(t.requests, request)
	t.writeLocked("host_connect_completed", map[string]any{
		"request_ref": fmt.Sprintf("request-%d", request), "outcome": traceConnectOutcome(err, authenticated),
		"peer_ref": t.peerLocked(id), "source": requestData.source,
		"error_category": category, "duration_ms": max(int64(0), duration),
	})
}

func (t *labTrace) disconnectRequested(id peer.ID) {
	if t == nil {
		return
	}
	t.record("peer_disconnect_requested", map[string]any{
		"peer_ref": t.peer(id), "event_semantics": "local API requested closure of all connections to this peer",
	})
}

func (t *labTrace) peerDisconnected(id peer.ID, generation uint64, sockets map[string]uint64) {
	if t == nil {
		return
	}
	t.record("peer_disconnected", map[string]any{
		"peer_ref": t.peer(id), "network_generation": generation,
		"socket_generations": socketGenerationValues(sockets),
		"event_semantics":    "libp2p peer-level Disconnected notification after no connections to peer remain",
	})
}

func (t *labTrace) recoveryPlan(candidates []labTraceRecoveryCandidate, chosen peer.ID, generation uint64, sockets map[string]uint64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	items := make([]map[string]any, 0, min(len(candidates), 12))
	for index, candidate := range candidates[:min(len(candidates), 12)] {
		addresses := make([]map[string]any, 0, min(len(candidate.addresses), recoveryMaxAddressesPerPeer))
		for addressIndex, address := range candidate.addresses[:min(len(candidate.addresses), recoveryMaxAddressesPerPeer)] {
			endpointRef, transport, family := t.endpointLocked(address)
			addresses = append(addresses, map[string]any{"candidate_index": addressIndex,
				"endpoint_ref": endpointRef, "transport": transport, "address_family": family})
		}
		lastSuccessAgeMS := int64(-1)
		if !candidate.lastSuccess.IsZero() {
			lastSuccessAgeMS = max(int64(0), time.Since(candidate.lastSuccess).Milliseconds())
		}
		observationAgeMS := int64(-1)
		if !candidate.observedAt.IsZero() {
			observationAgeMS = max(int64(0), time.Since(candidate.observedAt).Milliseconds())
		}
		items = append(items, map[string]any{
			"candidate_order": index, "peer_ref": t.peerLocked(candidate.id), "selected": candidate.id == chosen,
			"priority": candidate.priority, "path_rank": candidate.pathRank,
			"path_rank_available": candidate.pathRankAvailable,
			"source":              traceCandidateSource(candidate.source, candidate.id), "confidence": traceLabelOrOther(candidate.confidence),
			"direct_path_available": candidate.directPath, "relay_path_available": candidate.relayPath,
			"last_authenticated_success_age_ms": lastSuccessAgeMS,
			"candidate_observation_age_ms":      observationAgeMS, "addresses": addresses,
		})
	}
	t.writeLocked("recovery_candidate_evaluation", map[string]any{
		"candidate_count": len(candidates), "candidate_list_truncated": len(candidates) > len(items),
		"candidates": items, "selected_peer_ref": t.peerLocked(chosen),
		"selected_order":     selectedTraceCandidateOrder(candidates, chosen),
		"network_generation": generation, "socket_generations": socketGenerationValues(sockets),
		"event_semantics": "PRNL peer-candidate evaluation order; not libp2p address dial execution order",
	})
}

func (t *labTrace) connection(kind string, id peer.ID, conn network.Conn, generation uint64, sockets map[string]uint64) {
	if t == nil || conn == nil {
		return
	}
	localRef, localTransport, localFamily := t.endpoint(conn.LocalMultiaddr())
	remoteRef, remoteTransport, remoteFamily := t.endpoint(conn.RemoteMultiaddr())
	transport := traceLabelOrOther(string(conn.ConnState().Transport))
	if transport == "other" {
		transport = remoteTransport
	}
	family := remoteFamily
	if family == "unknown" {
		family = localFamily
	}
	direction := "unknown"
	if conn.Stat().Direction == network.DirInbound {
		direction = "inbound"
	} else if conn.Stat().Direction == network.DirOutbound {
		direction = "outbound"
	}
	connectionType := "direct"
	if strings.Contains(conn.RemoteMultiaddr().String(), "/p2p-circuit") {
		connectionType = "relay"
	}
	t.mu.Lock()
	active := t.activeConnects[id]
	t.writeLocked("authenticated_connection", map[string]any{
		"notification": traceLabelOrOther(kind), "peer_ref": t.peerLocked(id),
		"local_endpoint_ref": localRef, "remote_endpoint_ref": remoteRef,
		"transport": transport, "address_family": family, "connection_direction": direction,
		"connection_type": connectionType, "authenticated": true,
		"active_host_connect_requests_for_peer": active,
		"network_generation":                    generation, "socket_generations": socketGenerationValues(sockets),
		"local_endpoint_transport": localTransport,
	})
	t.mu.Unlock()
}

func (t *labTrace) networkGeneration(generation uint64, sockets map[string]uint64, reason string) {
	if t == nil {
		return
	}
	t.record("network_generation_observed", map[string]any{
		"network_generation": generation, "socket_generations": socketGenerationValues(sockets),
		"reason": traceLabelOrOther(reason),
	})
}

func (t *labTrace) OpenedConnection(direction network.Direction, publicKey crypto.PubKey, state network.ConnectionState, local ma.Multiaddr) {
	if t == nil {
		return
	}
	peerRef := "unavailable"
	if publicKey != nil {
		if id, err := peer.IDFromPublicKey(publicKey); err == nil {
			peerRef = t.peer(id)
		}
	}
	endpointRef, transport, family := t.endpoint(local)
	t.record("transport_connection_opened", map[string]any{
		"peer_ref": peerRef, "local_endpoint_ref": endpointRef,
		"transport": traceTransport(state.Transport, transport), "address_family": family,
		"connection_direction": traceDirection(direction), "authenticated": false,
	})
}

func (t *labTrace) ClosedConnection(direction network.Direction, duration time.Duration, state network.ConnectionState, local ma.Multiaddr) {
	if t == nil {
		return
	}
	endpointRef, transport, family := t.endpoint(local)
	t.record("transport_connection_closed", map[string]any{
		"local_endpoint_ref": endpointRef, "transport": traceTransport(state.Transport, transport),
		"address_family": family, "connection_direction": traceDirection(direction),
		"duration_ms": duration.Milliseconds(),
	})
}

func (t *labTrace) CompletedHandshake(duration time.Duration, state network.ConnectionState, local ma.Multiaddr) {
	if t == nil {
		return
	}
	endpointRef, transport, family := t.endpoint(local)
	t.record("transport_handshake_completed", map[string]any{
		"local_endpoint_ref": endpointRef, "transport": traceTransport(state.Transport, transport),
		"address_family": family, "duration_ms": duration.Milliseconds(), "authenticated_peer": false,
	})
}

func (t *labTrace) FailedDialing(address ma.Multiaddr, dialErr error, cause error) {
	if t == nil {
		return
	}
	endpointRef, transport, family := t.endpoint(address)
	t.record("address_dial_failure_completed", map[string]any{
		"endpoint_ref": endpointRef, "transport": transport, "address_family": family,
		"error_category": traceErrorCategory(dialErr), "cause_category": traceErrorCategory(cause),
		"event_semantics": "actual address dial failure observed at completion; target and start order unavailable from pinned hook",
	})
}

func (t *labTrace) DialCompleted(success bool, totalDials int, latency time.Duration) {
	if t == nil {
		return
	}
	outcome := "failed"
	if success {
		outcome = "success"
	}
	t.record("dial_worker_completed", map[string]any{
		"outcome": outcome, "aggregate_address_dials": max(0, min(totalDials, 64)),
		"duration_ms": latency.Milliseconds(), "target_peer_ref": "unavailable_from_hook",
	})
}

func (t *labTrace) DialRankingDelay(delay time.Duration) {
	if t == nil {
		return
	}
	t.record("dial_ranking_delay", map[string]any{"duration_ms": delay.Milliseconds()})
}

func (t *labTrace) UpdatedBlackHoleSuccessCounter(name string, state libp2pswarm.BlackHoleState, nextProbeAfter int, successFraction float64) {
	if t == nil {
		return
	}
	// Preserve only coarse scheduler state and omit free-form internal names.
	t.record("libp2p_backoff_state", map[string]any{
		"state_code": int(state), "next_probe_after_count": max(0, min(nextProbeAfter, 1_000_000)),
		"success_fraction_milli": int(max(0, min(successFraction, 1)) * 1000),
		"name_omitted":           name != "",
	})
}

func (t *labTrace) endpoint(address ma.Multiaddr) (string, string, string) {
	if t == nil {
		return "unknown", "unknown", "unknown"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.endpointLocked(address)
}

func (t *labTrace) endpointLocked(address ma.Multiaddr) (string, string, string) {
	if address == nil {
		return "unknown", "unknown", "unknown"
	}
	raw := address.String()
	ref := t.endpoints[raw]
	if ref == "" {
		if len(t.endpoints) >= labTraceMaxEndpoints {
			return "endpoint-overflow", "unknown", "unknown"
		}
		ref = fmt.Sprintf("endpoint-%d", len(t.endpoints)+1)
		t.endpoints[raw] = ref
	}
	transport, family := "unknown", "unknown"
	if strings.Contains(raw, "/p2p-circuit") {
		transport = "relay"
	} else if strings.Contains(raw, "/quic-v1") {
		transport = "quic"
	} else if strings.Contains(raw, "/tcp/") {
		transport = "tcp"
	}
	if strings.Contains(raw, "/ip4/") {
		family = "ipv4"
	} else if strings.Contains(raw, "/ip6/") {
		family = "ipv6"
	}
	return ref, transport, family
}

func (t *labTrace) peer(id peer.ID) string {
	if t == nil || id == "" {
		return "unknown"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.peerLocked(id)
}

func (t *labTrace) peerLocked(id peer.ID) string {
	if id == "" {
		return "unknown"
	}
	ref := t.peers[id]
	if ref == "" {
		if len(t.peers) >= labTraceMaxPeers {
			return "peer-overflow"
		}
		ref = fmt.Sprintf("peer-%d", len(t.peers)+1)
		t.peers[id] = ref
	}
	return ref
}

func (t *labTrace) record(event string, fields map[string]any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeLocked(event, fields)
}

func (t *labTrace) writeLocked(event string, fields map[string]any) {
	if t == nil || t.file == nil || t.closed || t.events >= labTraceMaxEvents || t.bytes >= labTraceMaxBytes {
		return
	}
	t.sequence++
	item := map[string]any{
		"schema": labTraceSchemaVersion, "sequence": t.sequence,
		"elapsed_ms": t.elapsedLocked(), "profile_ref": t.profile,
		"role": t.role, "event": traceLabelOrOther(event),
	}
	for key, value := range fields {
		item[key] = value
	}
	encoded, err := json.Marshal(item)
	if err != nil || len(encoded)+1 > labTraceMaxBytes-t.bytes {
		return
	}
	encoded = append(encoded, '\n')
	n, err := t.file.Write(encoded)
	if err != nil || n != len(encoded) {
		return
	}
	t.bytes += n
	t.events++
}

func (t *labTrace) elapsedLocked() int64 {
	if t == nil || t.started.IsZero() {
		return 0
	}
	return max(int64(0), time.Since(t.started).Milliseconds())
}

func socketGenerationValues(sockets map[string]uint64) []uint64 {
	values := make([]uint64, 0, len(sockets))
	for _, generation := range sockets {
		values = append(values, generation)
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	if len(values) > 16 {
		values = values[:16]
	}
	return values
}

func selectedTraceCandidateOrder(candidates []labTraceRecoveryCandidate, selected peer.ID) int {
	for index, candidate := range candidates {
		if candidate.id == selected {
			return index
		}
	}
	return -1
}

func traceErrorCategory(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, libp2pswarm.ErrDialBackoff):
		return "native_dial_backoff"
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "network_timeout"
		}
		return "network_or_transport_error"
	}
}

func traceConnectOutcome(err error, authenticated bool) string {
	if authenticated {
		return "authenticated_connection_present"
	}
	if err == nil {
		return "no_authenticated_connection_observed"
	}
	return traceErrorCategory(err)
}

func traceTransport(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return traceLabelOrOther(value)
}

func traceDirection(direction network.Direction) string {
	if direction == network.DirInbound {
		return "inbound"
	}
	if direction == network.DirOutbound {
		return "outbound"
	}
	return "unknown"
}

func traceLabelOrOther(value string) string {
	if !labTraceLabel(value) {
		return "other"
	}
	return value
}

func traceCandidateSource(source string, id peer.ID) string {
	if id != "" && source == id.String() {
		return "authenticated-peer-record"
	}
	switch source {
	case "manual", "configuration", "connection", "dht", "dht-peer-routing", "invite-v2",
		"peer-assisted", "mdns-lan", "gossip", "relay-reservation":
		return source
	default:
		return "other"
	}
}

func labTraceLabel(value string) bool {
	if value == "" || len(value) > 48 {
		return false
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}
