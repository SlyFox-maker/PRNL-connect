package node

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const syncInterval = 45 * time.Second
const tcpTransport = "libp2p-tcp"

func (n *Node) runAddressUpdates() {
	defer n.workers.Done()
	sub, err := n.host.EventBus().Subscribe(new(event.EvtLocalAddressesUpdated), eventbus.BufSize(32))
	if err != nil {
		n.emit(Event{Kind: "address-subscription-failed", Err: err})
		return
	}
	defer sub.Close()
	last := n.control.LocalState().ListenAddresses
	sort.Strings(last)
	for {
		select {
		case <-n.ctx.Done():
			return
		case _, ok := <-sub.Out():
			if !ok {
				return
			}
			current := n.control.LocalState().ListenAddresses
			sort.Strings(current)
			if slices.Equal(last, current) {
				continue
			}
			last = current
			select {
			case n.discoveryWake <- struct{}{}:
			default:
			}
			n.refreshCoordinationCandidates()
			n.wakeRecovery()
			revision := n.control.BumpRevision()
			n.emit(Event{Kind: "state-changed", PeerID: n.host.ID(), Revision: revision, Connections: n.ConnectionCount()})
			for _, id := range n.host.Network().Peers() {
				n.queueSync(id, true)
			}
		}
	}
}

type syncRequest struct {
	id     peer.ID
	notify bool
}

func transportFor(address multiaddr.Multiaddr) string {
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return "libp2p-relay-v2"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_WEBRTC_DIRECT); err == nil {
		return "libp2p-webrtc-direct"
	}
	if isSecureWebsocketAddress(address) {
		return "libp2p-wss"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		return tcpTransport
	}
	if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		return "libp2p-quic-v1"
	}
	return ""
}

func (n *Node) refreshNeighbor(id peer.ID) {
	connections := n.host.Network().ConnsToPeer(id)
	if len(connections) == 0 {
		n.registry.removeNeighbor(id.String())
		return
	}
	record := NeighborRecord{PeerID: id.String(), Plane: "control", Connections: map[string]int{}, LastChecked: time.Now(), ConnectionType: n.connectionType(id)}
	local, remote, verified := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, address := range n.host.Addrs() {
		if transport := transportFor(address); transport != "" {
			local[transport] = true
		}
	}
	if state, ok := n.control.RemoteState(id); ok {
		for _, transport := range state.Transports {
			remote[transport] = true
		}
		if state.Reachability != nil {
			record.ReportedReachability = state.Reachability.Global
		}
	}
	for _, conn := range connections {
		localTransport, remoteTransport := transportFor(conn.LocalMultiaddr()), transportFor(conn.RemoteMultiaddr())
		if localTransport == "" && remoteTransport == "" {
			localTransport = connectionTransport(conn)
			remoteTransport = localTransport
		} else if remoteTransport == "" {
			remoteTransport = localTransport
		} else if localTransport == "" {
			localTransport = remoteTransport
		}
		if localTransport == "libp2p-relay-v2" || remoteTransport == "libp2p-relay-v2" {
			localTransport, remoteTransport = "libp2p-relay-v2", "libp2p-relay-v2"
		}
		if localTransport != "" {
			local[localTransport] = true
		}
		if remoteTransport != "" {
			remote[remoteTransport] = true
		}
		if localTransport != "" && localTransport == remoteTransport {
			verified[localTransport] = true
			record.Connections[localTransport]++
		}
	}
	for id := range local {
		record.LocalTransports = append(record.LocalTransports, id)
	}
	for id := range remote {
		record.RemoteTransports = append(record.RemoteTransports, id)
	}
	for id := range verified {
		record.VerifiedTransports = append(record.VerifiedTransports, id)
	}
	sort.Strings(record.LocalTransports)
	sort.Strings(record.RemoteTransports)
	sort.Strings(record.VerifiedTransports)
	n.registry.setNeighbor(record)
}

