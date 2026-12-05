package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/networkclock"
)

const (
	maxRegistryPeers          = 256
	maxRegistryRoutes         = 512
	maxRegistryFile           = 1 << 20
	peerLifetime              = 7 * 24 * time.Hour
	successfulAddressLifetime = 24 * time.Hour
	maxRouteLifetime          = 10 * time.Minute
	maxRouteHops              = 8
	maxSuccessfulAddresses    = 8
	maxRoutingAddressHints    = 8
	routingAddressHintTTL     = 30 * time.Minute
	relayAddressHintTTL       = 30 * time.Minute
	peerstoreAddressHintTTL   = 5 * time.Minute
	advancedInviteHintTTL     = 15 * time.Minute
)

// PeerRecord distinguishes authenticated state from a third-party hint.
type PeerRecord struct {
	PeerID                  string                     `json:"peer_id"`
	Version                 string                     `json:"version,omitempty"`
	Roles                   []string                   `json:"roles,omitempty"`
	Capabilities            []string                   `json:"capabilities,omitempty"`
	ControlProtocols        []string                   `json:"control_protocols,omitempty"`
	ProxyProtocols          []string                   `json:"proxy_protocols,omitempty"`
	Transports              []string                   `json:"transports,omitempty"`
	Addresses               []string                   `json:"addresses,omitempty"`
	RoutingAddressHints     []PeerAddressHint          `json:"routing_address_hints,omitempty"`
	LastSuccessfulAddresses []SuccessfulPeerAddress    `json:"last_successful_addresses,omitempty"`
	Source                  string                     `json:"source"`
	LastSeen                time.Time                  `json:"last_seen"`
	AddressesObservedAt     time.Time                  `json:"addresses_observed_at,omitempty"`
	LastConnected           time.Time                  `json:"last_connected,omitempty"`
	Revision                uint64                     `json:"revision"`
	Incarnation             string                     `json:"incarnation,omitempty"`
	Confidence              string                     `json:"confidence"` // direct, indirect, or historical
	ReportedReachability    *control.ReachabilityState `json:"reported_reachability,omitempty"`
}

// PeerAddressHint is an unverified address learned through a routing service.
// It is a bounded dial candidate, never proof of current reachability.
type PeerAddressHint struct {
	Address          string    `json:"address"`
	Source           string    `json:"source"`
	Transport        string    `json:"transport,omitempty"`
	Family           string    `json:"family,omitempty"`
	Claim            string    `json:"claim,omitempty"`
	NetworkEpoch     uint64    `json:"network_epoch,omitempty"`
	SocketGeneration uint64    `json:"socket_generation,omitempty"`
	Received         time.Time `json:"received"`
	Expires          time.Time `json:"expires"`
}

// SuccessfulPeerAddress records an endpoint used by an authenticated direct
// libp2p connection. It is a historical dial hint, not reachability proof.
type SuccessfulPeerAddress struct {
	Address        string    `json:"address"`
	LastSuccessful time.Time `json:"last_successful"`
}

// NeighborRecord describes a live direct neighbor, never an inferred route.
type NeighborRecord struct {
	PeerID               string         `json:"peer_id"`
	ConnectionType       string         `json:"connection_type,omitempty"`
	LocalTransports      []string       `json:"local_transports"`
	RemoteTransports     []string       `json:"remote_transports"`
	VerifiedTransports   []string       `json:"verified_transports"`
	Connections          map[string]int `json:"connections"`
	Plane                string         `json:"plane"`
	RTT                  time.Duration  `json:"rtt"`
	LastChecked          time.Time      `json:"last_checked"`
	TransitControl       bool           `json:"transit_control"`
	TransitData          bool           `json:"transit_data"`
	ReportedReachability string         `json:"reported_reachability,omitempty"`
}

// RouteCandidate is local information. It does not authorize forwarding.
type RouteCandidate struct {
	Destination    string    `json:"destination"`
	NextHop        string    `json:"next_hop"`
	LocalTransport string    `json:"local_transport"`
	Plane          string    `json:"plane"`
	Hops           int       `json:"hops"`
	Cost           uint32    `json:"cost"`
	Source         string    `json:"source"`
	Expires        time.Time `json:"expires"`
	Verified       bool      `json:"verified"`
	Revision       uint64    `json:"revision"`
	Path           []string  `json:"path"`
}

// TransportAvailability can be implemented by future transport adapters.
type TransportAvailability interface {
	Supports(transport string) bool
	CanReach(nextHop string, transport string) bool
}

type registry struct {
	mu                 sync.RWMutex
	local              string
	peers              map[string]PeerRecord
	neighbors          map[string]NeighborRecord
	routes             map[string]RouteCandidate
	seenRevision       map[string]routeVersion
	localRouteRevision uint64
}

type routeVersion struct {
	revision uint64
	expires  time.Time
}

func newRegistry(local string) *registry {
	return &registry{local: local, peers: make(map[string]PeerRecord), neighbors: make(map[string]NeighborRecord), routes: make(map[string]RouteCandidate), seenRevision: make(map[string]routeVersion)}
}

// nextLocalRouteRevision uses wall time only as an initial high-water seed;
// subsequent revisions are a persistent logical sequence and survive clock
// rollback and process restart.
func (r *registry) nextLocalRouteRevision(now time.Time) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := r.localRouteRevision + 1
	if next == 0 { // Saturate rather than wrap into a replayable low revision.
		next = r.localRouteRevision
	}
	if unixNanos := now.UnixNano(); unixNanos > 0 && uint64(unixNanos) > next {
		next = uint64(unixNanos)
	}
	r.localRouteRevision = next
	return next
}

