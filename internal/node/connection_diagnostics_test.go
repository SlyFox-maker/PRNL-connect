package node

import (
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
)

func TestConnectionCloseDiagnosticReportsContextWithoutInventingCause(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	detail := formatConnectionCloseDetail("tcp", network.ConnStats{
		Stats:      network.Stats{Direction: network.DirInbound, Opened: now.Add(-267 * time.Millisecond)},
		NumStreams: 2,
	}, now)
	for _, expected := range []string{"tcp inbound", "open 267ms", "streams 2", "close cause unavailable from libp2p notifier"} {
		if !strings.Contains(detail, expected) {
			t.Errorf("connection detail %q does not contain %q", detail, expected)
		}
	}
}