func (n *Node) receivedState(id peer.ID, state control.State) {
	n.observeSTUNProvider(id, state)
	known := false
	for _, record := range n.registry.peerSnapshot() {
		if record.PeerID == id.String() {
			known = true
			break
		}
	}
	if n.registry.observeState(state, id.String(), time.Now()) {
		for _, raw := range state.ListenAddresses {
			addr, err := multiaddr.NewMultiaddr(raw)
			if err != nil {
				continue
			}
			info, err := peer.AddrInfoFromP2pAddr(addr)
			if err == nil && info.ID == id {
				n.host.Peerstore().AddAddrs(id, info.Addrs, peerstore.TempAddrTTL)
			}
		}
		kind := "peer-state-received"
		if known {
			kind = "peer-state-changed"
		}
		n.emit(Event{Kind: kind, PeerID: id, Revision: state.Revision, Connections: n.ConnectionCount()})
		n.requestRegistrySave()
		n.wakeRecovery()
		n.syncOtherNeighbors(id)
	}
	n.refreshNeighbor(id)
	n.refreshSTUNPolicy()
	n.queueClockObservation(id)
}

func (n *Node) provideExchange() ([]control.PeerHint, []control.RouteAdvertisement) {
	peers := make([]control.PeerHint, 0, 8)
	records := n.registry.peerSnapshot()
	sort.Slice(records, func(i, j int) bool {
		if !records[i].LastConnected.Equal(records[j].LastConnected) {
			return records[i].LastConnected.After(records[j].LastConnected)
		}
		if !records[i].LastSeen.Equal(records[j].LastSeen) {
			return records[i].LastSeen.After(records[j].LastSeen)
		}
		return records[i].PeerID < records[j].PeerID
	})
	now := time.Now()
	for _, record := range records {
		if len(peers) == 8 {
			break
		}
		if record.Confidence != "direct" || now.Sub(record.LastSeen) > 10*time.Minute {
			continue
		}
		addresses := shareablePeerAddresses(record, now, n.relayDiagnostic)
		if len(addresses) == 0 {
			continue
		}
		peers = append(peers, control.PeerHint{PeerID: record.PeerID, Addresses: addresses, Revision: record.Revision, Incarnation: record.Incarnation})
	}
	id := n.PeerID()
	// Only self is advertised. There is no transit forwarding service yet.
	routes := []control.RouteAdvertisement{{Destination: id, Advertiser: id, Path: []string{id}, Hops: 0, Cost: 1, Plane: "control", Revision: n.registry.nextLocalRouteRevision(now), Expires: now.Add(2 * time.Minute), State: "reachable", TransitAllowed: false}}
	n.requestRegistrySave()
	return peers, routes
}

func shareablePeerAddresses(record PeerRecord, now time.Time, allowDiagnosticLoopback bool) []string {
	var successful []string
	entries := slices.Clone(record.LastSuccessfulAddresses)
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].LastSuccessful.Equal(entries[j].LastSuccessful) {
			return entries[i].LastSuccessful.After(entries[j].LastSuccessful)
		}
		return entries[i].Address < entries[j].Address
	})
	for _, entry := range entries {
		age := now.Sub(entry.LastSuccessful)
		if entry.Address == "" || entry.LastSuccessful.IsZero() || age < 0 || age > successfulAddressLifetime {
			continue
		}
		address, err := multiaddr.NewMultiaddr(entry.Address)
		if err != nil || transportFor(address) == "" || transportFor(address) == "libp2p-relay-v2" || !netpolicy.IsPublicMultiaddr(address) {
			continue
		}
		successful = append(successful, address.String())
	}
	declared := shareableHintAddressesWithPolicy(record.Addresses, allowDiagnosticLoopback)
	result := make([]string, 0, 2)
	for _, address := range append(successful, declared...) {
		if slices.Contains(result, address) {
			continue
		}
		result = append(result, address)
		if len(result) == 2 {
			break
		}
	}
	return result
}

// shareableHintAddresses prioritizes public relay paths and excludes
// loopback listeners from ordinary peer gossip.
func shareableHintAddresses(addresses []string) []string {
	return shareableHintAddressesWithPolicy(addresses, false)
}

func shareableHintAddressesWithPolicy(addresses []string, allowDiagnosticLoopback bool) []string {
	var direct, relayed []string
	for _, raw := range addresses {
		addr, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		if transportFor(addr) == "libp2p-relay-v2" {
			if netpolicy.IsPublicMultiaddr(addr) {
				relayed = append(relayed, raw)
			}
		} else {
			if ip, ok := multiaddrIP(addr); ok {
				if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsLoopback() && !allowDiagnosticLoopback {
					continue
				}
				if !netpolicy.IsPublicMultiaddr(addr) && !(allowDiagnosticLoopback && ip.IsLoopback()) {
					continue
				}
			} else if !netpolicy.IsPublicMultiaddr(addr) {
				continue
			}
			direct = append(direct, raw)
		}
	}
	slices.Sort(direct)
	slices.Sort(relayed)
	result := make([]string, 0, 2)
	if len(direct) > 0 {
		result = append(result, direct[0])
	}
	result = append(result, relayed...)
	if len(direct) > 1 && len(relayed) == 0 {
		result = append(result, direct[1])
	}
	if len(result) > 2 {
		result = result[:2]
	}
	return result
}