func validPeerID(raw string) bool { _, err := peer.Decode(raw); return err == nil }

func validAddresses(addresses []string, expected string) bool {
	if len(addresses) > 16 {
		return false
	}
	for _, raw := range addresses {
		if len(raw) > 512 {
			return false
		}
		addr, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return false
		}
		if _, err4 := addr.ValueForProtocol(multiaddr.P_IP4); err4 != nil {
			if _, err6 := addr.ValueForProtocol(multiaddr.P_IP6); err6 != nil {
				return false
			}
		}
		if _, err := addr.ValueForProtocol(multiaddr.P_P2P); err == nil {
			info, err := peer.AddrInfoFromP2pAddr(addr)
			if err != nil || info.ID.String() != expected || len(info.Addrs) != 1 {
				return false
			}
		}
	}
	return true
}

func validControlStateAddresses(addresses []string, expected string) bool {
	if len(addresses) > control.MaxStateEntries {
		return false
	}
	for _, address := range addresses {
		if !validAddresses([]string{address}, expected) {
			return false
		}
	}
	return true
}

func addressObservationTime(record PeerRecord) time.Time {
	if !record.AddressesObservedAt.IsZero() {
		return record.AddressesObservedAt
	}
	return record.LastSeen
}

func validatedPeerAddresses(addresses []string, expected string) []string {
	valid := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if validAddresses([]string{address}, expected) {
			valid = append(valid, address)
		}
	}
	return selectPeerAddressSubset(valid, 16)
}

func (r *registry) observeState(state control.State, source string, now time.Time) bool {
	if !validPeerID(state.PeerID) || state.PeerID == r.local || !validControlStateAddresses(state.ListenAddresses, state.PeerID) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old, exists := r.peers[state.PeerID]
	if exists && old.Confidence == "direct" && state.Incarnation == old.Incarnation && state.Revision < old.Revision {
		return false
	}
	if !exists && len(r.peers) >= maxRegistryPeers {
		return false
	}
	direct, relay := splitRelayAddresses(state.ListenAddresses, state.PeerID)
	addresses := selectPeerAddressSubset(direct, 16)
	hints := mergeRelayAddressHints(old.RoutingAddressHints, old.Addresses, relay, state.PeerID, addressObservationTime(old), now)
	changed := !exists || old.Revision != state.Revision || old.Incarnation != state.Incarnation || old.Confidence != "direct" || !slices.Equal(old.Addresses, addresses) || !slices.Equal(old.RoutingAddressHints, hints)
	record := PeerRecord{PeerID: state.PeerID, Version: state.Version, Roles: append([]string(nil), state.Roles...), Capabilities: append([]string(nil), state.Capabilities...), ControlProtocols: append([]string(nil), state.ControlProtocols...), ProxyProtocols: append([]string(nil), state.ProxyProtocols...), Transports: append([]string(nil), state.Transports...), Addresses: addresses, AddressesObservedAt: now, RoutingAddressHints: hints, LastSuccessfulAddresses: cloneSuccessfulAddresses(old.LastSuccessfulAddresses), Source: source, LastSeen: now, LastConnected: old.LastConnected, Revision: state.Revision, Incarnation: state.Incarnation, Confidence: "direct", ReportedReachability: cloneReachability(state.Reachability)}
	if len(addresses) == 0 && len(old.Addresses) > 0 && len(direct) == 0 {
		// A relay-only state must not erase still-fresh direct hints.
		record.Addresses = slices.Clone(old.Addresses)
		record.AddressesObservedAt = old.AddressesObservedAt
	}
	r.peers[state.PeerID] = record
	return changed
}

