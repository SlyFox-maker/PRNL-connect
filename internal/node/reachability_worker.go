package node

import (
	"context"
	"fmt"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/networkclock"
)

type libp2pReachabilityProvider interface {
	Reachability() network.Reachability
	ConfirmedAddrs() (reachable, unreachable, unknown []multiaddr.Multiaddr)
}

func refreshReachabilityFromLibp2p(manager *reachabilityManager, provider libp2pReachabilityProvider, now time.Time) bool {
	if manager == nil || provider == nil || !manager.hasEvidenceForCurrentNetwork() {
		return false
	}
	manager.updateGlobal(provider.Reachability(), now)
	reachable, unreachable, unknown := provider.ConfirmedAddrs()
	manager.updateConfirmed(reachable, unreachable, unknown, now)
	return true
}

// runReachability consumes libp2p AutoNAT results; it performs no custom probes.
func (n *Node) runReachability(sub event.Subscription) {
	defer n.workers.Done()
	defer sub.Close()
	reachabilityTicker := time.NewTicker(5 * time.Minute)
	defer reachabilityTicker.Stop()
	networkTicker := time.NewTicker(networkChangePollInterval)
	defer networkTicker.Stop()
	n.pollNetworkChange()
	for {
		select {
		case <-n.ctx.Done():
			return
		case incoming, ok := <-sub.Out():
			if !ok {
				return
			}
			changed := false
			autoNATResult := false
			switch value := incoming.(type) {
			case event.EvtLocalReachabilityChanged:
				autoNATResult = true
				changed = n.reachability.updateGlobal(value.Reachability, time.Now())
			case event.EvtHostReachableAddrsChanged:
				autoNATResult = true
				changed = n.reachability.updateConfirmed(value.Reachable, value.Unreachable, value.Unknown, time.Now())
			case event.EvtLocalAddressesUpdated:
				n.reachability.setListening(n.host.Addrs())
			case event.EvtPeerIdentificationCompleted:
				if value.Conn != nil && value.Peer == value.Conn.RemotePeer() {
					transport := transportFor(value.Conn.LocalMultiaddr())
					socketID, generation := n.identifySocket(value.Conn.LocalMultiaddr())
					if transport == "libp2p-tcp" {
						socketID, generation = n.identifyTCPSocket(value.Conn.LocalMultiaddr())
					}
					now := time.Now()
					direction := "unknown"
					if value.Conn.Stat().Direction == network.DirInbound {
						direction = "inbound"
					} else if value.Conn.Stat().Direction == network.DirOutbound {
						direction = "outbound"
					}
					destination := value.Conn.RemoteMultiaddr().String()
					changed = n.reachability.observeOnSocketWithEvidence(value.ObservedAddr, value.Peer, transport, socketID, generation, "identify", destination, direction, now)
					if n.natProfiler != nil && transport != "libp2p-relay-v2" {
						n.natProfiler.recordMappingWithLocalPort("identify", value.ObservedAddr.String(), destination, transport, socketID, generation,
							n.reachability.snapshot(now).NetworkGeneration, natLocalPortFromMultiaddr(value.Conn.LocalMultiaddr(), transport), now)
					}
					if !changed {
						// A duplicate observation refreshes its age without emitting a
						// duplicate event; refresh candidate expiry from that timestamp.
						n.refreshCoordinationCandidates()
					}
				}
				if changed {
					n.emit(Event{Kind: "external-address-observed", PeerID: value.Peer, Connections: n.ConnectionCount(), ConnectionDetail: "Identify observation · unverified"})
				}
			}
			if autoNATResult {
				n.updateReachabilityReassessment()
			}
			if changed {
				n.publishReachability()
				if autoNATResult {
					select {
					case n.relayPolicyWake <- struct{}{}:
					default:
					}
				}
			}
		case <-reachabilityTicker.C:
			if provider, ok := n.host.(libp2pReachabilityProvider); ok {
				refreshReachabilityFromLibp2p(n.reachability, provider, time.Now())
			}
			n.publishReachability()
		case <-networkTicker.C:
			n.sampleClock()
			n.pollNetworkChange()
		}
	}
}

func (n *Node) sampleClock() {
	if n.clock == nil {
		return
	}
	generation := n.currentNetworkGeneration(time.Now())
	before := n.clock.SnapshotForGeneration(generation)
	jump, detected := n.clock.Sample()
	if !detected {
		return
	}
	n.emit(Event{
		At:               jump.At,
		Kind:             "clock-discontinuity-detected",
		ConnectionDetail: fmt.Sprintf("wall clock differed from monotonic elapsed time by %s; manual change versus suspend/resume is unknown", jump.Delta),
	})
	n.emitClockPeerStateChange(before, n.clock.SnapshotForGeneration(generation))
}

