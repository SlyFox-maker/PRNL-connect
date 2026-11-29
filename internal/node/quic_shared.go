package node

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/p2p/transport/quicreuse"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/quic-go/quic-go"
	"go.uber.org/fx"
)

// sharedQUICManager captures the manager used by libp2p's QUIC transport so
// application protocols can share its UDP socket through the QUIC demultiplexer.
type sharedQUICManager struct {
	mu      sync.RWMutex
	manager *quicreuse.ConnManager
}

func (s *sharedQUICManager) constructor(key quic.StatelessResetKey, token quic.TokenGeneratorKey, rcmgr network.ResourceManager, lifecycle fx.Lifecycle) (*quicreuse.ConnManager, error) {
	opts := []quicreuse.Option{
		quicreuse.ConnContext(func(ctx context.Context, info *quic.ClientInfo) (context.Context, error) {
			addr, err := quicreuse.ToQuicMultiaddr(info.RemoteAddr, quic.Version1)
			if err != nil {
				addr = nil
			}
			scope, err := rcmgr.OpenConnection(network.DirInbound, false, addr)
			if err != nil {
				return ctx, err
			}
			ctx = network.WithConnManagementScope(ctx, scope)
			context.AfterFunc(ctx, scope.Done)
			return ctx, nil
		}),
		quicreuse.VerifySourceAddress(rcmgr.VerifySourceAddress),
		quicreuse.EnableMetrics(nil),
	}
	manager, err := quicreuse.NewConnManager(key, token, opts...)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.manager = manager
	s.mu.Unlock()
	lifecycle.Append(fx.StopHook(manager.Close))
	return manager, nil
}

func (s *sharedQUICManager) packetConns(h host.Host) ([]net.PacketConn, error) {
	s.mu.RLock()
	manager := s.manager
	s.mu.RUnlock()
	if manager == nil {
		return nil, fmt.Errorf("libp2p QUIC socket manager is unavailable")
	}
	var result []net.PacketConn
	for _, address := range h.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err != nil {
			continue
		}
		base := address.Decapsulate(ma.StringCast("/quic-v1"))
		networkName, addressString, err := manet.DialArgs(base)
		if err != nil {
			continue
		}
		local, err := net.ResolveUDPAddr(networkName, addressString)
		if err != nil {
			continue
		}
		conn, err := manager.SharedNonQUICPacketConn(networkName, local)
		if err != nil {
			for _, opened := range result {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("share QUIC UDP listener %s for STUN: %w", address, err)
		}
		result = append(result, conn)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("no QUIC UDP listeners are configured")
	}
	return result, nil
}
