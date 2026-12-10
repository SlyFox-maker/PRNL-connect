package node

import (
	"fmt"

	"github.com/multiformats/go-multiaddr"
)

func transportDiagnostics(configured, active []string, stunUnavailable string) []string {
	configuredTCP, configuredQUIC, configuredWSS := 0, 0, 0
	activeTCP, activeQUIC, activeWSS := 0, 0, 0
	count := func(addresses []string) (tcp, quic, wss int) {
		for _, raw := range addresses {
			address, err := multiaddr.NewMultiaddr(raw)
			if err != nil {
				continue
			}
			if isSecureWebsocketAddress(address) {
				wss++
			} else if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
				tcp++
			}
			if _, err := address.ValueForProtocol(multiaddr.P_UDP); err == nil {
				if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
					quic++
				}
			}
		}
		return tcp, quic, wss
	}
	configuredTCP, configuredQUIC, configuredWSS = count(configured)
	activeTCP, activeQUIC, activeWSS = count(active)
	lines := []string{
		fmt.Sprintf("TCP listeners: %d configured · %d active", configuredTCP, activeTCP),
		fmt.Sprintf("WSS listeners: %d configured · %d active", configuredWSS, activeWSS),
		fmt.Sprintf("QUIC listeners: %d configured · %d active", configuredQUIC, activeQUIC),
	}
	if configuredQUIC > activeQUIC {
		reason := stunUnavailable
		if reason == "" {
			reason = "configured UDP/QUIC address did not become an active listener; check bind address, port availability, and libp2p startup diagnostics"
		}
		lines = append(lines, "QUIC startup warning: "+reason)
	}
	if configuredQUIC == 0 {
		lines = append(lines, "STUN unavailable: no QUIC UDP listener is configured")
	} else if stunUnavailable != "" {
		lines = append(lines, "STUN shared-socket diagnostic: "+stunUnavailable)
	}
	return lines
}
