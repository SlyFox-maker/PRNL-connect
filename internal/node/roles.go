package node

import (
	"context"
	"errors"
	"fmt"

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

func (n *Node) setRole(ctx context.Context, role string, enabled bool) error {
	if ctx == nil {
		return errors.New("role change context is required")
	}
	if role == "peer" && !enabled {
		return errors.New("peer is the required base role")
	}
	if role != "peer" && role != "bootstrap" {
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
	revision := n.control.SetRoles(roles)
	n.dhtMu.Unlock()
	n.emit(Event{Kind: "role-changed", PeerID: n.host.ID(), Connections: n.ConnectionCount(), Roles: roles, Revision: revision})
	for _, id := range n.host.Network().Peers() {
		n.queueSync(id, true)
	}
	return nil
}
