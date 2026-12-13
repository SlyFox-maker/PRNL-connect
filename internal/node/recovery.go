package node

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
)

const (
	recoveryBaseDelay           = 2 * time.Second
	recoveryMaxDelay            = 2 * time.Minute
	recoveryMaxConnections      = 4
	recoveryAttemptTimeout      = 3 * operationTimeout
	dhtPeerLookupCooldown       = 5 * time.Minute
	maxColdLookupCandidates     = 8
	recoveryHistoryLifetime     = 24 * time.Hour
	recoveryMaxAddressesPerPeer = 8
	recoveryNewAddressCooldown  = 15 * time.Second
	coordinatorRejectCooldown   = 45 * time.Second
	coordinatorRejectMaxDelay   = 5 * time.Minute
	coordinatorSuccessLifetime  = 5 * time.Minute
	coordinatorStateFreshness   = 10 * time.Minute
)

// RecoveryStatus describes bounded background dialing, not a live connection.
type RecoveryStatus struct {
	State            string
	Candidates       int
	LastError        string
	LastFailureClass string
	NextAttempt      time.Time
}

type retryState struct {
	failures               int
	next                   time.Time
	lastErr                string
	lastFailureClass       string
	currentStrategy        string
	selectedTransport      string
	lastSuccessfulStrategy string
	coordinationSession    string
	lastAttemptAt          time.Time
	lastHintWake           time.Time
	lastAttemptAddresses   []string
	lastAddressLookupAt    time.Time
	nextAddressLookupAt    time.Time
	addressLookupStatus    string
}

type coordinatorRejectionState struct {
	failures          uint8
	next              time.Time
	lastFailureSeen   time.Time
	lastHintRecheck   time.Time
	targetFingerprint string
}

// PeerRecoveryStatus is the latest local connection decision for one peer.
// It describes attempts and authenticated live links separately from hints.
type PeerRecoveryStatus struct {
	CurrentStrategy        string
	SelectedTransport      string
	LastSuccessfulStrategy string
	LastError              string
	LastFailureClass       string
	NextAttempt            time.Time
	CoordinationSession    string
	AddressLookupStatus    string
	LastAddressLookup      time.Time
	NextAddressLookup      time.Time
}

type recoveryCandidate struct {
	id            peer.ID
	info          peer.AddrInfo
	priority      uint8
	pathRank      uint8
	pathRankAt    time.Time
	lastAttempt   time.Time
	lastSuccess   time.Time
	observedAt    time.Time
	lastConnected time.Time
	lastSeen      time.Time
	source        string
	confidence    string
	directPath    bool
	relayPath     bool
}

// usableRecordAddresses excludes invalid, mismatched, wildcard, and expired endpoints.
// A retained address is only a dial hint; libp2p authenticates the remote Peer ID.
func usableRecordAddresses(record PeerRecord, now time.Time) []multiaddr.Multiaddr {
	id, err := peer.Decode(record.PeerID)
	if err != nil {
		return nil
	}
	// Older registry files used LastSeen for both peer metadata and address age.
	addressesObservedAt := addressObservationTime(record)
	addressesAge := now.Sub(addressesObservedAt)
	addressesFresh := !addressesObservedAt.IsZero() && addressesAge >= 0 && addressesAge <= peerLifetime
	var successful, current []string
	seen := make(map[string]struct{}, len(record.LastSuccessfulAddresses)+len(record.Addresses))
	appendAddress := func(raw string, target *[]string) {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return
		}
		if embedded, err := peer.AddrInfoFromP2pAddr(address); err == nil {
			if embedded.ID != id || len(embedded.Addrs) != 1 {
				return
			}
			address = embedded.Addrs[0]
		} else if _, err := address.ValueForProtocol(multiaddr.P_P2P); err == nil {
			return
		}
		if !hasSupportedDialTransport(address) {
			return
		}
		var ip netip.Addr
		if rawIP, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
			ip, err = netip.ParseAddr(rawIP)
			if err != nil {
				return
			}
		} else if rawIP, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
			ip, err = netip.ParseAddr(rawIP)
			if err != nil {
				return
			}
		} else {
			return
		}
		if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return
		}
		port := ""
		if value, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
			port = value
		} else if value, err := address.ValueForProtocol(multiaddr.P_UDP); err == nil {
			port = value
		}
		if port == "" || port == "0" {
			return
		}
		if _, exists := seen[address.String()]; exists {
			return
		}
		seen[address.String()] = struct{}{}
		*target = append(*target, address.String())
	}
	var successfulEntries []SuccessfulPeerAddress
	for _, entry := range record.LastSuccessfulAddresses {
		age := now.Sub(entry.LastSuccessful)
		if !entry.LastSuccessful.IsZero() && age >= 0 && age <= successfulAddressLifetime {
			successfulEntries = append(successfulEntries, entry)
		}
	}
	sort.Slice(successfulEntries, func(i, j int) bool {
		if !successfulEntries[i].LastSuccessful.Equal(successfulEntries[j].LastSuccessful) {
			return successfulEntries[i].LastSuccessful.After(successfulEntries[j].LastSuccessful)
		}
		return successfulEntries[i].Address < successfulEntries[j].Address
	})
	for _, entry := range successfulEntries {
		appendAddress(entry.Address, &successful)
	}
	if addressesFresh {
		for _, raw := range record.Addresses {
			appendAddress(raw, &current)
		}
	}

	// Keep recent authenticated endpoints first, but reserve half of the fixed
	// recovery budget for current state when enough current alternatives exist.
	// Otherwise stale-but-successful history could crowd every fresh endpoint
	// out of the candidate set after an address change.
	result := make([]multiaddr.Multiaddr, 0, recoveryMaxAddressesPerPeer)
	selected := make(map[string]struct{}, recoveryMaxAddressesPerPeer)
	appendSelected := func(raw string) {
		if len(result) >= recoveryMaxAddressesPerPeer {
			return
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return
		}
		if _, ok := selected[address.String()]; ok {
			return
		}
		selected[address.String()] = struct{}{}
		result = append(result, address)
	}
	preferredSuccesses := len(successful)
	if len(current) > 0 {
		preferredSuccesses = min(preferredSuccesses, recoveryMaxAddressesPerPeer/2)
	}
	for _, raw := range successful[:preferredSuccesses] {
		appendSelected(raw)
	}
	for _, raw := range selectPeerAddressSubset(current, recoveryMaxAddressesPerPeer-len(result)) {
		appendSelected(raw)
	}
	for _, raw := range successful[preferredSuccesses:] {
		appendSelected(raw)
	}
	return result
}

// hasSupportedDialTransport excludes syntactically valid UDP endpoints that
// do not identify a transport implemented by this libp2p host. Relay circuit
// addresses remain valid when their relay hop uses TCP or QUIC v1.
func hasSupportedDialTransport(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_WEBRTC_DIRECT); err == nil {
		certhashes := 0
		multiaddr.ForEach(address, func(component multiaddr.Component) bool {
			if component.Protocol().Code == multiaddr.P_CERTHASH {
				certhashes++
			}
			return true
		})
		return certhashes > 0
	}
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		return true
	}
	_, err := address.ValueForProtocol(multiaddr.P_QUIC_V1)
	return err == nil
}

