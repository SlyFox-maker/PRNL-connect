//go:build !pornaul_lab

package node

import (
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
)

type labTraceRecoveryCandidate struct {
	id                peer.ID
	addresses         []ma.Multiaddr
	priority          uint8
	pathRank          uint8
	pathRankAvailable bool
	source            string
	confidence        string
	directPath        bool
	relayPath         bool
	lastSuccess       time.Time
	observedAt        time.Time
}

// The standard build has no lab trace activation path or output interface.
// These no-op methods keep the shared Core call sites identical across builds.
type labTrace struct{}

func newLabTrace() (*labTrace, error) { return nil, nil }
func (t *labTrace) Close() error      { return nil }
func (t *labTrace) hostConnectStarted(peer.AddrInfo, string, uint64, map[string]uint64) uint64 {
	return 0
}
func (t *labTrace) hostConnectFinished(uint64, peer.ID, error, bool)                             {}
func (t *labTrace) disconnectRequested(peer.ID)                                                  {}
func (t *labTrace) peerDisconnected(peer.ID, uint64, map[string]uint64)                          {}
func (t *labTrace) recoveryPlan([]labTraceRecoveryCandidate, peer.ID, uint64, map[string]uint64) {}
func (t *labTrace) connection(string, peer.ID, network.Conn, uint64, map[string]uint64)          {}
func (t *labTrace) networkGeneration(uint64, map[string]uint64, string)                          {}
func (t *labTrace) OpenedConnection(network.Direction, crypto.PubKey, network.ConnectionState, ma.Multiaddr) {
}
func (t *labTrace) ClosedConnection(network.Direction, time.Duration, network.ConnectionState, ma.Multiaddr) {
}
func (t *labTrace) CompletedHandshake(time.Duration, network.ConnectionState, ma.Multiaddr)         {}
func (t *labTrace) FailedDialing(ma.Multiaddr, error, error)                                        {}
func (t *labTrace) DialCompleted(bool, int, time.Duration)                                          {}
func (t *labTrace) DialRankingDelay(time.Duration)                                                  {}
func (t *labTrace) UpdatedBlackHoleSuccessCounter(string, libp2pswarm.BlackHoleState, int, float64) {}
