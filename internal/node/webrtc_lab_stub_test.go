//go:build !pornaul_lab || !linux

package node

import (
	"net"
	"testing"
)

func runLabWebRTCPeer(t *testing.T, _ string, _ string, _ net.IP, _ net.IP, _ net.IP, _ net.IP) {
	t.Fatal("Pion WebRTC lab peer requires pornaul_lab && linux")
}