func (n *Node) recoveryCandidates(now time.Time) []recoveryCandidate {
	var candidates []recoveryCandidate
	var cold []PeerRecord
	discoveredEntries, _ := n.discoveryMetadataSnapshot()
	n.recoveryMu.Lock()
	retryStates := make(map[peer.ID]retryState, len(n.retries))
	for id, state := range n.retries {
		retryStates[id] = state
	}
	n.recoveryMu.Unlock()
	for _, record := range n.registry.peerSnapshot() {
		id, err := peer.Decode(record.PeerID)
		if err != nil || id == n.host.ID() || n.interactivePeerChecking(id) {
			continue
		}
		addrs := n.recoveryAddresses(record, now)
		if !historicalRecoveryEligible(record, now) || len(addrs) == 0 {
			if historicalLookupEligible(record, now) {
				cold = append(cold, record)
			}
			continue
		}
		if n.relayDiagnostic && now.Sub(record.LastSeen) < 10*time.Minute && n.Connected(n.forcedRelay.relayPeer()) {
			if circuit := n.forcedRelay.circuitHint(id); circuit != nil {
				addrs = append(addrs, circuit)
			}
		}
		if len(addrs) == 0 {
			continue
		}
		relayPath := false
		for _, address := range addrs {
			if transportFor(address) == "libp2p-relay-v2" {
				relayPath = true
				break
			}
		}
		candidates = append(candidates, makeRecoveryCandidate(record, id, addrs, relayPath, retryStates[id], now))
	}
	for _, local := range n.lanRecoveryCandidates(now) {
		merged := false
		for index := range candidates {
			if candidates[index].id != local.id {
				continue
			}
			candidates[index].info.Addrs = uniqueMultiaddrs(append(candidates[index].info.Addrs, local.info.Addrs...))
			merged = true
			break
		}
		if !merged {
			candidates = append(candidates, local)
		}
	}
	if n.dhtRoutingReady() {
		lookupTimes := make(map[string]time.Time, len(cold))
		for _, record := range cold {
			if id, err := peer.Decode(record.PeerID); err == nil {
				lookupTimes[record.PeerID] = retryStates[id].lastAddressLookupAt
			}
		}
		orderColdLookupCandidates(cold, lookupTimes)
		for _, record := range cold[:min(len(cold), maxColdLookupCandidates)] {
			id, err := peer.Decode(record.PeerID)
			if err == nil && !n.Connected(id) {
				candidate := makeRecoveryCandidate(record, id, nil, false, retryStates[id], now)
				candidate.source = "dht-peer-routing"
				candidate.confidence = "historical"
				candidate.priority = 4
				candidates = append(candidates, candidate)
			}
		}
	}
	candidateIndexes := make(map[peer.ID]int, len(candidates))
	for index := range candidates {
		if _, exists := candidateIndexes[candidates[index].id]; !exists {
			candidateIndexes[candidates[index].id] = index
		}
	}
	for _, entry := range discoveredEntries {
		id := entry.id
		if id == n.host.ID() || n.interactivePeerChecking(id) {
			continue
		}
		addresses := n.discoveryRecoveryAddresses(entry, now)
		if len(addresses) == 0 {
			continue
		}
		if index, exists := candidateIndexes[id]; exists {
			candidate := &candidates[index]
			candidate.info.Addrs = uniqueMultiaddrs(append(candidate.info.Addrs, addresses...))
			candidate.info.Addrs = candidate.info.Addrs[:min(len(candidate.info.Addrs), recoveryMaxAddressesPerPeer)]
			if len(candidate.info.Addrs) > 0 {
				candidate.relayPath = candidate.relayPath || hasRelayPath(candidate.info.Addrs)
				if candidate.source == "dht-peer-routing" && candidate.observedAt.IsZero() {
					candidate.source = "dht"
					candidate.confidence = "indirect"
					candidate.observedAt = entry.metadata.observedAt
					candidate.lastSeen = entry.metadata.observedAt
					candidate.priority = 3
				}
			}
			continue
		}
		record := PeerRecord{PeerID: id.String(), Source: "dht", Confidence: "indirect", LastSeen: entry.metadata.observedAt}
		candidate := makeRecoveryCandidate(record, id, addresses, hasRelayPath(addresses), retryStates[id], now)
		candidate.priority = 3
		candidates = append(candidates, candidate)
		candidateIndexes[id] = len(candidates) - 1
	}
	for index := range candidates {
		candidates[index].directPath = hasDirectRecoveryPath(candidates[index].info.Addrs)
		candidates[index].relayPath = hasRelayPath(candidates[index].info.Addrs)
	}
	n.rankRecoveryCandidatesByPeerPath(candidates, now)
	sortRecoveryCandidates(candidates)
	return candidates
}

func hasRelayPath(addresses []multiaddr.Multiaddr) bool {
	for _, address := range addresses {
		if transportFor(address) == "libp2p-relay-v2" {
			return true
		}
	}
	return false
}

func makeRecoveryCandidate(record PeerRecord, id peer.ID, addresses []multiaddr.Multiaddr, relayPath bool, retry retryState, now time.Time) recoveryCandidate {
	candidate := recoveryCandidate{
		id: id, info: peer.AddrInfo{ID: id, Addrs: addresses}, lastAttempt: retry.lastAttemptAt,
		lastConnected: record.LastConnected, lastSeen: record.LastSeen, source: record.Source,
		confidence: record.Confidence, directPath: hasDirectRecoveryPath(addresses), relayPath: relayPath,
	}
	for _, entry := range record.LastSuccessfulAddresses {
		age := now.Sub(entry.LastSuccessful)
		if entry.LastSuccessful.IsZero() || age < 0 || age > successfulAddressLifetime {
			continue
		}
		if entry.LastSuccessful.After(candidate.lastSuccess) {
			candidate.lastSuccess = entry.LastSuccessful
		}
	}
	candidate.observedAt = addressObservationTime(record)
	for _, hint := range record.RoutingAddressHints {
		if validRoutingAddressHint(hint, record.PeerID, now) && hint.Received.After(candidate.observedAt) {
			candidate.observedAt = hint.Received
		}
	}
	switch {
	case record.Source == "manual" || record.Source == "configuration":
		candidate.priority = 0
	case record.Confidence == "direct" && record.Source == record.PeerID && freshRecoveryEvidence(candidate.observedAt, now, coordinatorStateFreshness):
		candidate.priority = 1
	case !candidate.lastSuccess.IsZero():
		candidate.priority = 2
	case freshRecoveryEvidence(candidate.observedAt, now, routingAddressHintTTL) || relayPath:
		candidate.priority = 3
	default:
		candidate.priority = 4
	}
	return candidate
}

func hasDirectRecoveryPath(addresses []multiaddr.Multiaddr) bool {
	for _, address := range addresses {
		if transportFor(address) != "libp2p-relay-v2" && hasSupportedDialTransport(address) {
			return true
		}
	}
	return false
}

func (n *Node) rankRecoveryCandidatesByPeerPath(candidates []recoveryCandidate, now time.Time) {
	if n == nil || n.natProfiler == nil || n.reachability == nil {
		return
	}
	sockets := n.currentSocketGenerations()
	generation := n.reachability.snapshot(now, sockets).NetworkGeneration
	for index := range candidates {
		evidence := n.natProfiler.peerConnectivityFor(candidates[index].id.String())
		candidates[index].pathRank, candidates[index].pathRankAt = recoveryCandidatePathRank(
			candidates[index], evidence, now, generation, sockets)
	}
}

func recoveryCandidatePathRank(candidate recoveryCandidate, evidence []PeerConnectivityEvidence, now time.Time, networkGeneration uint64, activeSocketGenerations map[string]uint64) (uint8, time.Time) {
	var bestRank uint8
	var bestAt time.Time
	for _, item := range evidence {
		if item.PeerID != candidate.id.String() || item.EvidenceType != "connection-path" ||
			!item.AuthenticatedConnection || item.Outcome != "authenticated-connection-success" ||
			item.ConnectionType != "direct" || peerConnectivityFreshness(item, now, networkGeneration, activeSocketGenerations) != "fresh" {
			continue
		}
		if !recoveryCandidateHasPath(candidate, item) {
			continue
		}
		rank := uint8(1)
		if item.Direction == "outbound" {
			rank++
		}
		if item.SocketID != "" && item.SocketGeneration != 0 && item.SocketProvenance != "" {
			rank += 2
		}
		if rank > bestRank || rank == bestRank && item.ObservedAt.After(bestAt) {
			bestRank, bestAt = rank, item.ObservedAt
		}
	}
	return bestRank, bestAt
}

