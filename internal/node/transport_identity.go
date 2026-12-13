package node

import "github.com/libp2p/go-libp2p/core/network"

// connectionTransport classifies the authenticated libp2p connection rather
// than assuming that both endpoint multiaddrs retain transport protocols. In
// particular, go-libp2p WebRTC Direct exposes the remote UDP tuple without the
// /webrtc-direct/certhash suffix on the receiving side.
func connectionTransport(conn network.Conn) string {
	if conn == nil {
		return ""
	}
	if transport := transportFor(conn.RemoteMultiaddr()); transport != "" {
		return transport
	}
	if transport := transportFor(conn.LocalMultiaddr()); transport != "" {
		return transport
	}
	switch conn.ConnState().Transport {
	case "webrtc-direct":
		return "libp2p-webrtc-direct"
	case "quic-v1":
		return "libp2p-quic-v1"
	case "tcp":
		return tcpTransport
	default:
		return ""
	}
}