func (n *Node) receivedExchange(sender peer.ID, peers []control.PeerHint, routes []control.RouteAdvertisement) {
	now := time.Now()
	for _, hint := range peers {
		if n.registry.observeHint(hint, sender.String(), now) {
			if id, err := peer.Decode(hint.PeerID); err == nil {
				addresses := make([]multiaddr.Multiaddr, 0, len(hint.Addresses))
				for _, raw := range hint.Addresses {
					address, err := multiaddr.NewMultiaddr(raw)
					if err != nil {
						continue
					}
					if embedded, err := peer.AddrInfoFromP2pAddr(address); err == nil {
						if embedded.ID != id || len(embedded.Addrs) != 1 {
							continue
						}
						addresses = append(addresses, embedded.Addrs[0])
					} else {
						addresses = append(addresses, address)
					}
				}
				n.host.Peerstore().AddAddrs(id, addresses, peerstore.TempAddrTTL)
				n.requestRegistrySave()
				n.emit(Event{Kind: "peer-indirect", PeerID: id, NextHop: sender, Connections: n.ConnectionCount()})
			}
			n.wakeRecovery()
		}
	}
	n.refreshNeighbor(sender)
	transports := []string{""}
	for _, neighbor := range n.registry.neighborSnapshot() {
		if neighbor.PeerID == sender.String() && len(neighbor.VerifiedTransports) > 0 {
			transports = neighbor.VerifiedTransports
			break
		}
	}
	for _, ad := range routes {
		for _, transport := range transports {
			previous, verified := n.registry.routePresence(ad.Destination, sender.String(), ad.Plane, transport, now)
			if err := n.registry.acceptRoute(ad, sender.String(), transport, now); err != nil {
				continue
			}
			_, nowVerified := n.registry.routePresence(ad.Destination, sender.String(), ad.Plane, transport, now)
			if ((!previous || !verified && nowVerified) && ad.State != "withdrawn") || (previous && ad.State == "withdrawn") {
				if id, err := peer.Decode(ad.Destination); err == nil {
					kind := "route-added"
					if ad.State == "withdrawn" {
						kind = "route-withdrawn"
					}
					n.emit(Event{Kind: kind, PeerID: id, NextHop: sender, Revision: ad.Revision, Connections: n.ConnectionCount()})
				}
			}
		}
	}
}

func (n *Node) syncOtherNeighbors(except peer.ID) {
	ids := n.host.Network().Peers()
	slices.SortFunc(ids, func(a, b peer.ID) int { return strings.Compare(a.String(), b.String()) })
	queued := 0
	for _, id := range ids {
		if id == except {
			continue
		}
		n.queueSync(id, false)
		queued++
		if queued == 8 {
			return
		}
	}
}

func (n *Node) routeSummaries(neighbors []NeighborRecord, now time.Time) []RouteSummary {
	connected := make(map[string]NeighborRecord, len(neighbors))
	for _, neighbor := range neighbors {
		connected[neighbor.PeerID] = neighbor
	}
	routes := n.registry.allRoutes()
	out := make([]RouteSummary, 0, len(routes))
	for _, route := range routes {
		status := "candidate"
		neighbor, ok := connected[route.NextHop]
		switch {
		case !route.Expires.After(now):
			status = "stale"
		case !ok || neighbor.Connections[route.LocalTransport] == 0:
			status = "unavailable"
		case route.Verified && route.Hops == 1:
			if route.LocalTransport == "libp2p-relay-v2" {
				status = "relayed"
			} else {
				status = "direct"
			}
		}
		out = append(out, RouteSummary{Route: route, Status: status})
	}
	return out
}

func (n *Node) queueSync(id peer.ID, notify bool) {
	request := syncRequest{id: id, notify: notify}
	requestKind := "state-exchange"
	if notify {
		requestKind = "state-notification"
	}
	select {
	case n.syncQueue <- request:
		n.recordControlStateLifecycle(id, "control-sync-queued", "queued", requestKind, false, false)
	default:
		n.recordControlStateLifecycle(id, "control-sync-queued", "dropped", "queue-full", false, false)
	}
}