// acceptsControlStateRevision preserves the authenticated State revision
// high-water mark in the persistent Registry when the live Control cache is
// cleared after disconnect. It does not admit or mutate a Registry record.
func (r *registry) acceptsControlStateRevision(id peer.ID, state control.State) bool {
	if id == "" || state.PeerID != id.String() || state.PeerID == r.local {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	old, exists := r.peers[state.PeerID]
	return !exists || old.Confidence != "direct" || state.Incarnation != old.Incarnation || state.Revision >= old.Revision
}

func (r *registry) observeHint(h control.PeerHint, source string, now time.Time) bool {
	if !validPeerID(h.PeerID) || h.PeerID == r.local || h.PeerID == source || !validAddresses(h.Addresses, h.PeerID) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old, exists := r.peers[h.PeerID]
	if exists && (old.Confidence == "direct" || old.Incarnation == h.Incarnation && old.Revision > h.Revision) {
		return false
	}
	if !exists && len(r.peers) >= maxRegistryPeers {
		return false
	}
	direct, relay := splitRelayAddresses(h.Addresses, h.PeerID)
	addresses := selectPeerAddressSubset(direct, 16)
	addressesChanged := !exists || !slices.Equal(old.Addresses, addresses)
	hints := mergeRelayAddressHints(old.RoutingAddressHints, old.Addresses, relay, h.PeerID, addressObservationTime(old), now)
	changed := !exists || old.Revision != h.Revision || old.Incarnation != h.Incarnation || old.Confidence != "indirect" || !slices.Equal(old.Addresses, addresses) || !slices.Equal(old.RoutingAddressHints, hints)
	addressesObservedAt := old.AddressesObservedAt
	if addressesObservedAt.IsZero() {
		addressesObservedAt = old.LastSeen
	}
	if addressesChanged {
		addressesObservedAt = now
	}
	if len(addresses) == 0 && len(old.Addresses) > 0 && len(direct) == 0 {
		addresses = slices.Clone(old.Addresses)
		addressesObservedAt = old.AddressesObservedAt
	}
	r.peers[h.PeerID] = PeerRecord{PeerID: h.PeerID, Addresses: addresses, AddressesObservedAt: addressesObservedAt, RoutingAddressHints: hints, LastSuccessfulAddresses: cloneSuccessfulAddresses(old.LastSuccessfulAddresses), Source: source, LastSeen: now, LastConnected: old.LastConnected, Revision: h.Revision, Incarnation: h.Incarnation, Confidence: "indirect"}
	return changed
}

// observeRoutingAddressHints stores routing results separately from state
// authenticated directly from the target. Identical observations do not
// refresh their age, so replaying a stale result cannot keep it fresh forever.
func (r *registry) observeRoutingAddressHints(id string, addresses []string, source string, now time.Time) bool {
	if !validPeerID(id) || id == r.local || !validRoutingHintSource(source) || len(addresses) == 0 {
		return false
	}
	validated := make([]string, 0, min(len(addresses), maxRoutingAddressHints))
	for _, address := range normalizeAddresses(addresses) {
		if len(validated) == maxRoutingAddressHints {
			break
		}
		if validAddresses([]string{address}, id) {
			validated = append(validated, address)
		}
	}
	if len(validated) == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	record, exists := r.peers[id]
	if !exists {
		if len(r.peers) >= maxRegistryPeers {
			return false
		}
		record = PeerRecord{PeerID: id, Source: source, Confidence: "indirect", LastSeen: now}
	}

	hints := make([]PeerAddressHint, 0, len(record.RoutingAddressHints)+len(validated))
	changed := false
	for _, hint := range record.RoutingAddressHints {
		if !validRoutingAddressHint(hint, id, now) {
			changed = true
			continue
		}
		hints = append(hints, hint)
	}
	seen := make(map[string]struct{}, len(hints)+len(validated))
	for _, hint := range hints {
		seen[hint.Address] = struct{}{}
	}
	for _, address := range validated {
		if _, duplicate := seen[address]; duplicate {
			continue
		}
		seen[address] = struct{}{}
		hints = append(hints, PeerAddressHint{Address: address, Source: source, Received: now, Expires: now.Add(routingAddressHintTTLForSource(source))})
		changed = true
	}
	if len(hints) > maxRoutingAddressHints {
		sort.Slice(hints, func(i, j int) bool {
			if !hints[i].Received.Equal(hints[j].Received) {
				return hints[i].Received.After(hints[j].Received)
			}
			return hints[i].Address < hints[j].Address
		})
		hints = hints[:maxRoutingAddressHints]
		changed = true
	}
	if !changed {
		return false
	}
	sort.Slice(hints, func(i, j int) bool {
		if !hints[i].Received.Equal(hints[j].Received) {
			return hints[i].Received.After(hints[j].Received)
		}
		return hints[i].Address < hints[j].Address
	})
	record.RoutingAddressHints = hints
	r.peers[id] = record
	return true
}

// observeAdvancedInviteHints stores signed invite endpoints with their
// original observation and expiry times. Re-importing an old invitation never
// refreshes a candidate's freshness.
func (r *registry) observeAdvancedInviteHints(id string, incoming []PeerAddressHint, now time.Time) bool {
	if !validPeerID(id) || id == r.local || len(incoming) == 0 || len(incoming) > maxRoutingAddressHints {
		return false
	}
	validated := make([]PeerAddressHint, 0, len(incoming))
	for _, hint := range incoming {
		if !strings.HasPrefix(hint.Source, "invite-v2/") || !validRoutingAddressHint(hint, id, now) {
			continue
		}
		validated = append(validated, hint)
	}
	if len(validated) == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	record, exists := r.peers[id]
	if !exists {
		if len(r.peers) >= maxRegistryPeers {
			return false
		}
		record = PeerRecord{PeerID: id, Source: "invite-v2", Confidence: "indirect", LastSeen: now}
	}
	hints := make([]PeerAddressHint, 0, len(record.RoutingAddressHints)+len(validated))
	byAddress := make(map[string]int, len(record.RoutingAddressHints)+len(validated))
	for _, hint := range record.RoutingAddressHints {
		if !validRoutingAddressHint(hint, id, now) {
			continue
		}
		byAddress[hint.Address] = len(hints)
		hints = append(hints, hint)
	}
	changed := false
	for _, hint := range validated {
		if index, ok := byAddress[hint.Address]; ok {
			old := hints[index]
			// A newer signed observation may replace a stale one; an old replay
			// cannot extend expiry or make a candidate appear newly observed.
			if !hint.Received.After(old.Received) || !hint.Expires.After(now) {
				continue
			}
			hints[index] = hint
			changed = true
			continue
		}
		byAddress[hint.Address] = len(hints)
		hints = append(hints, hint)
		changed = true
	}
	if !changed {
		return false
	}
	sort.Slice(hints, func(i, j int) bool {
		if !hints[i].Received.Equal(hints[j].Received) {
			return hints[i].Received.After(hints[j].Received)
		}
		return hints[i].Address < hints[j].Address
	})
	if len(hints) > maxRoutingAddressHints {
		hints = hints[:maxRoutingAddressHints]
	}
	record.RoutingAddressHints = hints
	if record.Source == "" || record.Confidence == "indirect" {
		record.Source = "invite-v2"
		record.Confidence = "indirect"
	}
	r.peers[id] = record
	return true
}

func validRoutingAddressHint(hint PeerAddressHint, expected string, now time.Time) bool {
	futureTolerance := time.Minute
	if strings.HasPrefix(hint.Source, "invite-v2/") {
		futureTolerance = 2 * time.Minute
	}
	return validRoutingHintSource(hint.Source) &&
		!hint.Received.IsZero() && !hint.Received.After(now.Add(futureTolerance)) &&
		hint.Expires.After(now) && !hint.Expires.After(hint.Received.Add(routingAddressHintTTLForSource(hint.Source))) &&
		validAddresses([]string{hint.Address}, expected)
}

func routingAddressHintTTLForSource(source string) time.Duration {
	switch source {
	case "libp2p-peerstore":
		return peerstoreAddressHintTTL
	case "control-relay":
		return relayAddressHintTTL
	default:
		if strings.HasPrefix(source, "invite-v2/") {
			return advancedInviteHintTTL
		}
		return routingAddressHintTTL
	}
}

func validRoutingHintSource(source string) bool {
	if source == "dht-peer-routing" || source == "dht-provider" || source == "libp2p-peerstore" || source == "control-relay" {
		return true
	}
	if !strings.HasPrefix(source, "invite-v2/") {
		return false
	}
	switch strings.TrimPrefix(source, "invite-v2/") {
	case "listener", "autonat", "identify", "peer-assisted", "distributed-stun", "external-stun", "port-mapping", "relay-reservation", "authenticated-history":
		return true
	default:
		return false
	}
}

func validRoutingAddressHints(hints []PeerAddressHint, expected string, now time.Time) []PeerAddressHint {
	if len(hints) > maxRoutingAddressHints {
		return nil
	}
	valid := make([]PeerAddressHint, 0, len(hints))
	for _, hint := range hints {
		if validRoutingAddressHint(hint, expected, now) {
			valid = append(valid, hint)
		}
	}
	sort.Slice(valid, func(i, j int) bool {
		if !valid[i].Received.Equal(valid[j].Received) {
			return valid[i].Received.After(valid[j].Received)
		}
		return valid[i].Address < valid[j].Address
	})
	return valid
}

func (r *registry) peerSnapshot() []PeerRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]PeerRecord, 0, len(r.peers))
	for _, record := range r.peers {
		record.Roles = append([]string(nil), record.Roles...)
		record.Capabilities = append([]string(nil), record.Capabilities...)
		record.ControlProtocols = append([]string(nil), record.ControlProtocols...)
		record.ProxyProtocols = append([]string(nil), record.ProxyProtocols...)
		record.Transports = append([]string(nil), record.Transports...)
		record.Addresses = append([]string(nil), record.Addresses...)
		record.RoutingAddressHints = append([]PeerAddressHint(nil), record.RoutingAddressHints...)
		record.LastSuccessfulAddresses = cloneSuccessfulAddresses(record.LastSuccessfulAddresses)
		record.ReportedReachability = cloneReachability(record.ReportedReachability)
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PeerID < out[j].PeerID })
	return out
}

