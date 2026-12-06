package config

import (
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestConnectURIRoundTripMultipleTransportsAndRelay(t *testing.T) {
	targetID := connectTestPeerID(t)
	relayID := connectTestPeerID(t)
	addresses := []string{
		"/ip4/203.0.113.7/tcp/4101/p2p/" + targetID.String(),
		"/ip6/2001:db8::7/udp/4102/quic-v1/p2p/" + targetID.String(),
		"/ip4/198.51.100.8/udp/5102/quic-v1/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + targetID.String(),
	}
	gotURI, err := FormatConnectURI(targetID, addresses)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gotURI, "prnlconnect://invite/v1/") || !strings.Contains(gotURI, "transport=auto") {
		t.Fatalf("connect URI = %q, missing versioned Auto transport form", gotURI)
	}
	target, err := ParseConnectTarget(gotURI)
	if err != nil {
		t.Fatal(err)
	}
	if !target.URI || target.PeerID != targetID || !slices.Equal(target.Addresses, addresses) {
		t.Fatalf("parsed target = %#v, want peer %s and all addresses", target, targetID)
	}
	if strings.Index(target.Addresses[0], "/tcp/4101") < 0 || strings.Index(target.Addresses[1], "/udp/4102") < 0 {
		t.Fatalf("TCP and QUIC endpoints did not retain separate ports: %v", target.Addresses)
	}
}

func TestConnectURIIPv6AndRelayEndpointParsing(t *testing.T) {
	targetID := connectTestPeerID(t)
	relayID := connectTestPeerID(t)
	for _, address := range []string{
		"/ip6/2001:db8::2/tcp/4001/p2p/" + targetID.String(),
		"/ip6/2001:db8::3/udp/4002/quic-v1/p2p/" + targetID.String(),
		"/ip6/2001:db8::4/tcp/4003/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + targetID.String(),
	} {
		link, err := FormatConnectURI(targetID, []string{address})
		if err != nil {
			t.Fatalf("format %q: %v", address, err)
		}
		parsed, err := ParseConnectURI(link)
		if err != nil || len(parsed.Addresses) != 1 || parsed.Addresses[0] != address {
			t.Fatalf("parse IPv6/relay link = %#v, %v", parsed, err)
		}
	}
}

func TestParseConnectTargetKeepsLegacyMultiaddressSupport(t *testing.T) {
	id := connectTestPeerID(t)
	address := "/ip4/192.168.1.10/tcp/4001/p2p/" + id.String()
	got, err := ParseConnectTarget(address)
	if err != nil {
		t.Fatal(err)
	}
	if got.URI || got.PeerID != id || len(got.Addresses) != 1 || got.Addresses[0] != address {
		t.Fatalf("legacy multiaddress parsed as %#v", got)
	}
}

func TestParseConnectTargetSupportsSignedV2WithoutChangingV1(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := InviteCandidate{
		Multiaddr: "/ip4/8.8.8.8/tcp/4101/p2p/" + id.String(), Transport: "tcp", Family: "ipv4",
		Source: "listener", Claim: "observed-unverified", ObservedAt: now.UnixMilli(),
		ExpiresAt: now.Add(AdvancedInviteLifetime).UnixMilli(),
	}
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseConnectTarget(uri)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PeerID != id || !parsed.URI || parsed.AdvancedInvite == nil || len(parsed.Addresses) != 1 || parsed.Addresses[0] != candidate.Multiaddr {
		t.Fatalf("v2 ConnectTarget = %+v", parsed)
	}
	v1, err := FormatConnectURI(id, []string{"/ip4/8.8.4.4/tcp/4102/p2p/" + id.String()})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := ParseConnectTarget(v1)
	if err != nil || legacy.AdvancedInvite != nil || legacy.PeerID != id {
		t.Fatalf("v1 compatibility target = %+v, %v", legacy, err)
	}
}

func TestCLIParseKeepsV2InvitationAsEphemeralRuntimeInput(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := InviteCandidate{Multiaddr: "/ip4/8.8.8.8/tcp/4101/p2p/" + id.String(), Transport: "tcp", Family: "ipv4", Source: "listener", Claim: "observed-unverified", ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(AdvancedInviteLifetime).UnixMilli()}
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"-bootstrap-peer", uri, "-headless", "-listen", "/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdvancedInvite == nil || cfg.AdvancedInvite.PeerID != id.String() || cfg.BootstrapPeer != "" || len(cfg.EntryPoints) != 0 {
		t.Fatalf("CLI config persisted invite as a plain entry point: %+v", cfg)
	}
}

func TestSaveLastRunNeverPersistsAdvancedInviteEnvelope(t *testing.T) {
	setTestUserConfigDir(t)
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := InviteCandidate{Multiaddr: "/ip4/8.8.8.8/tcp/4101/p2p/" + id.String(), Transport: "tcp", Family: "ipv4", Source: "listener", Claim: "observed-unverified", ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(AdvancedInviteLifetime).UnixMilli()}
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveLastRun(Config{Profile: "invite-test", IdentityPath: "/local/identity.key", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: NetworkID, AdvancedInvite: &value}); err != nil {
		t.Fatal(err)
	}
	path, err := RecentConfigPathFor("invite-test")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{uri, value.SessionID, value.PublicKey, value.Signature} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("recent configuration persisted Advanced Invite material %q", secret)
		}
	}
}

