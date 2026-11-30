package node

import (
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
)

func connectionCloseDetail(conn network.Conn, now time.Time) string {
	if conn == nil {
		return "close cause unavailable from libp2p network notification"
	}
	transport := transportFor(conn.RemoteMultiaddr())
	if transport == "" {
		transport = conn.ConnState().Transport
	}
	transport = strings.TrimPrefix(transport, "libp2p-")
	return formatConnectionCloseDetail(transport, conn.Stat(), now)
}

func formatConnectionCloseDetail(transport string, stats network.ConnStats, now time.Time) string {
	if transport == "" {
		transport = "unknown transport"
	}
	direction := "unknown direction"
	switch stats.Direction {
	case network.DirInbound:
		direction = "inbound"
	case network.DirOutbound:
		direction = "outbound"
	}
	lifetime := "unknown lifetime"
	if !stats.Opened.IsZero() && !stats.Opened.After(now) {
		lifetime = now.Sub(stats.Opened).Round(time.Millisecond).String()
	}
	return fmt.Sprintf("%s %s · open %s · streams %d · limited %t · close cause unavailable from libp2p notifier", transport, direction, lifetime, stats.NumStreams, stats.Limited)
}