func cloneReachability(value *control.ReachabilityState) *control.ReachabilityState {
	if value == nil {
		return nil
	}
	copy := *value
	copy.PublicAddresses = append([]string(nil), value.PublicAddresses...)
	return &copy
}

func (r *registry) neighborSnapshot() []NeighborRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]NeighborRecord, 0, len(r.neighbors))
	for _, record := range r.neighbors {
		record.LocalTransports = append([]string(nil), record.LocalTransports...)
		record.RemoteTransports = append([]string(nil), record.RemoteTransports...)
		record.VerifiedTransports = append([]string(nil), record.VerifiedTransports...)
		connections := make(map[string]int, len(record.Connections))
		for transport, count := range record.Connections {
			connections[transport] = count
		}
		record.Connections = connections
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PeerID < out[j].PeerID })
	return out
}

func (r *registry) setNeighbor(record NeighborRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.neighbors) >= maxRegistryPeers && r.neighbors[record.PeerID].PeerID == "" {
		return
	}
	r.neighbors[record.PeerID] = record
}

func (r *registry) removeNeighbor(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.neighbors, id)
	for key, route := range r.routes {
		if route.NextHop == id {
			route.Verified = false
			r.routes[key] = route
		}
	}
}

func (r *registry) updateRTT(id string, rtt time.Duration, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	neighbor, ok := r.neighbors[id]
	if !ok {
		return
	}
	neighbor.RTT, neighbor.LastChecked = rtt, now
	r.neighbors[id] = neighbor
}

func (r *registry) markConnected(id string, addresses []string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == r.local {
		return false
	}
	record, exists := r.peers[id]
	if !exists && len(r.peers) >= maxRegistryPeers {
		return false
	}
	if !exists {
		record = PeerRecord{PeerID: id, Source: "connection", Confidence: "indirect"}
	}
	if len(addresses) > 0 && validAddresses(addresses, id) {
		direct, relay := splitRelayAddresses(addresses, id)
		updated := selectPeerAddressSubset(direct, 16)
		if len(updated) > 0 && !slices.Equal(record.Addresses, updated) {
			record.Addresses = updated
			record.AddressesObservedAt = now
		}
		record.RoutingAddressHints = mergeRelayAddressHints(record.RoutingAddressHints, record.Addresses, relay, id, addressObservationTime(record), now)
	}
	var changed bool
	record.LastSuccessfulAddresses, changed = rememberSuccessfulAddresses(record.LastSuccessfulAddresses, addresses, id, now)
	record.LastSeen = now
	record.LastConnected = now
	r.peers[id] = record
	return changed
}