func TestConnectURIRejectsInvalidInputAndMismatchedPeerIDs(t *testing.T) {
	targetID, otherID := connectTestPeerID(t), connectTestPeerID(t)
	valid := "/ip4/203.0.113.7/tcp/4101/p2p/" + targetID.String()
	validLink, err := FormatConnectURI(targetID, []string{valid})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		uri  string
	}{
		{name: "empty", uri: ""},
		{name: "wrong scheme", uri: strings.Replace(validLink, "prnlconnect:", "https:", 1)},
		{name: "unsupported version", uri: strings.Replace(validLink, "/v1/", "/v2/", 1)},
		{name: "unknown parameter", uri: validLink + "&token=secret"},
		{name: "transport mode", uri: strings.Replace(validLink, "transport=auto", "transport=tcp", 1)},
		{name: "peer mismatch", uri: strings.Replace(validLink, targetID.String(), otherID.String(), 1)},
		{name: "private query credentials", uri: validLink + "&credential=secret"},
		{name: "loopback endpoint", uri: mustConnectURI(t, targetID, "/ip4/127.0.0.1/tcp/4101/p2p/"+targetID.String())},
		{name: "oversized", uri: strings.Repeat("x", ConnectURIMaxBytes+1)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ParseConnectURI(test.uri); err == nil {
				t.Fatalf("accepted invalid connect URI %q", test.name)
			}
		})
	}
}

func TestConnectURIAppliesAddressAndCountLimits(t *testing.T) {
	id := connectTestPeerID(t)
	addr := "/ip4/203.0.113.7/tcp/4101/p2p/" + id.String()
	tooMany := make([]string, ConnectURIMaxAddresses+1)
	for i := range tooMany {
		tooMany[i] = strings.Replace(addr, "4101", fmtPort(4101+i), 1)
	}
	if _, err := FormatConnectURI(id, tooMany); err == nil {
		t.Fatal("encoder accepted too many endpoints")
	}
	badTransport := "/ip4/203.0.113.7/udp/4101/p2p/" + id.String()
	if _, err := FormatConnectURI(id, []string{badTransport}); err == nil {
		t.Fatal("encoder accepted plain UDP without a supported transport")
	}
	if _, err := FormatConnectURI(id, nil); err == nil {
		t.Fatal("encoder accepted an empty address list")
	}
}

func TestManualPublicConnectURIIncludesOnlyAvailableTransportsAsUnverifiedHints(t *testing.T) {
	id := connectTestPeerID(t)
	link, err := ManualPublicConnectURI(id, "8.8.8.8", "4001", "4002")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseConnectURI(link)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/ip4/8.8.8.8/tcp/4001/p2p/" + id.String(),
		"/ip4/8.8.8.8/udp/4002/quic-v1/p2p/" + id.String(),
	}
	if !slices.Equal(got.Addresses, want) {
		t.Fatalf("manual public invitation endpoints = %v, want %v", got.Addresses, want)
	}

	quicOnly, err := ManualPublicConnectURI(id, "2001:4860:4860::8888", "-", "4402")
	if err != nil {
		t.Fatal(err)
	}
	got, err = ParseConnectURI(quicOnly)
	if err != nil || len(got.Addresses) != 1 || got.Addresses[0] != "/ip6/2001:4860:4860::8888/udp/4402/quic-v1/p2p/"+id.String() {
		t.Fatalf("manual IPv6 QUIC-only invitation = %#v, %v", got, err)
	}
}

func TestManualPublicConnectURIRejectsNonPublicAddressesAndPorts(t *testing.T) {
	id := connectTestPeerID(t)
	tests := []struct {
		name, ip, tcp, quic string
	}{
		{name: "unspecified IPv4", ip: "0.0.0.0", tcp: "4001", quic: "-"},
		{name: "unspecified IPv6", ip: "::", tcp: "4001", quic: "-"},
		{name: "loopback", ip: "127.0.0.1", tcp: "4001", quic: "-"},
		{name: "private", ip: "192.168.1.4", tcp: "4001", quic: "-"},
		{name: "carrier grade NAT", ip: "100.64.0.7", tcp: "4001", quic: "-"},
		{name: "documentation IPv4", ip: "203.0.113.12", tcp: "4001", quic: "-"},
		{name: "benchmarking IPv4", ip: "198.18.0.1", tcp: "4001", quic: "-"},
		{name: "documentation IPv6", ip: "2001:db8::12", tcp: "4001", quic: "-"},
		{name: "invalid tcp port", ip: "8.8.8.8", tcp: "65536", quic: "-"},
		{name: "zero quic port", ip: "8.8.8.8", tcp: "-", quic: "0"},
		{name: "no transport", ip: "8.8.8.8", tcp: "-", quic: "-"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ManualPublicConnectURI(id, test.ip, test.tcp, test.quic); err == nil {
				t.Fatal("accepted invalid public endpoint")
			}
		})
	}
}

func connectTestPeerID(t *testing.T) peer.ID {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustConnectURI(t *testing.T, id peer.ID, address string) string {
	t.Helper()
	_, err := FormatConnectURI(id, []string{address})
	if err == nil {
		t.Fatal("test input unexpectedly met portable address policy")
	}
	// Build an intentionally invalid URI to verify parser-side filtering.
	return "prnlconnect://invite/v1/" + id.String() + "?transport=auto&addr=" + url.QueryEscape(address)
}

func fmtPort(port int) string { return strconv.Itoa(port) }