func recoveryCandidateHasPath(candidate recoveryCandidate, evidence PeerConnectivityEvidence) bool {
	if evidence.RemoteEndpoint == "" || evidence.AddressFamily == "" || evidence.Transport == "" {
		return false
	}
	remote, err := multiaddr.NewMultiaddr(evidence.RemoteEndpoint)
	if err != nil || transportFor(remote) == "libp2p-relay-v2" {
		return false
	}
	remote = baseRecoveryAddress(remote)
	if evidenceAddressFamily(remote) != evidence.AddressFamily || normalizedRecoveryTransport(transportFor(remote)) != normalizedRecoveryTransport(evidence.Transport) {
		return false
	}
	for _, address := range candidate.info.Addrs {
		if address == nil || transportFor(address) == "libp2p-relay-v2" ||
			evidenceAddressFamily(address) != evidence.AddressFamily ||
			normalizedRecoveryTransport(transportFor(address)) != normalizedRecoveryTransport(evidence.Transport) {
			continue
		}
		if baseRecoveryAddress(address).Equal(remote) {
			return true
		}
	}
	return false
}

func baseRecoveryAddress(address multiaddr.Multiaddr) multiaddr.Multiaddr {
	if base, _ := peer.SplitAddr(address); base != nil {
		return base
	}
	return address
}

func normalizedRecoveryTransport(transport string) string {
	return strings.TrimPrefix(transport, "libp2p-")
}

func freshRecoveryEvidence(at, now time.Time, lifetime time.Duration) bool {
	if at.IsZero() || at.After(now) {
		return false
	}
	return now.Sub(at) <= lifetime
}

// sortRecoveryCandidates keeps source confidence and retry fairness ahead of
// direct-path evidence. Within those boundaries it prefers a direct option and
// a fresh authenticated path to the exact endpoint. Failed attempts continue
// to use bounded backoff and rotation; they never remove a candidate.
func sortRecoveryCandidates(candidates []recoveryCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if !a.lastAttempt.Equal(b.lastAttempt) {
			if a.lastAttempt.IsZero() {
				return true
			}
			if b.lastAttempt.IsZero() {
				return false
			}
			return a.lastAttempt.Before(b.lastAttempt)
		}
		if a.directPath != b.directPath {
			return a.directPath
		}
		if a.pathRank != b.pathRank {
			return a.pathRank > b.pathRank
		}
		if !a.pathRankAt.Equal(b.pathRankAt) {
			return a.pathRankAt.After(b.pathRankAt)
		}
		if !a.lastSuccess.Equal(b.lastSuccess) {
			return a.lastSuccess.After(b.lastSuccess)
		}
		if !a.observedAt.Equal(b.observedAt) {
			return a.observedAt.After(b.observedAt)
		}
		if !a.lastConnected.Equal(b.lastConnected) {
			return a.lastConnected.After(b.lastConnected)
		}
		if !a.lastSeen.Equal(b.lastSeen) {
			return a.lastSeen.After(b.lastSeen)
		}
		return a.id.String() < b.id.String()
	})
}

// orderColdLookupCandidates gives never-looked-up peers and the longest-waiting
// identities first, so a bounded batch does not permanently starve older peers.
func orderColdLookupCandidates(cold []PeerRecord, lastLookup map[string]time.Time) {
	sort.Slice(cold, func(i, j int) bool {
		left, right := lastLookup[cold[i].PeerID], lastLookup[cold[j].PeerID]
		if !left.Equal(right) {
			return left.Before(right)
		}
		if !cold[i].LastConnected.Equal(cold[j].LastConnected) {
			return cold[i].LastConnected.After(cold[j].LastConnected)
		}
		if !cold[i].LastSeen.Equal(cold[j].LastSeen) {
			return cold[i].LastSeen.After(cold[j].LastSeen)
		}
		return cold[i].PeerID < cold[j].PeerID
	})
}

func (n *Node) recoveryAddresses(record PeerRecord, now time.Time) []multiaddr.Multiaddr {
	addresses := n.recoveryPolicy.filterRecordAddresses(record, now)
	for _, hint := range record.RoutingAddressHints {
		if !validRoutingAddressHint(hint, record.PeerID, now) {
			continue
		}
		hintRecord := PeerRecord{PeerID: record.PeerID, Source: hint.Source, Confidence: "indirect", LastSeen: hint.Received, Addresses: []string{hint.Address}}
		addresses = append(addresses, n.recoveryPolicy.filterRecordAddresses(hintRecord, now)...)
	}
	addresses = uniqueMultiaddrs(addresses)
	return addresses[:min(len(addresses), recoveryMaxAddressesPerPeer)]
}

func uniqueMultiaddrs(addresses []multiaddr.Multiaddr) []multiaddr.Multiaddr {
	seen := make(map[string]struct{}, len(addresses))
	result := make([]multiaddr.Multiaddr, 0, len(addresses))
	for _, address := range addresses {
		if address == nil {
			continue
		}
		if _, exists := seen[address.String()]; exists {
			continue
		}
		seen[address.String()] = struct{}{}
		result = append(result, address)
	}
	return result
}

func historicalLookupEligible(record PeerRecord, _ time.Time) bool {
	return record.Confidence == "historical" && validPeerID(record.PeerID)
}

func historicalRecoveryEligible(record PeerRecord, now time.Time) bool {
	for _, hint := range record.RoutingAddressHints {
		if validRoutingAddressHint(hint, record.PeerID, now) {
			return true
		}
	}
	if record.Source == "configuration" || record.Source == "manual" {
		return true
	}
	// A peer hint received over an authenticated Control Protocol stream is
	// useful as a bounded entry-point candidate after restart even when this
	// node has never connected to the hinted peer directly. Source identifies
	// the authenticated neighbor that supplied the hint; the address remains
	// unverified and still passes recoveryAddressPolicy before dialing.
	addressesObservedAt := addressObservationTime(record)
	if source, err := peer.Decode(record.Source); err == nil && source.String() != record.PeerID {
		age := now.Sub(addressesObservedAt)
		if age >= 0 && age <= recoveryHistoryLifetime {
			return true
		}
	}
	if !record.LastConnected.IsZero() && !record.LastConnected.After(now.Add(time.Minute)) {
		connectionAge := now.Sub(record.LastConnected)
		if connectionAge >= 0 && connectionAge <= recoveryHistoryLifetime {
			return true
		}
		// A locally authenticated endpoint may remain a lower-confidence
		// recovery hint for the existing seven-day address lifetime. Do not
		// extend that window for an address most recently supplied by a third
		// party; those Control hints retain their shorter 24-hour policy above.
		sourceID, sourceErr := peer.Decode(record.Source)
		locallyAuthenticated := record.Source == "connection" || sourceErr == nil && sourceID.String() == record.PeerID
		addressAge := now.Sub(addressesObservedAt)
		if locallyAuthenticated && len(record.Addresses) > 0 && connectionAge <= peerLifetime && addressAge >= 0 && addressAge <= peerLifetime {
			return true
		}
	}
	return false
}

func (n *Node) restorePeerstore(now time.Time) {
	for _, candidate := range n.recoveryCandidates(now) {
		n.host.Peerstore().AddAddrs(candidate.id, candidate.info.Addrs, peerstore.TempAddrTTL)
	}
}

