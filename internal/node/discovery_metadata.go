package node

import (
	"math"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	discoveryMetadataCapacity              = 256
	discoveryMetadataTTL                   = 10 * time.Minute
	discoveryMetadataAddressesPerPeer      = recoveryMaxAddressesPerPeer
	discoveryMetadataInputAddressesPerPeer = 64
)

// discoveredPeerMetadata is temporary process-local DHT knowledge. elapsed is
// monotonic and must never be persisted or exposed outside local diagnostics.
type discoveredPeerMetadata struct {
	observedAt      time.Time
	observedElapsed time.Duration
	addresses       []ma.Multiaddr
}

// DiscoveryMetadataSnapshot exposes bounded aggregate diagnostics, not peer
// addresses or discovery history.
type DiscoveryMetadataSnapshot struct {
	TemporaryPeers int           `json:"temporary_peers"`
	Capacity       int           `json:"capacity"`
	Retention      time.Duration `json:"retention"`
	Admitted       uint64        `json:"admitted"`
	Expired        uint64        `json:"expired"`
	Evicted        uint64        `json:"evicted"`
	Rejected       uint64        `json:"rejected"`
}

type discoveredPeerMetadataEntry struct {
	id       peer.ID
	metadata discoveredPeerMetadata
}

type discoveryMetadataCounters struct {
	admitted uint64
	expired  uint64
	evicted  uint64
	rejected uint64
}

func (n *Node) discoveryClockPoint() (time.Time, time.Duration) {
	if n != nil && n.clock != nil {
		point := n.clock.Point()
		return point.Wall, point.Elapsed
	}
	return time.Now(), time.Since(monotonicFallbackOrigin)
}

func (n *Node) noteDiscoveryMetadata(id peer.ID, addresses []ma.Multiaddr) (discoveredPeerMetadata, bool, bool) {
	wall, elapsed := n.discoveryClockPoint()
	if id == "" {
		n.discoveredMu.Lock()
		n.discoveredStats.rejected = incrementDiscoveryCounter(n.discoveredStats.rejected)
		n.discoveredMu.Unlock()
		return discoveredPeerMetadata{}, false, false
	}
	if _, err := peer.Decode(id.String()); err != nil {
		n.discoveredMu.Lock()
		n.discoveredStats.rejected = incrementDiscoveryCounter(n.discoveredStats.rejected)
		n.discoveredMu.Unlock()
		return discoveredPeerMetadata{}, false, false
	}
	clean, rejected := validatedDiscoveryAddresses(id, addresses)
	n.discoveredMu.Lock()
	defer n.discoveredMu.Unlock()
	n.discoveredStats.rejected = addDiscoveryCounter(n.discoveredStats.rejected, rejected)
	if n.discovered == nil {
		n.discovered = make(map[peer.ID]discoveredPeerMetadata)
	}
	n.pruneDiscoveryMetadataLocked(elapsed)
	previous, exists := n.discovered[id]
	if !exists && len(n.discovered) >= discoveryMetadataCapacity {
		n.evictOldestDiscoveryMetadataLocked()
	}
	changed := !exists || !equalMultiaddrs(previous.addresses, clean)
	if !exists {
		n.discoveredStats.admitted = incrementDiscoveryCounter(n.discoveredStats.admitted)
	}
	n.discovered[id] = discoveredPeerMetadata{
		observedAt:      wall,
		observedElapsed: elapsed,
		addresses:       clean,
	}
	return n.discovered[id], !exists, changed
}

func validatedDiscoveryAddresses(id peer.ID, addresses []ma.Multiaddr) ([]ma.Multiaddr, uint64) {
	if _, err := peer.Decode(id.String()); err != nil {
		return nil, 1
	}
	valid := make([]ma.Multiaddr, 0, min(len(addresses), discoveryMetadataInputAddressesPerPeer))
	rejected := uint64(0)
	for index, address := range addresses {
		if index >= discoveryMetadataInputAddressesPerPeer {
			rejected += uint64(len(addresses) - index)
			break
		}
		if address == nil {
			rejected++
			continue
		}
		base, embeddedID := peer.SplitAddr(address)
		if base == nil {
			base = address
		}
		if embeddedID != "" && embeddedID != id {
			rejected++
			continue
		}
		if !validAddresses([]string{base.String()}, id.String()) || !hasSupportedDialTransport(base) {
			rejected++
			continue
		}
		valid = append(valid, base)
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].String() < valid[j].String() })
	unique := valid[:0]
	last := ""
	for _, address := range valid {
		if value := address.String(); value != last {
			unique = append(unique, address)
			last = value
		}
	}
	if len(unique) > discoveryMetadataAddressesPerPeer {
		rejected += uint64(len(unique) - discoveryMetadataAddressesPerPeer)
		unique = unique[:discoveryMetadataAddressesPerPeer]
	}
	return slicesCloneMultiaddrs(unique), rejected
}

func slicesCloneMultiaddrs(addresses []ma.Multiaddr) []ma.Multiaddr {
	return append([]ma.Multiaddr(nil), addresses...)
}

