package node

import (
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
)

// runReachability consumes libp2p AutoNAT results; it performs no custom probes.
func (n *Node) runReachability(sub event.Subscription) {
	defer n.workers.Done()
	defer sub.Close()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case incoming, ok := <-sub.Out():
			if !ok {
				return
			}
			changed := false
			switch value := incoming.(type) {
			case event.EvtLocalReachabilityChanged:
				changed = n.reachability.updateGlobal(value.Reachability, time.Now())
			case event.EvtHostReachableAddrsChanged:
				changed = n.reachability.updateConfirmed(value.Reachable, value.Unreachable, value.Unknown, time.Now())
			case event.EvtLocalAddressesUpdated:
				n.reachability.setListening(n.host.Addrs())
			case event.EvtPeerIdentificationCompleted:
				if value.Conn != nil && value.Peer == value.Conn.RemotePeer() {
					transport := transportFor(value.Conn.LocalMultiaddr())
					socketID, generation := n.identifySocket(value.Conn.LocalMultiaddr())
					changed = n.reachability.observeOnSocket(value.ObservedAddr, value.Peer, transport, socketID, generation, time.Now())
					if !changed {
						// A duplicate observation refreshes its age without emitting a
						// duplicate event; refresh candidate expiry from that timestamp.
						n.refreshCoordinationCandidates()
					}
				}
				if changed {
					n.emit(Event{Kind: "external-address-observed", PeerID: value.Peer, Connections: n.ConnectionCount()})
				}
			}
			if changed {
				n.publishReachability()
			}
		case <-ticker.C:
			n.publishReachability()
		}
	}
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
