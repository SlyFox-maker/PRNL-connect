package node

import (
	"strings"
	"testing"
)

func TestTransportDiagnosticsReportPartialListenerStartup(t *testing.T) {
	diagnostics := transportDiagnostics(
		[]string{"/ip4/0.0.0.0/tcp/4001", "/ip6/::/tcp/4001", "/ip4/0.0.0.0/udp/4001/quic-v1", "/ip6/::/udp/4001/quic-v1"},
		[]string{"/ip4/0.0.0.0/tcp/4001/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV", "/ip4/0.0.0.0/udp/4001/quic-v1/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"},
		"no QUIC UDP listener was available",
	)
	joined := strings.Join(diagnostics, "\n")
	for _, want := range []string{"TCP listeners: 2 configured · 1 active", "QUIC listeners: 2 configured · 1 active", "QUIC startup warning: no QUIC UDP listener was available"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("transport diagnostics %q do not include %q", joined, want)
		}
	}
}

func TestTransportDiagnosticsWarnWhenConfiguredUDPHasNoActiveListener(t *testing.T) {
	diagnostics := transportDiagnostics([]string{"/ip4/0.0.0.0/udp/0/quic-v1"}, []string{"/ip4/127.0.0.1/tcp/1234"}, "")
	joined := strings.Join(diagnostics, "\n")
	if !strings.Contains(joined, "QUIC listeners: 1 configured · 0 active") || !strings.Contains(joined, "check bind address, port availability") {
		t.Fatalf("missing actionable partial transport warning: %s", joined)
	}
}