func (n *Node) dhtRoutingReady() bool {
	n.dhtMu.RLock()
	defer n.dhtMu.RUnlock()
	return n.dht != nil && n.dht.RoutingTable().Size() > 0
}

func retryDelay(failures int) time.Duration {
	delay := recoveryBaseDelay
	for i := 1; i < failures && delay < recoveryMaxDelay; i++ {
		delay = min(delay*2, recoveryMaxDelay)
	}
	return delay + time.Duration(rand.Int64N(int64(delay/4)+1))
}

func (n *Node) wakeRecovery() {
	select {
	case n.recoveryWake <- struct{}{}:
	default:
	}
}

// wakeRecoveryAfterNetworkChange accelerates only existing per-peer retries.
// Failure counts and libp2p's address-level backoff remain untouched.
func (n *Node) wakeRecoveryAfterNetworkChange(now time.Time) {
	n.recoveryMu.Lock()
	for id, state := range n.retries {
		if state.lastAttemptAt.IsZero() || !state.next.After(now) {
			continue
		}
		eligibleAt := now
		if !state.lastHintWake.IsZero() && state.lastHintWake.Add(recoveryNewAddressCooldown).After(eligibleAt) {
			eligibleAt = state.lastHintWake.Add(recoveryNewAddressCooldown)
		}
		state.next = eligibleAt
		state.lastHintWake = eligibleAt
		n.retries[id] = state
	}
	n.recoveryMu.Unlock()
	n.wakeRecovery()
}

func recoveryAddressStrings(addresses []multiaddr.Multiaddr) []string {
	result := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address != nil {
			result = append(result, address.String())
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func hasUnattemptedRecoveryAddress(addresses []multiaddr.Multiaddr, attempted []string) bool {
	if len(attempted) == 0 {
		return false
	}
	known := make(map[string]struct{}, len(attempted))
	for _, address := range attempted {
		known[address] = struct{}{}
	}
	for _, address := range addresses {
		if address == nil {
			continue
		}
		if _, tried := known[address.String()]; !tried {
			return true
		}
	}
	return false
}

func expediteRecoveryForNewAddress(state *retryState, addresses []multiaddr.Multiaddr, now time.Time) bool {
	if state == nil || !state.next.After(now) || state.lastAttemptAt.IsZero() || !hasUnattemptedRecoveryAddress(addresses, state.lastAttemptAddresses) {
		return false
	}
	// Keep the failure count so endpoint churn cannot reset exponential
	// backoff indefinitely. Only this peer's Recovery timer is accelerated;
	// libp2p's per-address dial backoff remains untouched.
	eligibleAt := now
	if !state.lastHintWake.IsZero() && state.lastHintWake.Add(recoveryNewAddressCooldown).After(eligibleAt) {
		eligibleAt = state.lastHintWake.Add(recoveryNewAddressCooldown)
	}
	state.next = eligibleAt
	state.lastHintWake = eligibleAt
	return true
}

func (n *Node) recoverySnapshot() RecoveryStatus {
	n.recoveryMu.Lock()
	defer n.recoveryMu.Unlock()
	return n.recoveryStatus
}

func (n *Node) peerRecoverySnapshot(id peer.ID) PeerRecoveryStatus {
	n.recoveryMu.Lock()
	defer n.recoveryMu.Unlock()
	state := n.retries[id]
	return PeerRecoveryStatus{
		CurrentStrategy:        state.currentStrategy,
		SelectedTransport:      state.selectedTransport,
		LastSuccessfulStrategy: state.lastSuccessfulStrategy,
		LastError:              state.lastErr,
		LastFailureClass:       state.lastFailureClass,
		NextAttempt:            state.next,
		CoordinationSession:    state.coordinationSession,
		AddressLookupStatus:    state.addressLookupStatus,
		LastAddressLookup:      state.lastAddressLookupAt,
		NextAddressLookup:      state.nextAddressLookupAt,
	}
}

func recoveryFailureClass(err error) string {
	if err == nil {
		return ""
	}
	message := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, swarm.ErrDialBackoff):
		return "libp2p dial backoff"
	case errors.Is(err, swarm.ErrDialRefusedBlackHole):
		return "libp2p UDP black-hole suppression"
	case errors.Is(err, swarm.ErrNoAddresses), errors.Is(err, swarm.ErrNoGoodAddresses):
		return "no usable endpoint"
	case errors.Is(err, context.DeadlineExceeded):
		return "connection attempt timed out"
	case errors.Is(err, context.Canceled):
		return "connection attempt cancelled"
	case strings.Contains(message, "coordinator is not connected to target"), strings.Contains(message, "no connected compatible coordinator"):
		return "coordinator unavailable for target"
	case strings.Contains(message, "no dht routing peers"), strings.Contains(message, "dht address refresh failed"):
		return "DHT refresh unavailable"
	default:
		if category := TransportFailureCategory(err); category != "unknown" {
			return category
		}
		return "connection attempt failed"
	}
}

func recoveryFailureEvidenceCode(err error) string {
	classification := strings.ToLower(recoveryFailureClass(err))
	var code strings.Builder
	previousSeparator := false
	for _, char := range classification {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			code.WriteRune(char)
			previousSeparator = false
		case !previousSeparator && code.Len() > 0:
			code.WriteByte('_')
			previousSeparator = true
		}
		if code.Len() >= 64 {
			break
		}
	}
	return strings.Trim(code.String(), "_")
}

func (n *Node) recordConnectivityAttemptFailure(id peer.ID, evidenceType, source, transport string, err error) {
	if n == nil || n.natProfiler == nil || id == "" || err == nil {
		return
	}
	at := time.Now()
	n.natProfiler.recordFailedAttempt(id.String(), evidenceType, source, transport,
		recoveryFailureEvidenceCode(err), n.currentNetworkGeneration(at), at)
}

func (n *Node) recoveryUnavailableReason(now time.Time) (string, string) {
	records := n.registry.peerSnapshot()
	if len(records) == 0 {
		return "no known peers", "No known peers. Add an entry point or wait for discovery."
	}
	hadStoredAddress, hadUsableAddress, hadEligibleAddress := false, false, false
	for _, record := range records {
		if len(record.Addresses) > 0 || len(record.LastSuccessfulAddresses) > 0 || len(record.RoutingAddressHints) > 0 {
			hadStoredAddress = true
		}
		if len(usableRecordAddresses(record, now)) > 0 {
			hadUsableAddress = true
		}
		if len(n.recoveryAddresses(record, now)) > 0 {
			hadEligibleAddress = true
		}
	}
	if hadUsableAddress && !hadEligibleAddress {
		return "address rejected by recovery policy", "Known endpoints are not eligible under the local recovery address policy."
	}
	if hadStoredAddress && !hadUsableAddress {
		return "stale endpoint", "Known endpoints are stale or invalid; waiting for fresh network data or a new entry point."
	}
	if n.dhtRoutingReady() {
		return "waiting for DHT address refresh", "Known Peer IDs have no usable endpoint; waiting for a bounded DHT address refresh."
	}
	if hadEligibleAddress {
		return "peer not eligible for automatic recovery", "Saved endpoints exist, but no peer is currently eligible for automatic recovery."
	}
	return "no usable endpoint", "Known Peer IDs have no usable endpoint or connected DHT route; add a new entry point."
}

func labTraceCandidates(candidates []recoveryCandidate) []labTraceRecoveryCandidate {
	result := make([]labTraceRecoveryCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		result = append(result, labTraceRecoveryCandidate{
			id: candidate.id, addresses: candidate.info.Addrs, priority: candidate.priority,
			pathRank: candidate.pathRank, pathRankAvailable: true,
			source: candidate.source, confidence: candidate.confidence,
			directPath: candidate.directPath, relayPath: candidate.relayPath, lastSuccess: candidate.lastSuccess,
			observedAt: candidate.observedAt,
		})
	}
	return result
}