func (n *Node) pollNetworkChange() {
	if n.networkMonitor == nil {
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, 2*time.Second)
	change, err := n.networkMonitor.Poll(ctx, time.Now())
	cancel()
	if err != nil || change == nil {
		return
	}
	if n.recoveryPolicy != nil {
		n.recoveryPolicy.invalidateInterfaceCache()
	}
	previousGeneration := n.reachability.snapshot(time.Now()).NetworkGeneration
	var clockBefore networkclock.Snapshot
	if n.clock != nil {
		clockBefore = n.clock.SnapshotForGeneration(previousGeneration)
	}
	n.reachability.setNetworkGeneration(change.status.Generation)
	if n.stun != nil {
		n.stun.SetNetworkGeneration(change.status.Generation)
	}
	n.labTrace.networkGeneration(change.status.Generation, n.currentSocketGenerations(), change.status.ChangeReason)
	if n.clock != nil {
		n.emitClockPeerStateChange(clockBefore, n.clock.SnapshotForGeneration(change.status.Generation))
	}
	if n.externalSTUN != nil {
		n.externalSTUN.invalidateNetwork()
	}
	if change.initial {
		n.refreshCoordinationCandidates()
		n.markInitialNetworkBaselineReady()
		return
	}
	n.invalidateInteractiveSessions(change.status.Generation)
	if n.portMapping != nil {
		n.portMapping.Refresh(change.status.Generation)
	}
	n.reachability.setListening(n.host.Addrs())
	n.publishReachability()
	n.wakeRecoveryAfterNetworkChange(time.Now())
	n.networkMonitor.SetRecoveryNotified(time.Now())
	for _, id := range n.host.Network().Peers() {
		if state, ok := n.control.RemoteState(id); ok {
			n.observeSTUNProvider(id, state)
			n.queueClockObservation(id)
		}
		n.queueSync(id, true)
	}
	select {
	case n.relayPolicyWake <- struct{}{}:
	default:
	}
	n.emit(Event{
		Kind:                   "network-changed",
		PeerID:                 n.host.ID(),
		Connections:            n.ConnectionCount(),
		NetworkState:           change.status.State,
		NetworkGeneration:      change.status.Generation,
		NetworkChangeReason:    change.status.ChangeReason,
		NetworkChangeConfirmed: change.status.ChangeConfirmed,
	})
}

func (n *Node) updateReachabilityReassessment() {
	if n.networkMonitor == nil {
		return
	}
	snapshot := n.reachability.snapshot(time.Now())
	status := "pending fresh libp2p AutoNAT evidence"
	if snapshot.Current && snapshot.NetworkGeneration == n.networkMonitor.Snapshot().Generation {
		status = "fresh libp2p AutoNAT evidence received"
	}
	n.networkMonitor.SetReachabilityReassessment(status)
}

func (n *Node) publishReachability() {
	snapshot := n.reachability.snapshot(time.Now())
	public := make([]string, 0, min(len(snapshot.PublicAddresses), 16))
	for _, raw := range snapshot.PublicAddresses {
		if len(public) == 16 {
			break
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		public = append(public, address.Encapsulate(mustPeerID(n.PeerID())).String())
	}
	declaration := control.ReachabilityState{Global: snapshot.Global, IPv4: controlFamilyReachability(snapshot.IPv4), IPv6: controlFamilyReachability(snapshot.IPv6), Source: snapshot.Source, UpdatedAt: snapshot.LastChecked, PublicAddresses: public}
	revision, changed := n.control.SetReachability(declaration)
	if !changed {
		n.refreshSTUNPolicy()
		n.refreshCoordinationCandidates()
		return
	}
	n.emit(Event{Kind: "reachability-changed", PeerID: n.host.ID(), Reachability: snapshot.Global, ReachabilitySource: snapshot.Source, IPv4Reachability: snapshot.IPv4, IPv6Reachability: snapshot.IPv6, Revision: revision, Connections: n.ConnectionCount()})
	for _, id := range n.host.Network().Peers() {
		n.queueSync(id, true)
	}
	n.refreshSTUNPolicy()
	n.refreshCoordinationCandidates()
	n.wakeRecovery()
}

// AutoNAT v2 failures describe a specific address check, not a globally
// private host. The current Control Protocol enum has no unreachable value,
// so preserve wire compatibility by publishing that family as unknown.
func controlFamilyReachability(status string) string {
	if status == "public" {
		return status
	}
	return "unknown"
}
