package node

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pornaul/pornaul/internal/control"
)

// ActiveRoles returns the committed local roles. Peer is always active.
func (n *Node) ActiveRoles() []string { return n.control.LocalState().Roles }

// LocalControlState returns the currently committed control declaration.
func (n *Node) LocalControlState() control.State { return n.control.LocalState() }

func (n *Node) EnableRole(ctx context.Context, role string) error { return n.setRole(ctx, role, true) }
func (n *Node) DisableRole(ctx context.Context, role string) error {
	return n.setRole(ctx, role, false)
}

// RelayMode returns the local service policy, independently of the active role.
func (n *Node) RelayMode() string {
	if value := n.relayMode.Load(); value != nil {
		return value.(string)
	}
	return "auto"
}

// SetRelayMode sets auto, enabled, or disabled without replacing the host.
func (n *Node) SetRelayMode(ctx context.Context, mode string) error {
	if mode != "auto" && mode != "enabled" && mode != "disabled" {
		return fmt.Errorf("invalid relay mode %q", mode)
	}
	if ctx == nil {
		return errors.New("role change context is required")
	}
	n.roleMu.Lock()
	defer n.roleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if n.ctx.Err() != nil {
		return errors.New("node is closed")
	}
	return n.setRelayModeLocked(mode)
}

// SetSTUNMode changes the local Distributed STUN response policy without replacing the host.
func (n *Node) SetSTUNMode(ctx context.Context, mode string) error {
	if mode != "auto" && mode != "enabled" && mode != "disabled" {
		return fmt.Errorf("invalid STUN mode %q", mode)
	}
	if ctx == nil {
		return errors.New("STUN policy context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if n.ctx.Err() != nil {
		return errors.New("node is closed")
	}
	if n.stun == nil && mode != "disabled" {
		return errors.New("Distributed STUN requires a libp2p QUIC UDP listener")
	}
	n.roleMu.Lock()
	defer n.roleMu.Unlock()
	if n.currentSTUNMode() == mode {
		return nil
	}
	n.storeSTUNMode(mode)
	n.refreshSTUNPolicy()
	n.emit(Event{Kind: "stun-policy-changed", PeerID: n.host.ID(), Connections: n.ConnectionCount()})
	return nil
}

func (n *Node) setRelayModeLocked(mode string) error {
	if mode == n.RelayMode() {
		return nil
	}
	if mode == "enabled" || mode == "disabled" {
		if err := n.applyRelayRoleLocked(mode == "enabled"); err != nil {
			return err
		}
	}
	if mode == "enabled" && n.relayStats != nil {
		if n.relayStats.admission.isDraining() {
			n.relayStats.admission.setDraining(false)
			if revision, changed := n.control.SetRelayReady(n.relayStats.reservations.Load() > 0); changed {
				for _, id := range n.host.Network().Peers() {
					n.queueSync(id, true)
				}
				n.emit(Event{Kind: "relay-readiness-changed", PeerID: n.host.ID(), Revision: revision})
			}
		}
	}
	n.relayMode.Store(mode)
	n.emit(Event{Kind: "relay-mode-changed", PeerID: n.host.ID(), Connections: n.ConnectionCount()})
	return nil
}

func (n *Node) applyRelayRoleLocked(enabled bool) error {
	current := slices.Contains(n.control.LocalState().Roles, "relay")
	if current == enabled {
		return nil
	}
	if enabled {
		if err := n.startRelayService(); err != nil {
			return fmt.Errorf("enable Relay Service: %w", err)
		}
	} else if err := n.stopRelayService(); err != nil {
		return fmt.Errorf("disable Relay Service: %w", err)
	}
	roles := []string{"peer"}
	if n.isBootstrap {
		roles = append(roles, "bootstrap")
	}
	if enabled {
		roles = append(roles, "relay")
	} else {
		n.control.SetRelayReady(false)
	}
	revision := n.control.SetRoles(roles)
	n.relayLastSwitch = time.Now()
	n.emit(Event{Kind: "role-changed", PeerID: n.host.ID(), Connections: n.ConnectionCount(), Roles: roles, Revision: revision})
	for _, id := range n.host.Network().Peers() {
		n.queueSync(id, true)
	}
	return nil
}

func (n *Node) setRole(ctx context.Context, role string, enabled bool) error {
	if ctx == nil {
		return errors.New("role change context is required")
	}
	if role == "peer" && !enabled {
		return errors.New("peer is the required base role")
	}
	if role != "peer" && role != "bootstrap" && role != "relay" {
		return fmt.Errorf("role %q is unavailable in this version", role)
	}
	n.roleMu.Lock()
	defer n.roleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := n.ctx.Err(); err != nil {
		return errors.New("node is closed")
	}
	if role == "peer" {
		return nil
	}
	if role == "relay" {
		if enabled {
			return n.setRelayModeLocked("enabled")
		}
		return n.setRelayModeLocked("disabled")
	}
	n.dhtMu.Lock()
	if n.isBootstrap == enabled {
		n.dhtMu.Unlock()
		return nil
	}
	// The Bootstrap declaration does not control DHT serving. AutoServer
	// follows libp2p reachability events independently of this role.
	n.isBootstrap = enabled
	roles := []string{"peer"}
	if enabled {
		roles = append(roles, "bootstrap")
	}
	if slices.Contains(n.control.LocalState().Roles, "relay") {
		roles = append(roles, "relay")
	}
	revision := n.control.SetRoles(roles)
	n.dhtMu.Unlock()
	n.emit(Event{Kind: "role-changed", PeerID: n.host.ID(), Connections: n.ConnectionCount(), Roles: roles, Revision: revision})
	for _, id := range n.host.Network().Peers() {
		n.queueSync(id, true)
	}
	return nil
}