func cloneSuccessfulAddresses(addresses []SuccessfulPeerAddress) []SuccessfulPeerAddress {
	return append([]SuccessfulPeerAddress(nil), addresses...)
}

func rememberSuccessfulAddresses(previous []SuccessfulPeerAddress, rawAddresses []string, expected string, now time.Time) ([]SuccessfulPeerAddress, bool) {
	byAddress := make(map[string]time.Time, len(previous)+len(rawAddresses))
	for _, entry := range previous {
		if entry.Address == "" || entry.LastSuccessful.IsZero() || entry.LastSuccessful.After(now.Add(time.Minute)) || !validAddresses([]string{entry.Address}, expected) {
			continue
		}
		byAddress[entry.Address] = entry.LastSuccessful
	}
	changed := false
	for _, raw := range rawAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil || transportFor(address) == "libp2p-relay-v2" || transportFor(address) == "" || !validAddresses([]string{raw}, expected) {
			continue
		}
		if info, err := peer.AddrInfoFromP2pAddr(address); err == nil {
			if info.ID.String() != expected || len(info.Addrs) != 1 {
				continue
			}
			address = info.Addrs[0]
		}
		canonical := address.String()
		if _, exists := byAddress[canonical]; !exists {
			changed = true
		}
		byAddress[canonical] = now
	}
	result := make([]SuccessfulPeerAddress, 0, min(len(byAddress), maxSuccessfulAddresses))
	for address, lastSuccessful := range byAddress {
		result = append(result, SuccessfulPeerAddress{Address: address, LastSuccessful: lastSuccessful})
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].LastSuccessful.Equal(result[j].LastSuccessful) {
			return result[i].LastSuccessful.After(result[j].LastSuccessful)
		}
		return result[i].Address < result[j].Address
	})
	if len(result) > maxSuccessfulAddresses {
		result = result[:maxSuccessfulAddresses]
	}
	return result, changed
}

// splitRelayAddresses keeps circuit paths separate from listening endpoints.
func splitRelayAddresses(addresses []string, expected string) (direct, relay []string) {
	for _, raw := range addresses {
		if !validAddresses([]string{raw}, expected) {
			continue
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		if transportFor(address) == "libp2p-relay-v2" {
			relay = append(relay, address.String())
		} else {
			direct = append(direct, address.String())
		}
	}
	return normalizeAddresses(direct), normalizeAddresses(relay)
}

// mergeRelayAddressHints retains circuit paths as short-lived local dial hints.
// Reobserving an identical address does not extend its lifetime.
func mergeRelayAddressHints(previousHints []PeerAddressHint, previousAddresses, currentRelay []string, expected string, previousObservedAt, now time.Time) []PeerAddressHint {
	byAddress := make(map[string]PeerAddressHint, len(previousHints)+len(previousAddresses)+len(currentRelay))
	for _, hint := range previousHints {
		if validRoutingAddressHint(hint, expected, now) {
			byAddress[hint.Address] = hint
		}
	}
	add := func(raw string, received time.Time) {
		if received.IsZero() || received.After(now) || !validAddresses([]string{raw}, expected) {
			return
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil || transportFor(address) != "libp2p-relay-v2" {
			return
		}
		canonical := address.String()
		if _, exists := byAddress[canonical]; exists {
			return
		}
		byAddress[canonical] = PeerAddressHint{Address: canonical, Source: "control-relay", Received: received, Expires: received.Add(relayAddressHintTTL)}
	}
	for _, raw := range previousAddresses {
		add(raw, previousObservedAt)
	}
	for _, raw := range currentRelay {
		add(raw, now)
	}
	out := make([]PeerAddressHint, 0, len(byAddress))
	for _, hint := range byAddress {
		if validRoutingAddressHint(hint, expected, now) {
			out = append(out, hint)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Received.Equal(out[j].Received) {
			return out[i].Received.After(out[j].Received)
		}
		return out[i].Address < out[j].Address
	})
	return out[:min(len(out), maxRoutingAddressHints)]
}

// selectPeerAddressSubset chooses a deterministic, transport- and family-
// diverse bounded set. Public-looking addresses sort ahead only as dial hints;
// this does not establish or claim reachability.
func selectPeerAddressSubset(addresses []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	addresses = normalizeAddresses(addresses)
	if len(addresses) <= limit {
		return addresses
	}
	selected := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	add := func(raw string) {
		if len(selected) >= limit {
			return
		}
		if _, exists := seen[raw]; exists {
			return
		}
		seen[raw] = struct{}{}
		selected = append(selected, raw)
	}
	// Cover the most useful endpoint dimensions before filling the remainder.
	for _, scope := range []string{"public", "other"} {
		for _, path := range []string{"direct", "relay"} {
			for _, family := range []string{"ip4", "ip6"} {
				for _, transport := range []string{"tcp", "quic"} {
					for _, raw := range addresses {
						if addressSelectionKey(raw) == scope+"|"+path+"|"+family+"|"+transport {
							add(raw)
							break
						}
					}
				}
			}
		}
	}
	for _, raw := range addresses {
		add(raw)
	}
	return selected
}

func addressSelectionKey(raw string) string {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return ""
	}
	scope := "other"
	if manet.IsPublicAddr(address) {
		scope = "public"
	}
	path := "direct"
	if transportFor(address) == "libp2p-relay-v2" {
		path = "relay"
	}
	family := "ip6"
	if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		family = "ip4"
	}
	transport := "quic"
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		transport = "tcp"
	}
	return scope + "|" + path + "|" + family + "|" + transport
}

