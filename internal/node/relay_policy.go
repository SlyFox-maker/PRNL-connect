package node

import (
	"errors"
	"math/rand/v2"
	"slices"
	"time"
)

const relayPolicyInterval = 30 * time.Second
const relaySwitchCooldown = 5 * time.Minute

type relayPolicyState struct{ eligible, ineligible int }

// autoRelayEligible is deliberately conservative. Remote declarations are only
// hints: only an authenticated, connected, ready relay counts as an alternative.
func (n *Node) autoRelayEligibility(now time.Time) (bool, string) {
	return n.autoRelayEligibilityWithResources(now, n.relaySnapshot().Resources)
}

func (n *Node) autoRelayEligibilityWithResources(now time.Time, resources RelayResourceSnapshot) (bool, string) {
	reach := n.reachability.snapshot(now)
	publicAddress := len(reach.PublicAddresses) > 0
	if !publicAddress {
		for _, address := range n.host.Addrs() {
			if publicIPFamily(address) != 0 {
				publicAddress = true
				break
			}
		}
	}
	connected, alternatives := 0, 0
	for _, id := range n.host.Network().Peers() {
		if !n.Connected(id) {
			continue
		}
		connected++
		state, ok := n.control.RemoteState(id)
		if ok && state.RelayServiceReady && slices.Contains(state.Roles, "relay") {
			alternatives++
		}
	}
	return relayPolicyDecision(reach, publicAddress, resources, n.relayLimits, connected, alternatives)
}

func relayPolicyEligible(reach ReachabilitySnapshot, publicAddress bool, r RelayResourceSnapshot, limits RelayLimits, connected, alternatives int) bool {
	eligible, _ := relayPolicyDecision(reach, publicAddress, r, limits, connected, alternatives)
	return eligible
}

func relayPolicyDecision(reach ReachabilitySnapshot, publicAddress bool, r RelayResourceSnapshot, limits RelayLimits, connected, alternatives int) (bool, string) {
	if reach.Global != "public" || !reach.Current || !publicAddress || connected < 1 || alternatives >= 2 {
		switch {
		case reach.Global != "public":
			return false, "waiting for confirmed public reachability"
		case !reach.Current:
			return false, "reachability evidence is stale"
		case !publicAddress:
			return false, "no globally routable listening address is available"
		case connected < 1:
			return false, "waiting for an authenticated connected peer"
		default:
			return false, "at least two authenticated Relay providers are already connected"
		}
	}
	if !r.Available || r.MemoryLimit <= 0 || r.ConnectionLimit <= 0 || r.StreamLimit <= 0 {
		return false, "libp2p resource limits are unavailable"
	}
	if r.MemoryBytes*4 >= r.MemoryLimit*3 {
		return false, "memory usage is above the 75% Relay admission threshold"
	}
	if r.Connections*4 >= r.ConnectionLimit*3 {
		return false, "connection usage is above the 75% Relay admission threshold"
	}
	if r.Streams*4 >= r.StreamLimit*3 {
		return false, "stream usage is above the 75% Relay admission threshold"
	}
	if limits.MaxReservations <= 0 || limits.MaxCircuits <= 0 {
		return false, "configured Relay limits do not permit service"
	}
	return true, "eligible"
}

func (n *Node) runRelayPolicy() {
	defer n.workers.Done()
	// Independent jitter prevents all publicly reachable peers from switching
	// at the same instant after a common network change.
	timer := time.NewTimer(time.Duration(5+rand.IntN(20)) * time.Second)
	defer timer.Stop()
	state := relayPolicyState{}
	lastReportedReason := ""
	lastReportedAt := time.Time{}
	evaluate := func() {
		now := time.Now()
		eligible, reason := n.autoRelayEligibility(now)
		if !eligible && (reason != lastReportedReason || now.Sub(lastReportedAt) >= 5*time.Minute) {
			n.emit(Event{Kind: "relay-policy-wait", PeerID: n.host.ID(), Err: errors.New(reason), Connections: n.ConnectionCount()})
			lastReportedReason, lastReportedAt = reason, now
		}
		if eligible {
			lastReportedReason = ""
		}
		n.reconcileRelayPolicy(&state, eligible, now)
	}
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-timer.C:
			evaluate()
			timer.Reset(relayPolicyInterval + time.Duration(rand.IntN(10))*time.Second)
		case <-n.relayPolicyWake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			evaluate()
			timer.Reset(relayPolicyInterval + time.Duration(rand.IntN(10))*time.Second)
		}
	}
}

func (n *Node) reconcileRelayPolicy(state *relayPolicyState, eligible bool, now time.Time) {
	n.roleMu.Lock()
	defer n.roleMu.Unlock()
	if n.ctx.Err() != nil || n.RelayMode() != "auto" {
		*state = relayPolicyState{}
		return
	}
	active := slices.Contains(n.control.LocalState().Roles, "relay")
	if eligible {
		state.eligible++
		state.ineligible = 0
	} else {
		state.ineligible++
		state.eligible = 0
	}
	if active {
		if eligible {
			n.relayMu.RLock()
			stats := n.relayStats
			n.relayMu.RUnlock()
			if stats != nil && stats.admission.isDraining() {
				stats.admission.setDraining(false)
				if revision, changed := n.control.SetRelayReady(stats.reservations.Load() > 0); changed {
					for _, id := range n.host.Network().Peers() {
						n.queueSync(id, true)
					}
					n.emit(Event{Kind: "relay-readiness-changed", PeerID: n.host.ID(), Revision: revision})
				}
				n.emit(Event{Kind: "relay-drain-cancelled", PeerID: n.host.ID()})
			}
			return
		}
		if state.ineligible < 3 || now.Sub(n.relayLastSwitch) < relaySwitchCooldown {
			return
		}
		n.relayMu.RLock()
		stats := n.relayStats
		n.relayMu.RUnlock()
		if stats != nil && !stats.admission.isDraining() {
			stats.admission.setDraining(true)
			if revision, changed := n.control.SetRelayReady(false); changed {
				for _, id := range n.host.Network().Peers() {
					n.queueSync(id, true)
				}
				n.emit(Event{Kind: "relay-readiness-changed", PeerID: n.host.ID(), Revision: revision})
			}
			n.emit(Event{Kind: "relay-draining", PeerID: n.host.ID()})
		}
		if stats != nil && stats.circuits.Load() > 0 {
			return
		}
		if err := n.applyRelayRoleLocked(false); err != nil {
			n.emit(Event{Kind: "relay-policy-failed", PeerID: n.host.ID(), Err: err})
		}
		return
	}
	if state.eligible < 2 || (!n.relayLastSwitch.IsZero() && now.Sub(n.relayLastSwitch) < relaySwitchCooldown) {
		return
	}
	if err := n.applyRelayRoleLocked(true); err != nil {
		n.emit(Event{Kind: "relay-policy-failed", PeerID: n.host.ID(), Err: err})
	}
}
