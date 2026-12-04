package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/sec"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
	quic "github.com/quic-go/quic-go"
)

func securityFixtureOptions(order string) []libp2p.Option {
	switch order {
	case "noise-first":
		return []libp2p.Option{libp2p.Security(noise.ID, noise.New), libp2p.Security(libp2ptls.ID, libp2ptls.New)}
	case "tls-first":
		// Models the go-libp2p v0.50.0 default order used by the preceding PRNL stage.
		return []libp2p.Option{libp2p.DefaultSecurity}
	case "tls-only":
		return []libp2p.Option{libp2p.Security(libp2ptls.ID, libp2ptls.New)}
	case "noise-only":
		return []libp2p.Option{libp2p.Security(noise.ID, noise.New)}
	default:
		panic("unknown security fixture: " + order)
	}
}

func newSecurityFixtureHost(t *testing.T, order string) host.Host {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	options := []libp2p.Option{libp2p.Identity(key), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0")}
	options = append(options, securityFixtureOptions(order)...)
	h, err := libp2p.New(options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestSecurityProtocolCompatibilityMatrix(t *testing.T) {
	cases := []struct {
		name, initiator, responder, want string
	}{
		{"noise-first peers select Noise", "noise-first", "noise-first", "/noise"},
		{"new initiator to legacy-order responder selects Noise", "noise-first", "tls-first", "/noise"},
		{"legacy-order initiator to new responder selects TLS", "tls-first", "noise-first", "/tls/1.0.0"},
		{"Noise-first falls back by negotiation to TLS-only peer", "noise-first", "tls-only", "/tls/1.0.0"},
		{"Noise-first connects to Noise-only peer", "noise-first", "noise-only", "/noise"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initiator := newSecurityFixtureHost(t, tc.initiator)
			responder := newSecurityFixtureHost(t, tc.responder)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := initiator.Connect(ctx, peer.AddrInfo{ID: responder.ID(), Addrs: responder.Addrs()}); err != nil {
				t.Fatalf("connect failed: %v", err)
			}
			connections := initiator.Network().ConnsToPeer(responder.ID())
			if len(connections) == 0 {
				t.Fatal("successful dial did not retain an authenticated connection")
			}
			for _, conn := range connections {
				if got := string(conn.ConnState().Security); got != tc.want {
					t.Errorf("initiator selected security %q, want %q", got, tc.want)
				}
			}
			for _, conn := range responder.Network().ConnsToPeer(initiator.ID()) {
				if got := string(conn.ConnState().Security); got != tc.want {
					t.Errorf("responder selected security %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestSecurityProtocolFailuresRemainTypedOrUnknown(t *testing.T) {
	t.Run("unsupported security protocol", func(t *testing.T) {
		initiator := newSecurityFixtureHost(t, "tls-only")
		responder := newSecurityFixtureHost(t, "noise-only")
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err := initiator.Connect(ctx, peer.AddrInfo{ID: responder.ID(), Addrs: responder.Addrs()})
		if err == nil {
			t.Fatal("TLS-only and Noise-only peers unexpectedly connected")
		}
		if got := TransportFailureCategory(err); got != "unsupported-security-protocol" {
			t.Fatalf("failure category = %q, want unsupported-security-protocol (error: %v)", got, err)
		}
	})

	t.Run("wrong expected Peer ID", func(t *testing.T) {
		initiator := newSecurityFixtureHost(t, "noise-first")
		responder := newSecurityFixtureHost(t, "noise-first")
		wrongKey, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		wrongID, err := peer.IDFromPrivateKey(wrongKey)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err = initiator.Connect(ctx, peer.AddrInfo{ID: wrongID, Addrs: responder.Addrs()})
		if err == nil {
			t.Fatal("connection authenticated against a Peer ID that did not match the responder")
		}
		if len(initiator.Network().ConnsToPeer(wrongID)) != 0 {
			t.Fatal("connection to the mismatched expected Peer ID was retained")
		}
		var mismatch *sec.ErrPeerIDMismatch
		if !errors.As(err, &mismatch) {
			// Current libp2p dial aggregation may preserve the diagnostic text
			// while dropping the typed cause. In that case the classifier must
			// not infer a precise category from the text.
			if got := TransportFailureCategory(err); got != "unknown" && got != "transport-negotiation-failure" {
				t.Fatalf("untyped Peer ID mismatch was over-classified as %q: %v", got, err)
			}
		} else if got := TransportFailureCategory(err); got != "peer-id-mismatch" {
			t.Fatalf("typed Peer ID mismatch category = %q, want peer-id-mismatch", got)
		}
	})

	t.Run("untyped security failure remains unknown", func(t *testing.T) {
		if got := TransportFailureCategory(fmt.Errorf("security handshake rejected")); got != "unknown" {
			t.Fatalf("untyped failure category = %q, want unknown", got)
		}
	})
}

func TestCoreUsesNoiseForTCPAndTLSForQUIC(t *testing.T) {
	for _, tc := range []struct {
		name, listen, wantSecurity string
	}{
		{"direct TCP", "/ip4/127.0.0.1/tcp/0", "/noise"},
		{"direct QUIC", "/ip4/127.0.0.1/udp/0/quic-v1", "TLS 1.3 (QUIC; implicit)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			start := func() *Node {
				key, _, err := crypto.GenerateEd25519Key(nil)
				if err != nil {
					t.Fatal(err)
				}
				n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{tc.listen},
					RegistryPath: filepath.Join(t.TempDir(), "network-state.json"), RelayMode: "disabled", STUNMode: "disabled",
					PortMappingMode: "disabled", DisableHolePunching: true})
				if err != nil {
					t.Fatalf("start node: %v", err)
				}
				t.Cleanup(func() { _ = n.Close() })
				return n
			}
			a, b := start(), start()
			bID, err := peer.Decode(b.PeerID())
			if err != nil {
				t.Fatal(err)
			}
			if err := a.AddEntryPoint(ctx, b.ListenAddresses()[0]); err != nil {
				t.Fatalf("connect through entry point: %v", err)
			}
			state, err := a.ControlState(ctx, bID)
			if err != nil || state.PeerID != b.PeerID() {
				t.Fatalf("Control exchange failed: state=%+v err=%v", state, err)
			}
			if _, err := a.Ping(ctx, bID); err != nil {
				t.Fatalf("Ping failed: %v", err)
			}
			var summary *PeerConnectionSummary
			for _, peerInfo := range a.Snapshot().KnownPeers {
				if peerInfo.PeerID == bID && len(peerInfo.ActiveConnections) > 0 {
					connection := peerInfo.ActiveConnections[0]
					summary = &connection
					break
				}
			}
			if summary == nil {
				t.Fatal("Snapshot did not expose the active authenticated connection")
			}
			if tc.name == "direct QUIC" {
				for _, connection := range a.host.Network().ConnsToPeer(bID) {
					if got := string(connection.ConnState().Security); got != "" {
						t.Fatalf("QUIC ConnState unexpectedly reports a transport-upgrader security ID %q", got)
					}
				}
			}
			if summary.SecurityProtocol != tc.wantSecurity {
				t.Fatalf("Snapshot security protocol = %q, want %q", summary.SecurityProtocol, tc.wantSecurity)
			}
		})
	}
}

func TestTransportFailureCategoriesUseTypedCauses(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"cancelled", context.Canceled, "cancelled"},
		{"timeout", context.DeadlineExceeded, "dial-timeout"},
		{"network unreachable", fmt.Errorf("dial: %w", syscall.ENETUNREACH), "network-unreachable"},
		{"TLS alert does not imply clock skew", tls.AlertError(42), "tls-alert"},
		{"certificate validity", x509.CertificateInvalidError{Reason: x509.Expired}, "certificate-validity-failure"},
		{"QUIC handshake timeout", &quic.HandshakeTimeoutError{}, "quic-handshake-failure"},
		{"remote QUIC TLS alert", &quic.TransportError{Remote: true, ErrorCode: quic.TransportErrorCode(0x12a)}, "remote-tls-alert"},
		{"typed Peer ID mismatch", &sec.ErrPeerIDMismatch{}, "peer-id-mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TransportFailureCategory(tc.err); got != tc.want {
				t.Fatalf("TransportFailureCategory(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}