func normalizeAddresses(addresses []string) []string {
	result := slices.Clone(addresses)
	slices.Sort(result)
	return slices.Compact(result)
}

func (r *registry) setManualEntry(id string, addresses []string, now time.Time) bool {
	return r.setEntryPoint(id, addresses, "manual", now)
}

func (r *registry) addManualEntries(entries map[string][]string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	newPeers := 0
	for id, addresses := range entries {
		if id == r.local || !validPeerID(id) || !validAddresses(addresses, id) {
			return false
		}
		if _, exists := r.peers[id]; !exists {
			newPeers++
		}
	}
	if len(r.peers)+newPeers > maxRegistryPeers {
		return false
	}
	for id, addresses := range entries {
		record := r.peers[id]
		record.PeerID = id
		if record.Source == "" || record.Confidence == "historical" {
			record.Source = "configuration"
		}
		if record.Confidence == "" {
			record.Confidence = "indirect"
		}
		for _, address := range addresses {
			if !slices.Contains(record.Addresses, address) && len(record.Addresses) < 16 {
				record.Addresses = append(record.Addresses, address)
			}
		}
		record.Addresses = normalizeAddresses(record.Addresses)
		record.AddressesObservedAt = now
		record.LastSeen = now
		r.peers[id] = record
	}
	return true
}

func (r *registry) addConfiguredEntry(id string, addresses []string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == r.local || len(addresses) == 0 || !validAddresses(addresses, id) {
		return false
	}
	record, exists := r.peers[id]
	if !exists && len(r.peers) >= maxRegistryPeers {
		return false
	}
	if !exists {
		record = PeerRecord{PeerID: id, Source: "configuration", Confidence: "indirect"}
	} else if record.Confidence == "historical" || record.Source == "" {
		record.Source = "configuration"
	}
	for _, address := range addresses {
		if !slices.Contains(record.Addresses, address) && len(record.Addresses) < 16 {
			record.Addresses = append(record.Addresses, address)
		}
	}
	record.Addresses = normalizeAddresses(record.Addresses)
	record.AddressesObservedAt = now
	record.LastSeen = now
	r.peers[id] = record
	return true
}

func (r *registry) setEntryPoint(id string, addresses []string, source string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == r.local || !validAddresses(addresses, id) {
		return false
	}
	record, exists := r.peers[id]
	if !exists && len(r.peers) >= maxRegistryPeers {
		return false
	}
	record.PeerID = id
	newAddresses := normalizeAddresses(addresses)
	record.AddressesObservedAt = now
	record.Addresses = newAddresses
	record.Source = source
	record.LastSeen = now
	if record.Confidence == "" {
		record.Confidence = "indirect"
	}
	r.peers[id] = record
	return true
}

func routeKey(destination, nextHop, plane, transport string) string {
	return destination + "|" + nextHop + "|" + plane + "|" + transport
}

// acceptRoute validates a path vector from its authenticated immediate sender.
func (r *registry) acceptRoute(ad control.RouteAdvertisement, sender string, transport string, now time.Time) error {
	if !validPeerID(ad.Destination) || !validPeerID(sender) || ad.Advertiser != sender || ad.Destination == r.local {
		return errors.New("invalid route identity")
	}
	if ad.Plane != "control" && ad.Plane != "data" {
		return errors.New("invalid route plane")
	}
	if ad.Hops < 0 || ad.Hops > maxRouteHops || len(ad.Path) != ad.Hops+1 || len(ad.Path) == 0 || ad.Path[0] != sender || ad.Path[len(ad.Path)-1] != ad.Destination {
		return errors.New("invalid route path")
	}
	seen := map[string]bool{}
	for _, id := range ad.Path {
		if !validPeerID(id) || id == r.local || seen[id] {
			return errors.New("route loop")
		}
		seen[id] = true
	}
	if ad.Revision == 0 || ad.Expires.IsZero() || ad.Expires.After(now.Add(maxRouteLifetime)) || ad.Expires.Before(now) {
		return errors.New("invalid route lifetime or revision")
	}
	if ad.Cost == 0 || ad.Cost > 1_000_000 {
		return errors.New("invalid route cost")
	}
	if ad.State != "reachable" && ad.State != "withdrawn" {
		return errors.New("invalid route state")
	}
	key := routeKey(ad.Destination, sender, ad.Plane, transport)
	r.mu.Lock()
	defer r.mu.Unlock()
	if previous := r.seenRevision[key]; previous.expires.After(now) && ad.Revision <= previous.revision {
		return errors.New("stale route revision")
	}
	if len(r.seenRevision) >= maxRegistryRoutes {
		for oldKey, old := range r.seenRevision {
			if !old.expires.After(now) {
				delete(r.seenRevision, oldKey)
				delete(r.routes, oldKey)
			}
		}
		if len(r.seenRevision) >= maxRegistryRoutes && r.seenRevision[key].revision == 0 {
			return errors.New("route revision limit reached")
		}
	}
	if _, exists := r.routes[key]; !exists && len(r.routes) >= maxRegistryRoutes {
		return errors.New("route limit reached")
	}
	r.seenRevision[key] = routeVersion{revision: ad.Revision, expires: now.Add(maxRouteLifetime)}
	if ad.State == "withdrawn" {
		delete(r.routes, key)
		return nil
	}
	_, neighbor := r.neighbors[sender]
	// Transit requires both an explicit claim and a locally verified service grant.
	// The current runtime never grants TransitControl or TransitData.
	neighborRecord := r.neighbors[sender]
	verified := neighbor && transport != "" && (ad.Hops == 0 && ad.Plane == "control" || ad.Hops > 0 && ad.TransitAllowed && (ad.Plane == "control" && neighborRecord.TransitControl || ad.Plane == "data" && neighborRecord.TransitData))
	expires, ok := networkclock.AnchorExpiry(now, ad.Expires, maxRouteLifetime)
	if !ok {
		return errors.New("route expired before it could be installed")
	}
	r.routes[key] = RouteCandidate{Destination: ad.Destination, NextHop: sender, LocalTransport: transport, Plane: ad.Plane, Hops: ad.Hops + 1, Cost: ad.Cost + 1, Source: sender, Expires: expires, Verified: verified, Revision: ad.Revision, Path: append([]string(nil), ad.Path...)}
	return nil
}