func (n *Node) runSync() {
	defer n.workers.Done()
	ticker := time.NewTicker(syncInterval)
	defer ticker.Stop()
	cursor := 0
	for {
		select {
		case <-n.ctx.Done():
			return
		case request := <-n.syncQueue:
			if !n.Connected(request.id) {
				n.recordControlStateLifecycle(request.id, "control-sync-skipped", "skipped", "not-connected", false, false)
				continue
			}
			requestKind := "state-exchange"
			if request.notify {
				requestKind = "state-notification"
			}
			n.recordControlStateLifecycle(request.id, "control-sync-started", "started", requestKind, false, false)
			ctx, cancel := context.WithTimeout(n.ctx, operationTimeout)
			if request.notify {
				err := n.control.Notify(ctx, request.id)
				outcome, reason := "succeeded", "acknowledged"
				if err != nil {
					outcome, reason = "failed", inspectorReason(err)
				}
				n.recordControlStateLifecycle(request.id, "control-state-notify", outcome, reason, false, false)
			} else {
				state, fetchErr := n.control.Fetch(ctx, request.id)
				cached, cacheKnown := n.control.RemoteState(request.id)
				cacheValidated := cacheKnown && cached.PeerID == request.id.String() && cached.Revision > 0
				cacheMatches := cacheValidated && cached.Revision == state.Revision && cached.Incarnation == state.Incarnation && fetchErr == nil
				fetchOutcome, fetchReason := "succeeded", "validated-state"
				if fetchErr != nil {
					fetchOutcome, fetchReason = "failed", inspectorReason(fetchErr)
				} else if !cacheMatches {
					fetchOutcome, fetchReason = "not-retained", "control-cache-mismatch"
				}
				n.recordControlStateLifecycle(request.id, "control-state-fetch", fetchOutcome, fetchReason, cacheKnown, cacheValidated)
				if fetchErr == nil {
					record, found := n.registry.peerRecord(request.id.String())
					registryMatches := found && record.Confidence == "direct" && record.Revision == state.Revision &&
						record.Incarnation == state.Incarnation && len(record.Roles) > 0
					registryOutcome, registryReason := "reflected", "direct-state-current"
					if !registryMatches {
						registryOutcome, registryReason = "not-reflected", "registry-state-mismatch"
					}
					n.recordControlStateLifecycle(request.id, "control-state-registry", registryOutcome, registryReason, true, cacheMatches)
				}
				syncErr := n.control.Sync(ctx, request.id)
				syncOutcome, syncReason := "succeeded", "exchange-complete"
				if syncErr != nil {
					syncOutcome, syncReason = "failed", inspectorReason(syncErr)
				}
				n.recordControlStateLifecycle(request.id, "control-state-sync", syncOutcome, syncReason, cacheKnown, cacheValidated)
			}
			cancel()
		case <-ticker.C:
			ids := n.host.Network().Peers()
			if len(ids) == 0 {
				continue
			}
			for i := 0; i < len(ids) && i < 8; i++ {
				n.queueSync(ids[(cursor+i)%len(ids)], false)
			}
			cursor = (cursor + 8) % len(ids)
		}
	}
}

type liveTransports struct{ n *Node }

func (t liveTransports) Supports(name string) bool {
	return name == tcpTransport || name == "libp2p-wss" || name == "libp2p-quic-v1" || name == "libp2p-webrtc-direct"
}
func (t liveTransports) CanReach(id, name string) bool {
	peerID, err := peer.Decode(id)
	if err != nil {
		return false
	}
	for _, conn := range t.n.host.Network().ConnsToPeer(peerID) {
		if connectionTransport(conn) == name {
			return true
		}
	}
	return false
}

// RegistryPeers returns local authenticated, indirect, and historical records.
func (n *Node) RegistryPeers() []PeerRecord { return n.registry.peerSnapshot() }

// Neighbors returns current direct connections, separate from peer knowledge.
func (n *Node) Neighbors() []NeighborRecord { return n.registry.neighborSnapshot() }

// RouteCandidates returns non-expired claims, including unverified alternatives.
func (n *Node) RouteCandidates() []RouteCandidate { return n.registry.routeSnapshot(time.Now()) }

// SelectRoute chooses a verified next hop; it never forwards traffic.
func (n *Node) SelectRoute(destination, plane string) (RouteCandidate, bool) {
	return n.registry.selectRoute(destination, plane, liveTransports{n}, time.Now())
}