func (n *Node) runRecovery() {
	defer n.workers.Done()
	for n.ctx.Err() == nil {
		now := time.Now()
		candidates := n.recoveryCandidates(now)
		connected := 0
		var chosen *recoveryCandidate
		var next time.Time
		n.recoveryMu.Lock()
		for _, candidate := range candidates {
			if n.Connected(candidate.id) {
				connected++
				state := n.retries[candidate.id]
				state.failures = 0
				state.next = time.Time{}
				state.lastErr = ""
				state.currentStrategy = ""
				n.retries[candidate.id] = state
			}
		}
		for i := range candidates {
			candidate := &candidates[i]
			if n.Connected(candidate.id) {
				continue
			}
			state := n.retries[candidate.id]
			if state.next.After(now) && expediteRecoveryForNewAddress(&state, candidate.info.Addrs, now) {
				n.retries[candidate.id] = state
			}
			if state.next.After(now) {
				if next.IsZero() || state.next.Before(next) {
					next = state.next
				}
				continue
			}
			if chosen == nil && !n.interactivePeerChecking(candidate.id) {
				chosen = candidate
			}
		}
		status := n.recoveryStatus
		status.Candidates = len(candidates)
		status.NextAttempt = next
		if connected > 0 {
			status.LastError = ""
			status.LastFailureClass = ""
		}
		if len(candidates) == 0 {
			if connected > 0 {
				status.State = "connected"
				status.NextAttempt = time.Time{}
			} else if slices.Contains(n.ActiveRoles(), "bootstrap") {
				status.State = "awaiting peers"
				status.LastError = ""
				status.LastFailureClass = ""
			} else {
				status.State = "no usable candidates"
				status.LastFailureClass, status.LastError = n.recoveryUnavailableReason(now)
			}
		} else if connected >= recoveryMaxConnections {
			status.State = "connected"
			status.NextAttempt = time.Time{}
		} else if chosen != nil {
			status.State = "connecting"
		} else if connected > 0 {
			status.State = "connected"
		} else {
			status.State = "retrying"
		}
		n.recoveryStatus = status
		n.recoveryMu.Unlock()

		if chosen != nil && connected < recoveryMaxConnections {
			n.labTrace.recoveryPlan(labTraceCandidates(candidates), chosen.id,
				n.currentNetworkGeneration(now), n.currentSocketGenerations())
			n.recoveryMu.Lock()
			state := n.retries[chosen.id]
			state.currentStrategy = "direct"
			state.lastAttemptAt = time.Now()
			state.lastAttemptAddresses = recoveryAddressStrings(chosen.info.Addrs)
			n.retries[chosen.id] = state
			n.recoveryMu.Unlock()
			ctx, cancel := context.WithTimeout(n.ctx, recoveryAttemptTimeout)
			n.recoveryMu.Lock()
			n.recoveryCancels[chosen.id] = cancel
			n.recoveryMu.Unlock()
			if n.interactivePeerChecking(chosen.id) {
				cancel()
			}
			strategy, transport, _, err := n.connectAutomatically(ctx, chosen.id)
			cancel()
			// Libp2p may complete a concurrent dial while this recovery dial
			// reports a transport/gater error. The live authenticated connection
			// is authoritative; do not back off a peer that is already connected.
			if err != nil && n.Connected(chosen.id) {
				err = nil
			}
			n.recoveryMu.Lock()
			delete(n.recoveryCancels, chosen.id)
			peerState := n.retries[chosen.id]
			peerState.currentStrategy = ""
			peerState.coordinationSession = ""
			if err != nil && errors.Is(err, context.Canceled) && n.interactivePeerChecking(chosen.id) && n.ctx.Err() == nil {
				peerState.next = time.Time{}
				n.retries[chosen.id] = peerState
				n.recoveryStatus.State = "interactive checks active"
				n.recoveryMu.Unlock()
				continue
			}
			if err == nil {
				peerState.failures = 0
				peerState.next = time.Time{}
				peerState.lastErr = ""
				peerState.lastFailureClass = ""
				peerState.selectedTransport = transport
				peerState.lastSuccessfulStrategy = strategy
				n.retries[chosen.id] = peerState
				n.recoveryStatus.LastError = ""
				n.recoveryStatus.LastFailureClass = ""
				n.recoveryStatus.NextAttempt = time.Time{}
				n.recoveryStatus.State = "connected"
			} else if n.ctx.Err() == nil {
				state := peerState
				state.failures++
				displayedErr := displayError(err)
				failureClass := recoveryFailureClass(err)
				if n.natProfiler != nil {
					observedAt := time.Now()
					n.natProfiler.recordRecoveryFailure(chosen.id.String(), transport, recoveryFailureEvidenceCode(err), n.currentNetworkGeneration(observedAt), observedAt)
				}
				message := fmt.Sprintf("%s: %s", failureClass, displayedErr)
				changed := message != state.lastErr
				state.lastErr = message
				state.lastFailureClass = failureClass
				state.next = time.Now().Add(retryDelay(state.failures))
				n.retries[chosen.id] = state
				n.recoveryStatus.LastError = fmt.Sprintf("%s: %s", chosen.id, message)
				n.recoveryStatus.LastFailureClass = failureClass
				n.recoveryStatus.NextAttempt = state.next
				n.recoveryStatus.State = "retrying"
				if chosen.id == n.bootstrap {
					n.stateMu.Lock()
					n.bootstrapError = message
					n.stateMu.Unlock()
				}
				if changed || state.failures == 1 {
					kind := "recovery-connect-failed"
					if chosen.id == n.bootstrap {
						kind = "bootstrap-connect-failed"
					}
					n.emit(Event{Kind: kind, PeerID: chosen.id, Connections: n.ConnectionCount(), Err: errors.New(message)})
				}
			}
			n.recoveryMu.Unlock()
			if err == nil {
				bootstrapCtx, bootstrapCancel := context.WithTimeout(n.ctx, operationTimeout)
				n.dhtMu.RLock()
				_ = n.dht.Bootstrap(bootstrapCtx)
				n.dhtMu.RUnlock()
				bootstrapCancel()
				detail := strategy
				if transport != "" {
					detail += " · " + transport
				}
				n.emit(Event{Kind: "recovery-connected", PeerID: chosen.id, Connections: n.ConnectionCount(), ConnectionDetail: detail})
			}
			continue
		}
		wait := 30 * time.Second
		if !next.IsZero() {
			wait = max(time.Millisecond, min(wait, time.Until(next)))
		}
		timer := time.NewTimer(wait)
		select {
		case <-n.ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-n.recoveryWake:
		case <-timer.C:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

// connectAutomatically owns the recovery decision for one peer. Fresh saved
// candidates first use the native libp2p TCP/QUIC/WSS/Relay scheduler; when no
// candidate exists, one bounded DHT refresh runs before that dial. Coordination
// remains the final bounded path through connected compatible peers.
func (n *Node) connectAutomatically(ctx context.Context, target peer.ID) (strategy, transport, sessionID string, err error) {
	plan := planRecovery(recoveryPlanFacts{HasCurrentCandidate: n.recoveryHasCurrentCandidate(target), CoordinatorReady: n.coordination != nil})
	refreshFirst := firstRecoveryAction(plan) == strategyRecoveryRefresh
	var refreshed bool
	var refreshErr error
	if refreshFirst && ctx.Err() == nil {
		refreshed, refreshErr = n.refreshPeerAddressesFromDHT(ctx, target)
		if n.Connected(target) {
			return "dht-peer-routing", n.liveTransport(target), "", nil
		}
	}
	if err = n.connectForRecovery(ctx, target); err == nil {
		return n.liveStrategy(target), n.liveTransport(target), "", nil
	}
	directErr := err
	if refreshFirst && refreshErr != nil {
		directErr = fmt.Errorf("%w; DHT address refresh failed: %w", directErr, refreshErr)
		refreshErr = nil
	}
	if n.Connected(target) {
		return n.liveStrategy(target), n.liveTransport(target), "", nil
	}
	if ctx.Err() == nil {
		n.recordConnectivityAttemptFailure(target, "recovery-direct-attempt", "recovery-direct", "", directErr)
	}
	if ctx.Err() != nil {
		return "direct", "", "", directErr
	}
	if connectivityPlanHas(plan, strategyRecoveryRefresh) && !refreshFirst {
		refreshed, refreshErr = n.refreshPeerAddressesFromDHT(ctx, target)
	}
	if n.Connected(target) {
		return "dht-peer-routing", n.liveTransport(target), "", nil
	}
	if refreshed && connectivityPlanHas(plan, strategyRecoveryDirectRetry) && !refreshFirst {
		if dialErr := n.connectForRecovery(ctx, target); dialErr == nil || n.Connected(target) {
			return "dht-peer-routing", n.liveTransport(target), "", nil
		} else {
			if ctx.Err() == nil {
				n.recordConnectivityAttemptFailure(target, "recovery-refreshed-attempt", "recovery-dht-refresh", "", dialErr)
			}
			directErr = fmt.Errorf("%w; refreshed DHT address dial failed: %w", directErr, dialErr)
		}
	}
	if refreshErr != nil {
		directErr = fmt.Errorf("%w; DHT address refresh failed: %w", directErr, refreshErr)
	}
	if ctx.Err() != nil {
		return "direct", "", "", directErr
	}
	if reason := coordinationDeferralReason(directErr); reason != "" {
		return "direct", "", "", fmt.Errorf("%s: %w", reason, directErr)
	}
	if n.coordination == nil || !connectivityPlanHas(plan, strategyRecoveryCoordination) {
		return "direct", "", "", directErr
	}
	n.refreshCoordinationCandidates()
	diagnostics := n.coordCandidates.Diagnostics(n.host.ID())
	if diagnostics.Accepted == 0 && len(n.host.Network().Peers()) > 0 && ctx.Err() == nil {
		// A live direct neighbor can refresh this node's own QUIC endpoint hint
		// without being public or holding a special role. This is attempted only
		// when coordination has no usable local candidates and remains bounded by
		// the current recovery attempt and per-peer observation cooldowns.
		observationCtx, cancel := context.WithTimeout(ctx, peerObservationTotalLimit)
		n.refreshPeerAssistedObservations(observationCtx)
		cancel()
		n.refreshCoordinationCandidates()
		diagnostics = n.coordCandidates.Diagnostics(n.host.ID())
	}
	if diagnostics.Accepted == 0 {
		detail := "no current local candidates"
		if len(diagnostics.Reasons) > 0 {
			reasons := diagnostics.Reasons[:min(len(diagnostics.Reasons), 3)]
			detail += "; rejected: " + strings.Join(reasons, ", ")
		} else if diagnostics.Rejected > 0 {
			detail += fmt.Sprintf("; %d candidates rejected by local policy", diagnostics.Rejected)
		}
		return "direct", "", "", fmt.Errorf("direct path failed: %w; coordinated QUIC unavailable: %s", directErr, detail)
	}
	coordinators := n.coordinationCoordinators(target)
	if len(coordinators) == 0 {
		return "direct", "", "", fmt.Errorf("direct path failed: %w; coordinated QUIC unavailable: no connected compatible coordinator", directErr)
	}
	coordCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	n.recoveryMu.Lock()
	state := n.retries[target]
	state.currentStrategy = "coordinated-quic"
	n.retries[target] = state
	n.recoveryMu.Unlock()
	session, coordErr := n.coordination.Coordinate(coordCtx, target, coordinators)
	if coordErr != nil {
		n.cacheCoordinatorRejections(target)
		if n.Connected(target) {
			return n.liveStrategy(target), n.liveTransport(target), session.ID, nil
		}
		if ctx.Err() == nil {
			n.recordConnectivityAttemptFailure(target, "coordinated-quic-attempt", "connection-coordination", "quic-v1", coordErr)
		}
		return "coordinated-quic", "", session.ID, fmt.Errorf("direct path failed: %w; coordinated QUIC failed: %w", directErr, coordErr)
	}
	return "coordinated-quic", n.liveTransport(target), session.ID, nil
}

func (n *Node) recoveryHasCurrentCandidate(target peer.ID) bool {
	if n == nil || target == "" {
		return false
	}
	for _, candidate := range n.recoveryCandidates(n.wallNow()) {
		if candidate.id == target && len(candidate.info.Addrs) > 0 {
			return true
		}
	}
	return false
}

// refreshPeerAddressesFromDHT performs a per-peer, cooldown-limited Kademlia
// lookup after ordinary dialing fails. Returned addresses remain unverified
// hints and pass the same Recovery policy before they are stored or dialed.
func (n *Node) refreshPeerAddressesFromDHT(ctx context.Context, id peer.ID) (bool, error) {
	if ctx == nil || id == "" || id == n.host.ID() {
		return false, errors.New("a valid remote peer and context are required for DHT refresh")
	}
	if n.Connected(id) {
		return false, nil
	}
	n.dhtMu.RLock()
	active := n.dht
	ready := active != nil && active.RoutingTable().Size() > 0
	n.dhtMu.RUnlock()
	if !ready {
		n.setAddressLookupStatus(id, "waiting for DHT routing peers", time.Time{})
		return false, errors.New("no DHT routing peers are available")
	}

	now := time.Now()
	n.recoveryMu.Lock()
	state := n.retries[id]
	if !state.lastAddressLookupAt.IsZero() && now.Sub(state.lastAddressLookupAt) < dhtPeerLookupCooldown {
		state.nextAddressLookupAt = state.lastAddressLookupAt.Add(dhtPeerLookupCooldown)
		n.retries[id] = state
		n.recoveryMu.Unlock()
		return false, nil
	}
	state.lastAddressLookupAt = now
	state.nextAddressLookupAt = now.Add(dhtPeerLookupCooldown)
	state.addressLookupStatus = "querying DHT peer routing"
	n.retries[id] = state
	n.recoveryMu.Unlock()

	lookupCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	info, lookupErr := active.FindPeer(lookupCtx, id)
	if info.ID != "" && info.ID != id {
		err := fmt.Errorf("DHT returned Peer ID %s for requested %s", info.ID, id)
		n.setAddressLookupStatus(id, "rejected · Peer ID mismatch", now)
		return false, err
	}
	if n.Connected(id) {
		n.setAddressLookupStatus(id, "peer authenticated during DHT lookup", now)
		return false, nil
	}

	candidateSources := make(map[string]string)
	for _, address := range info.Addrs {
		if address != nil {
			candidateSources[address.String()] = "dht-peer-routing"
		}
	}
	for _, address := range n.host.Peerstore().Addrs(id) {
		if address == nil {
			continue
		}
		// Peerstore does not retain the provenance of each address. Keep this
		// label conservative. The local registry expires Peerstore-only hints
		// sooner because Peerstore does not expose their original receipt time.
		source := "libp2p-peerstore"
		if previous := candidateSources[address.String()]; previous == "dht-peer-routing" {
			source = previous
		}
		candidateSources[address.String()] = source
	}
	candidateAddresses := make([]string, 0, len(candidateSources))
	for raw := range candidateSources {
		candidateAddresses = append(candidateAddresses, raw)
	}
	slices.Sort(candidateAddresses)
	if len(candidateAddresses) > maxRoutingAddressHints {
		candidateAddresses = candidateAddresses[:maxRoutingAddressHints]
	}
	known := make(map[string]struct{})
	if record, ok := n.registry.peerRecord(id.String()); ok {
		for _, address := range record.Addresses {
			known[canonicalHintAddress(address)] = struct{}{}
		}
		for _, address := range record.LastSuccessfulAddresses {
			known[canonicalHintAddress(address.Address)] = struct{}{}
		}
		for _, hint := range record.RoutingAddressHints {
			if validRoutingAddressHint(hint, id.String(), now) {
				known[canonicalHintAddress(hint.Address)] = struct{}{}
			}
		}
	}
	newBySource := map[string][]string{}
	for _, raw := range candidateAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		source := candidateSources[raw]
		lookupRecord := PeerRecord{PeerID: id.String(), Source: source, Confidence: "indirect", LastSeen: now, Addresses: []string{raw}}
		if len(n.recoveryPolicy.filterRecordAddresses(lookupRecord, now)) == 0 {
			continue
		}
		if _, exists := known[canonicalHintAddress(address.String())]; !exists {
			newBySource[source] = append(newBySource[source], address.String())
		}
	}
	newAddressCount := 0
	for _, addresses := range newBySource {
		newAddressCount += len(addresses)
	}
	if newAddressCount == 0 {
		status := "no new policy-approved addresses"
		if lookupErr != nil {
			status = "lookup failed · " + displayError(lookupErr).Error()
		} else if len(candidateAddresses) == 0 {
			status = "lookup returned no addresses"
		} else {
			status = "no new address · DHT result unchanged"
		}
		n.setAddressLookupStatus(id, status, now)
		return false, lookupErr
	}
	newMultiaddrs := make([]multiaddr.Multiaddr, 0, newAddressCount)
	stored := 0
	for _, source := range []string{"dht-peer-routing", "libp2p-peerstore"} {
		addresses := newBySource[source]
		if len(addresses) == 0 {
			continue
		}
		if len(addresses) > maxRoutingAddressHints-len(newMultiaddrs) {
			addresses = addresses[:maxRoutingAddressHints-len(newMultiaddrs)]
		}
		if n.registry.observeRoutingAddressHints(id.String(), addresses, source, now) {
			stored += len(addresses)
			for _, address := range addresses {
				if parsed, err := multiaddr.NewMultiaddr(address); err == nil {
					newMultiaddrs = append(newMultiaddrs, parsed)
				}
			}
		}
	}
	if stored == 0 {
		n.setAddressLookupStatus(id, "address rejected by bounded peer registry", now)
		return false, errors.New("DHT address result was rejected by the local peer registry")
	}
	n.host.Peerstore().AddAddrs(id, newMultiaddrs, peerstore.TempAddrTTL)
	n.requestRegistrySave()
	status := fmt.Sprintf("found %d new unverified address candidate(s)", stored)
	switch {
	case len(newBySource["dht-peer-routing"]) > 0 && len(newBySource["libp2p-peerstore"]) > 0:
		status += " via DHT peer routing and Peerstore"
	case len(newBySource["dht-peer-routing"]) > 0:
		status += " via DHT peer routing"
	default:
		status += " in libp2p Peerstore"
	}
	n.setAddressLookupStatus(id, status, now)
	n.emit(Event{Kind: "recovery-address-refreshed", PeerID: id, Connections: n.ConnectionCount()})
	return true, nil
}

func canonicalHintAddress(raw string) string {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return raw
	}
	if base, _ := peer.SplitAddr(address); base != nil {
		return base.String()
	}
	return address.String()
}

func (n *Node) setAddressLookupStatus(id peer.ID, status string, at time.Time) {
	n.recoveryMu.Lock()
	state := n.retries[id]
	state.addressLookupStatus = status
	if !at.IsZero() {
		state.lastAddressLookupAt = at
	}
	n.retries[id] = state
	n.recoveryMu.Unlock()
}

func coordinationDeferralReason(err error) string {
	switch {
	case errors.Is(err, swarm.ErrDialBackoff):
		return "direct dial deferred by libp2p per-address backoff"
	case errors.Is(err, swarm.ErrDialRefusedBlackHole):
		return "direct UDP dial suppressed by libp2p black-hole detection"
	default:
		return ""
	}
}

func (n *Node) liveStrategy(id peer.ID) string {
	if !n.Connected(id) {
		return ""
	}
	if n.connectionCounts(id).relayed > 0 && n.connectionCounts(id).direct == 0 {
		return "circuit-relay"
	}
	return "direct"
}

func (n *Node) liveTransport(id peer.ID) string {
	for _, conn := range n.host.Network().ConnsToPeer(id) {
		if transport := connectionTransport(conn); transport != "" {
			if transport == "libp2p-relay-v2" {
				return "relay"
			}
			return strings.TrimPrefix(transport, "libp2p-")
		}
	}
	return ""
}

func (n *Node) coordinationCoordinators(target peer.ID) []peer.ID {
	var eligible []peer.ID
	targetRecord, targetKnown := n.registry.peerRecord(target.String())
	targetFingerprint := recoveryHintFingerprint(targetRecord, targetKnown)
	n.recoveryMu.Lock()
	now := time.Now()
	blocked := make(map[string]coordinatorRejectionState, len(n.coordinationNegative))
	for key, state := range n.coordinationNegative {
		if strings.HasPrefix(key, target.String()+"\x00") && coordinatorTargetHintChanged(&state, targetFingerprint, now) {
			n.coordinationNegative[key] = state
		}
		if !state.next.After(now) && now.Sub(state.lastFailureSeen) > 30*time.Minute {
			delete(n.coordinationNegative, key)
		} else {
			blocked[key] = state
		}
	}
	n.recoveryMu.Unlock()
	for _, id := range n.host.Network().Peers() {
		if id == target {
			continue
		}
		state, ok := n.control.RemoteState(id)
		if !ok || !slices.Contains(state.Capabilities, "connection-coordination-v1") || !slices.Contains(state.ControlProtocols, string(coordination.ProtocolID)) {
			continue
		}
		if blocked[coordinationNegativeKey(target, id)].next.After(now) {
			continue
		}
		eligible = append(eligible, id)
	}
	return rankCoordinationCoordinators(eligible, target, n.coordination.Snapshot(), n.registry.peerSnapshot(), now)
}

type coordinatorRank struct {
	id                peer.ID
	lastSuccess       time.Time
	stateLastSeen     time.Time
	lastAuthenticated time.Time
}

func rankCoordinationCoordinators(ids []peer.ID, target peer.ID, sessions []coordination.Session, records []PeerRecord, now time.Time) []peer.ID {
	if len(ids) < 2 {
		return slices.Clone(ids)
	}
	recentSuccess := make(map[peer.ID]time.Time, len(ids))
	for _, session := range sessions {
		if session.Peer != target.String() || session.State != coordination.StateConnected || session.Coordinator == "" {
			continue
		}
		age := now.Sub(session.UpdatedAt)
		if age < 0 || age > coordinatorSuccessLifetime {
			continue
		}
		id, err := peer.Decode(session.Coordinator)
		if err == nil && session.UpdatedAt.After(recentSuccess[id]) {
			recentSuccess[id] = session.UpdatedAt
		}
	}
	recordByID := make(map[string]PeerRecord, len(records))
	for _, record := range records {
		recordByID[record.PeerID] = record
	}
	ranks := make([]coordinatorRank, 0, len(ids))
	for _, id := range ids {
		rank := coordinatorRank{id: id, lastSuccess: recentSuccess[id]}
		if record, ok := recordByID[id.String()]; ok {
			age := now.Sub(record.LastSeen)
			if age >= 0 && age <= coordinatorStateFreshness {
				rank.stateLastSeen = record.LastSeen
				if record.Confidence == "direct" && record.Source == id.String() {
					rank.lastAuthenticated = record.LastSeen
				}
			}
		}
		ranks = append(ranks, rank)
	}
	sort.SliceStable(ranks, func(i, j int) bool {
		a, b := ranks[i], ranks[j]
		if !a.lastSuccess.Equal(b.lastSuccess) {
			return a.lastSuccess.After(b.lastSuccess)
		}
		if !a.lastAuthenticated.Equal(b.lastAuthenticated) {
			return a.lastAuthenticated.After(b.lastAuthenticated)
		}
		if !a.stateLastSeen.Equal(b.stateLastSeen) {
			return a.stateLastSeen.After(b.stateLastSeen)
		}
		return a.id.String() < b.id.String()
	})
	result := make([]peer.ID, len(ranks))
	for i, rank := range ranks {
		result[i] = rank.id
	}
	return result
}

func coordinationNegativeKey(target, coordinator peer.ID) string {
	return target.String() + "\x00" + coordinator.String()
}

func recoveryHintFingerprint(record PeerRecord, exists bool) string {
	if !exists {
		return ""
	}
	var fingerprint strings.Builder
	fmt.Fprintf(&fingerprint, "%d\x00%s\x00%s\x00%s\x00%d", record.Revision, record.Incarnation, record.Source, record.Confidence, record.LastConnected.UnixNano())
	for _, address := range record.Addresses {
		fingerprint.WriteByte(0)
		fingerprint.WriteString(address)
	}
	for _, address := range record.LastSuccessfulAddresses {
		fingerprint.WriteByte(0)
		fingerprint.WriteString(address.Address)
		fingerprint.WriteByte(0)
		fmt.Fprint(&fingerprint, address.LastSuccessful.UnixNano())
	}
	for _, hint := range record.RoutingAddressHints {
		fingerprint.WriteByte(0)
		fingerprint.WriteString(hint.Source)
		fingerprint.WriteByte(0)
		fingerprint.WriteString(hint.Address)
		fingerprint.WriteByte(0)
		fmt.Fprint(&fingerprint, hint.Received.UnixNano())
	}
	return fingerprint.String()
}

// coordinatorTargetHintChanged permits a bounded re-evaluation after the
// target's material dial hints change. Duplicate DHT observations do not alter
// the fingerprint, and repeated changes cannot bypass the pair cooldown.
func coordinatorTargetHintChanged(state *coordinatorRejectionState, fingerprint string, now time.Time) bool {
	if state == nil || state.targetFingerprint == fingerprint {
		return false
	}
	state.targetFingerprint = fingerprint
	state.next = now
	if !state.lastHintRecheck.IsZero() {
		earliest := state.lastHintRecheck.Add(coordinatorRejectCooldown)
		if earliest.After(state.next) {
			state.next = earliest
		}
	}
	state.lastHintRecheck = now
	return true
}

func coordinatorRejectionDelay(failures uint8) time.Duration {
	if failures == 0 {
		failures = 1
	}
	shift := min(failures-1, uint8(7))
	delay := coordinatorRejectCooldown * time.Duration(1<<shift)
	delay = min(delay, coordinatorRejectMaxDelay)
	delay += time.Duration(rand.Int64N(int64(delay/4) + 1))
	return min(delay, coordinatorRejectMaxDelay)
}

func (n *Node) cacheCoordinatorRejections(target peer.ID) {
	if n.coordination == nil || target == "" {
		return
	}
	now := time.Now()
	targetRecord, targetKnown := n.registry.peerRecord(target.String())
	targetFingerprint := recoveryHintFingerprint(targetRecord, targetKnown)
	sessions := n.coordination.Snapshot()
	n.recoveryMu.Lock()
	defer n.recoveryMu.Unlock()
	for _, session := range sessions {
		if session.Peer != target.String() || session.LastError != "coordinator is not connected to target" || session.Coordinator == "" {
			continue
		}
		coordinator, err := peer.Decode(session.Coordinator)
		if err == nil && coordinator != target && coordinator != n.host.ID() {
			key := coordinationNegativeKey(target, coordinator)
			state := n.coordinationNegative[key]
			if session.StartedAt.After(state.lastFailureSeen) {
				if now.Sub(state.lastFailureSeen) > 30*time.Minute {
					state.failures = 0
				}
				state.failures = min(state.failures+1, uint8(8))
				state.next = now.Add(coordinatorRejectionDelay(state.failures))
				state.lastFailureSeen = session.StartedAt
				state.lastHintRecheck = now
				state.targetFingerprint = targetFingerprint
				n.coordinationNegative[key] = state
			}
		}
	}
	for len(n.coordinationNegative) > 512 {
		var oldestKey string
		var oldest time.Time
		for key, state := range n.coordinationNegative {
			if oldestKey == "" || state.next.Before(oldest) || (state.next.Equal(oldest) && key < oldestKey) {
				oldestKey, oldest = key, state.next
			}
		}
		delete(n.coordinationNegative, oldestKey)
	}
}

// AddEntryPoint saves and dials a new full multiaddress without restarting the node.
func (n *Node) AddEntryPoint(ctx context.Context, raw string) error {
	if ctx == nil {
		return errors.New("connect context is required")
	}
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return fmt.Errorf("invalid entry point multiaddress: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil {
		return fmt.Errorf("entry point must include /p2p/<peer-id>: %w", err)
	}
	if info.ID == n.host.ID() {
		return errors.New("cannot connect to this node's own Peer ID")
	}
	if err := n.AddEntryPoints([]string{raw}); err != nil {
		return err
	}
	err = n.Connect(ctx, info.ID)
	n.wakeRecovery()
	if err != nil {
		return fmt.Errorf("entry point saved for recovery; initial connection failed: %w", err)
	}
	return nil
}

// AddEntryPoints validates and stores portable dial hints, then wakes bounded
// recovery. Imported addresses are not marked connected or reachable.
func (n *Node) AddEntryPoints(rawAddresses []string) error {
	if len(rawAddresses) == 0 || len(rawAddresses) > 32 {
		return errors.New("between 1 and 32 entry points are required")
	}
	if n.ctx.Err() != nil {
		return errors.New("node is closed")
	}
	entries := make(map[string][]string)
	infos := make(map[peer.ID][]multiaddr.Multiaddr)
	now := time.Now()
	for _, raw := range rawAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return fmt.Errorf("invalid entry point multiaddress: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil {
			return fmt.Errorf("entry point must include /p2p/<peer-id>: %w", err)
		}
		if info.ID == n.host.ID() {
			return errors.New("cannot add this node's own Peer ID as an entry point")
		}
		if len(usableRecordAddresses(PeerRecord{PeerID: info.ID.String(), Addresses: []string{raw}, LastSeen: now}, now)) == 0 {
			return errors.New("entry point has no usable IP address and port")
		}
		entries[info.ID.String()] = append(entries[info.ID.String()], raw)
		infos[info.ID] = append(infos[info.ID], info.Addrs...)
	}
	if !n.registry.addManualEntries(entries, now) {
		return errors.New("entry points are invalid or exceed the peer registry capacity")
	}
	n.requestRegistrySave()
	for id, info := range infos {
		n.host.Peerstore().AddAddrs(id, info, peerstore.TempAddrTTL)
	}
	n.wakeRecovery()
	return nil
}