func (r *registry) routeSnapshot(now time.Time) []RouteCandidate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteCandidate, 0, len(r.routes))
	for _, route := range r.routes {
		if route.Expires.After(now) {
			route.Path = append([]string(nil), route.Path...)
			out = append(out, route)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Destination == out[j].Destination {
			return out[i].Cost < out[j].Cost
		}
		return out[i].Destination < out[j].Destination
	})
	return out
}

func (r *registry) allRoutes() []RouteCandidate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteCandidate, 0, len(r.routes))
	for _, route := range r.routes {
		route.Path = append([]string(nil), route.Path...)
		out = append(out, route)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Destination != b.Destination {
			return a.Destination < b.Destination
		}
		if a.NextHop != b.NextHop {
			return a.NextHop < b.NextHop
		}
		if a.Plane != b.Plane {
			return a.Plane < b.Plane
		}
		return a.LocalTransport < b.LocalTransport
	})
	return out
}

func (r *registry) routePresence(destination, nextHop, plane, transport string, now time.Time) (bool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.routes[routeKey(destination, nextHop, plane, transport)]
	active := ok && entry.Expires.After(now)
	return active, active && entry.Verified
}

func (r *registry) verifiedRoutesVia(nextHop string, now time.Time) []RouteCandidate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var routes []RouteCandidate
	for _, route := range r.routes {
		if route.NextHop == nextHop && route.Verified && route.Expires.After(now) {
			routes = append(routes, route)
		}
	}
	return routes
}

func (r *registry) selectRoute(destination, plane string, transports TransportAvailability, now time.Time) (RouteCandidate, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var best RouteCandidate
	found := false
	for _, route := range r.routes {
		if route.Destination != destination || route.Plane != plane || !route.Verified || !route.Expires.After(now) {
			continue
		}
		neighbor, ok := r.neighbors[route.NextHop]
		if !ok || neighbor.Connections[route.LocalTransport] == 0 || !transports.Supports(route.LocalTransport) || !transports.CanReach(route.NextHop, route.LocalTransport) {
			continue
		}
		if route.Hops > 1 && !(plane == "control" && neighbor.TransitControl || plane == "data" && neighbor.TransitData) {
			continue
		}
		if !found || route.Cost < best.Cost || route.Cost == best.Cost && route.Hops < best.Hops {
			best, found = route, true
		}
	}
	best.Path = append([]string(nil), best.Path...)
	return best, found
}

type registryDisk struct {
	Schema             int              `json:"schema"`
	Peers              []PeerRecord     `json:"peers"`
	Routes             []RouteCandidate `json:"routes"`
	Revisions          []routeTombstone `json:"revisions,omitempty"`
	LocalRouteRevision uint64           `json:"local_route_revision,omitempty"`
}

type routeTombstone struct {
	Key      string    `json:"key"`
	Revision uint64    `json:"revision"`
	Expires  time.Time `json:"expires"`
}