func equalMultiaddrs(left, right []ma.Multiaddr) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] == nil || right[i] == nil {
			if (left[i] == nil) != (right[i] == nil) {
				return false
			}
			continue
		}
		if !left[i].Equal(right[i]) {
			return false
		}
	}
	return true
}

func (n *Node) pruneDiscoveryMetadataLocked(nowElapsed time.Duration) {
	for id, metadata := range n.discovered {
		age := nowElapsed - metadata.observedElapsed
		if age < 0 || age >= discoveryMetadataTTL {
			delete(n.discovered, id)
			n.discoveredStats.expired = incrementDiscoveryCounter(n.discoveredStats.expired)
		}
	}
}

func (n *Node) evictOldestDiscoveryMetadataLocked() {
	var oldestID peer.ID
	var oldest discoveredPeerMetadata
	first := true
	for id, metadata := range n.discovered {
		if first || metadata.observedElapsed < oldest.observedElapsed ||
			(metadata.observedElapsed == oldest.observedElapsed && id.String() < oldestID.String()) {
			oldestID, oldest, first = id, metadata, false
		}
	}
	if !first {
		delete(n.discovered, oldestID)
		n.discoveredStats.evicted = incrementDiscoveryCounter(n.discoveredStats.evicted)
	}
}

func (n *Node) discoveryMetadataSnapshot() ([]discoveredPeerMetadataEntry, DiscoveryMetadataSnapshot) {
	_, elapsed := n.discoveryClockPoint()
	n.discoveredMu.Lock()
	defer n.discoveredMu.Unlock()
	n.pruneDiscoveryMetadataLocked(elapsed)
	entries := make([]discoveredPeerMetadataEntry, 0, len(n.discovered))
	for id, metadata := range n.discovered {
		metadata.addresses = slicesCloneMultiaddrs(metadata.addresses)
		entries = append(entries, discoveredPeerMetadataEntry{id: id, metadata: metadata})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].id.String() < entries[j].id.String() })
	return entries, DiscoveryMetadataSnapshot{
		TemporaryPeers: len(n.discovered), Capacity: discoveryMetadataCapacity, Retention: discoveryMetadataTTL,
		Admitted: n.discoveredStats.admitted, Expired: n.discoveredStats.expired,
		Evicted: n.discoveredStats.evicted, Rejected: n.discoveredStats.rejected,
	}
}

func (n *Node) pruneDiscoveryMetadata() {
	_, elapsed := n.discoveryClockPoint()
	n.discoveredMu.Lock()
	n.pruneDiscoveryMetadataLocked(elapsed)
	n.discoveredMu.Unlock()
}

func (n *Node) currentDiscoveryAddresses(id peer.ID, now time.Time) []ma.Multiaddr {
	metadata, ok := n.currentDiscoveredMetadata(id)
	if !ok {
		return nil
	}
	return n.discoveryRecoveryAddresses(discoveredPeerMetadataEntry{id: id, metadata: metadata}, now)
}

func (n *Node) currentDiscoveredAddresses(id peer.ID) []ma.Multiaddr {
	metadata, ok := n.currentDiscoveredMetadata(id)
	if !ok {
		return nil
	}
	return slicesCloneMultiaddrs(metadata.addresses)
}

func (n *Node) currentDiscoveredMetadata(id peer.ID) (discoveredPeerMetadata, bool) {
	_, elapsed := n.discoveryClockPoint()
	n.discoveredMu.Lock()
	n.pruneDiscoveryMetadataLocked(elapsed)
	metadata, ok := n.discovered[id]
	metadata.addresses = slicesCloneMultiaddrs(metadata.addresses)
	n.discoveredMu.Unlock()
	return metadata, ok
}

func incrementDiscoveryCounter(value uint64) uint64 {
	if value == math.MaxUint64 {
		return value
	}
	return value + 1
}

func addDiscoveryCounter(value, amount uint64) uint64 {
	if math.MaxUint64-value < amount {
		return math.MaxUint64
	}
	return value + amount
}

func (n *Node) discoveryRecoveryAddresses(entry discoveredPeerMetadataEntry, now time.Time) []ma.Multiaddr {
	record := PeerRecord{PeerID: entry.id.String(), Source: "dht", Confidence: "indirect", LastSeen: entry.metadata.observedAt}
	diagnostic := false
	var prefixes []interfacePrefix
	if n.recoveryPolicy != nil {
		n.recoveryPolicy.mu.RLock()
		diagnostic = n.recoveryPolicy.diagnostic
		n.recoveryPolicy.mu.RUnlock()
		prefixes = n.recoveryPolicy.localPrefixes(now)
	}
	addresses := make([]ma.Multiaddr, 0, len(entry.metadata.addresses))
	for _, address := range entry.metadata.addresses {
		if recoveryAddressAllowed(record, address, now, diagnostic, prefixes) {
			addresses = append(addresses, address)
		}
	}
	return addresses
}
