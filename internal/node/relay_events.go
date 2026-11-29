package node

import (
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/multiformats/go-multiaddr"
)

// runAutoRelayEvents records only reservations reflected in libp2p's active
// relay addresses. Candidate claims alone never appear as active reservations.
func (n *Node) runAutoRelayEvents() {
	defer n.workers.Done()
	sub, err := n.host.EventBus().Subscribe(new(event.EvtAutoRelayAddrsUpdated), eventbus.BufSize(16))
	if err != nil {
		n.emit(Event{Kind: "relay-monitor-failed", Err: err})
		return
	}
	defer sub.Close()
	for {
		select {
		case <-n.ctx.Done():
			return
		case incoming, ok := <-sub.Out():
			if !ok {
				return
			}
			value, ok := incoming.(event.EvtAutoRelayAddrsUpdated)
			if !ok {
				continue
			}
			ids := relayIDs(value.RelayAddrs)
			n.relayMu.Lock()
			old := n.usedRelays
			n.usedRelays = ids
			n.relayMu.Unlock()
			for _, id := range ids {
				if relayID, err := peer.Decode(id); err == nil {
					n.relaySource.markReserved(relayID)
				}
				if !slices.Contains(old, id) {
					relayID, _ := peer.Decode(id)
					n.emit(Event{Kind: "relay-reservation-established", PeerID: relayID, Connections: n.ConnectionCount()})
				}
			}
			for _, id := range old {
				if !slices.Contains(ids, id) {
					relayID, _ := peer.Decode(id)
					n.emit(Event{Kind: "relay-reservation-lost", PeerID: relayID, Connections: n.ConnectionCount()})
				}
			}
		}
	}
}

func relayIDs(addresses []multiaddr.Multiaddr) []string {
	ids := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address == nil {
			continue
		}
		if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err != nil {
			continue
		}
		id, err := address.ValueForProtocol(multiaddr.P_P2P)
		if err == nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// libp2p owns reservation refresh and expiry handling.
const relayCandidateRetryDelay = 10 * time.Second