func (r *registry) load(path string, now time.Time) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() > maxRegistryFile {
		return errors.New("registry file exceeds size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRegistryFile+1))
	if err != nil {
		return err
	}
	if len(data) > maxRegistryFile {
		return errors.New("registry file exceeds size limit")
	}
	var saved registryDisk
	if err := json.Unmarshal(data, &saved); err != nil {
		return fmt.Errorf("decode registry: %w", err)
	}
	if saved.Schema != 1 || len(saved.Peers) > maxRegistryPeers || len(saved.Routes) > maxRegistryRoutes || len(saved.Revisions) > maxRegistryRoutes {
		return errors.New("unsupported or oversized registry")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if saved.LocalRouteRevision > r.localRouteRevision {
		r.localRouteRevision = saved.LocalRouteRevision
	}
	for _, p := range saved.Peers {
		if p.PeerID == r.local || !validPeerID(p.PeerID) {
			continue
		}
		// Older registry schemas used LastSeen for both record metadata and
		// address freshness. Preserve that value as a conservative migration.
		if p.AddressesObservedAt.IsZero() {
			p.AddressesObservedAt = p.LastSeen
		}
		if p.LastSeen.After(now.Add(time.Minute)) {
			p.LastSeen = time.Time{}
		} else {
			p.LastSeen = anchorPersistedTimestamp(now, p.LastSeen)
		}
		if p.LastConnected.After(now.Add(time.Minute)) {
			p.LastConnected = time.Time{}
		} else {
			p.LastConnected = anchorPersistedTimestamp(now, p.LastConnected)
		}
		if p.AddressesObservedAt.After(now.Add(time.Minute)) {
			// Keep the peer history but reject addresses with a corrupt future
			// freshness timestamp.
			p.Addresses = nil
			p.AddressesObservedAt = time.Time{}
		} else {
			p.AddressesObservedAt = anchorPersistedTimestamp(now, p.AddressesObservedAt)
		}
		// Invalid/expired endpoint data must not erase the independently useful
		// Peer ID history. Retain only bounded, syntactically valid address hints.
		p.Addresses = validatedPeerAddresses(p.Addresses, p.PeerID)
		p.LastSuccessfulAddresses = validSuccessfulAddresses(p.LastSuccessfulAddresses, p.PeerID, now)
		for index := range p.LastSuccessfulAddresses {
			p.LastSuccessfulAddresses[index].LastSuccessful = anchorPersistedTimestamp(now, p.LastSuccessfulAddresses[index].LastSuccessful)
		}
		p.RoutingAddressHints = validRoutingAddressHints(p.RoutingAddressHints, p.PeerID, now)
		for index := range p.RoutingAddressHints {
			hint := &p.RoutingAddressHints[index]
			if expiry, ok := networkclock.AnchorExpiry(now, hint.Expires, routingAddressHintTTLForSource(hint.Source)); ok {
				hint.Expires = expiry
			}
		}
		p.Confidence = "historical"
		r.peers[p.PeerID] = p
	}
	for _, route := range saved.Routes {
		if !validPeerID(route.Destination) || !validPeerID(route.NextHop) || route.Hops < 1 || route.Hops > maxRouteHops+1 || len(route.Path) != route.Hops || route.Cost == 0 || route.Plane != "control" && route.Plane != "data" || route.Expires.Before(now) || route.Expires.After(now.Add(maxRouteLifetime)) {
			continue
		}
		route.Expires, _ = networkclock.AnchorExpiry(now, route.Expires, maxRouteLifetime)
		route.Verified = false
		key := routeKey(route.Destination, route.NextHop, route.Plane, route.LocalTransport)
		r.routes[key] = route
		r.seenRevision[key] = routeVersion{revision: route.Revision, expires: route.Expires}
	}
	for _, record := range saved.Revisions {
		if len(record.Key) == 0 || len(record.Key) > 256 || record.Revision == 0 || !record.Expires.After(now) || record.Expires.After(now.Add(maxRouteLifetime)) {
			continue
		}
		record.Expires, _ = networkclock.AnchorExpiry(now, record.Expires, maxRouteLifetime)
		if previous := r.seenRevision[record.Key]; record.Revision > previous.revision || record.Revision == previous.revision && record.Expires.After(previous.expires) {
			r.seenRevision[record.Key] = routeVersion{revision: record.Revision, expires: record.Expires}
		}
	}
	return nil
}

func anchorPersistedTimestamp(now, value time.Time) time.Time {
	if value.IsZero() {
		return value
	}
	if value.After(now) {
		// Small future tolerances are accepted for metadata validation, but must
		// not grant additional in-process freshness.
		return now
	}
	anchored, ok := networkclock.AnchorPast(now, value)
	if !ok {
		return value
	}
	return anchored
}

func (r *registry) save(path string, now time.Time) error {
	if path == "" {
		return nil
	}
	r.mu.RLock()
	saved := registryDisk{Schema: 1, LocalRouteRevision: r.localRouteRevision}
	for _, p := range r.peers {
		if validPeerID(p.PeerID) {
			p.LastSuccessfulAddresses = cloneSuccessfulAddresses(p.LastSuccessfulAddresses)
			p.RoutingAddressHints = validRoutingAddressHints(p.RoutingAddressHints, p.PeerID, now)
			saved.Peers = append(saved.Peers, p)
		}
	}
	for _, route := range r.routes {
		if route.Expires.After(now) {
			saved.Routes = append(saved.Routes, route)
		}
	}
	for key, version := range r.seenRevision {
		if version.expires.After(now) {
			saved.Revisions = append(saved.Revisions, routeTombstone{Key: key, Revision: version.revision, Expires: version.expires})
		}
	}
	r.mu.RUnlock()
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxRegistryFile {
		return errors.New("registry exceeds size limit")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".registry-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func validSuccessfulAddresses(addresses []SuccessfulPeerAddress, expected string, now time.Time) []SuccessfulPeerAddress {
	if len(addresses) > maxSuccessfulAddresses {
		addresses = addresses[:maxSuccessfulAddresses]
	}
	result := make([]SuccessfulPeerAddress, 0, len(addresses))
	for _, entry := range addresses {
		if entry.Address == "" || entry.LastSuccessful.IsZero() || entry.LastSuccessful.After(now.Add(time.Minute)) || entry.LastSuccessful.Before(now.Add(-peerLifetime)) || !validAddresses([]string{entry.Address}, expected) {
			continue
		}
		address, err := multiaddr.NewMultiaddr(entry.Address)
		if err != nil || transportFor(address) == "" || transportFor(address) == "libp2p-relay-v2" {
			continue
		}
		result = append(result, entry)
	}
	return result
}
