package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	ConnectURIScheme       = "prnlconnect"
	ConnectURIMaxBytes     = 8 << 10
	ConnectURIMaxAddresses = 16
	connectAddressMaxBytes = 1024
)

// ConnectTarget contains authenticated-peer addressing hints. The addresses
// remain hints until libp2p authenticates the peer during a connection.
type ConnectTarget struct {
	PeerID         peer.ID
	Addresses      []string
	URI            bool
	AdvancedInvite *AdvancedInvite
}

// ParseConnectTarget accepts either a versioned PRNL Connect URI or one legacy
// full libp2p multiaddress ending in /p2p/<peer-id>.
func ParseConnectTarget(raw string) (ConnectTarget, error) {
	if strings.HasPrefix(strings.ToLower(raw), ConnectURIScheme+":") {
		if strings.Contains(strings.ToLower(raw), "/invite/v2/") {
			invite, err := ParseAdvancedInviteURI(raw, time.Now())
			if err != nil {
				return ConnectTarget{}, err
			}
			addresses := invite.UsableAddresses(time.Now())
			id, _ := peer.Decode(invite.PeerID)
			return ConnectTarget{PeerID: id, Addresses: addresses, URI: true, AdvancedInvite: &invite}, nil
		}
		return ParseConnectURI(raw)
	}
	if raw == "" || len(raw) > connectAddressMaxBytes || strings.TrimSpace(raw) != raw {
		return ConnectTarget{}, errors.New("connect address is empty, oversized, or contains surrounding whitespace")
	}
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return ConnectTarget{}, fmt.Errorf("invalid libp2p multiaddress: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil || info.ID == "" || len(info.Addrs) == 0 {
		return ConnectTarget{}, errors.New("multiaddress must end in /p2p/<peer-id>")
	}
	return ConnectTarget{PeerID: info.ID, Addresses: []string{raw}}, nil
}

// FormatConnectURI creates a bounded version-1 invitation. Every endpoint is
// an explicit multiaddress, so IPv4/IPv6, distinct transport ports, and Relay
// circuits do not need lossy host:port inference.
func FormatConnectURI(id peer.ID, addresses []string) (string, error) {
	if id == "" {
		return "", errors.New("a peer ID is required")
	}
	if _, err := peer.Decode(id.String()); err != nil {
		return "", fmt.Errorf("invalid peer ID: %w", err)
	}
	if len(addresses) == 0 || len(addresses) > ConnectURIMaxAddresses {
		return "", fmt.Errorf("connect link requires 1 to %d addresses", ConnectURIMaxAddresses)
	}

	values := make(url.Values)
	values.Set("transport", "auto")
	seen := make(map[string]struct{}, len(addresses))
	for _, raw := range addresses {
		if len(raw) > connectAddressMaxBytes || strings.TrimSpace(raw) != raw {
			return "", errors.New("connect link contains an oversized or malformed address")
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return "", fmt.Errorf("parse connect-link address: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != id || len(info.Addrs) == 0 {
			return "", errors.New("every connect-link address must end with the target Peer ID")
		}
		if len(FilterPortableEntryPoints([]string{raw})) != 1 {
			return "", errors.New("connect-link address is outside the portable TCP, QUIC, or Relay address policy")
		}
		if _, exists := seen[raw]; exists {
			continue
		}
		seen[raw] = struct{}{}
		values.Add("addr", raw)
	}
	if len(seen) == 0 || len(seen) > ConnectURIMaxAddresses {
		return "", fmt.Errorf("connect link requires 1 to %d distinct addresses", ConnectURIMaxAddresses)
	}
	link := "prnlconnect://invite/v1/" + id.String() + "?" + values.Encode()
	if len(link) > ConnectURIMaxBytes {
		return "", fmt.Errorf("connect link exceeds %d bytes", ConnectURIMaxBytes)
	}
	return link, nil
}

// ManualPublicConnectURI builds an invitation from user-supplied public IP and
// listener ports. The returned addresses are still unverified dial hints; the
// function does not update reachability or advertise them in the local state.
// Use "-" for a transport that is not available.
func ManualPublicConnectURI(id peer.ID, rawIP, tcpPort, quicPort string) (string, error) {
	ip, err := netip.ParseAddr(rawIP)
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.Is4In6() {
		return "", errors.New("enter a public IPv4 or IPv6 address; local, private, and unspecified addresses are not allowed")
	}
	sharedIPv4 := netip.MustParsePrefix("100.64.0.0/10")
	if sharedIPv4.Contains(ip) {
		return "", errors.New("carrier-grade NAT addresses cannot be used as public endpoints")
	}
	ipProtocol := "ip4"
	if ip.Is6() {
		ipProtocol = "ip6"
	}
	policyAddress, err := multiaddr.NewMultiaddr(fmt.Sprintf("/%s/%s/tcp/1", ipProtocol, ip))
	if err != nil || !netpolicy.IsPublicMultiaddr(policyAddress) {
		return "", errors.New("documentation, benchmarking, and reserved addresses cannot be used as public endpoints")
	}

	ports := []struct {
		name  string
		value string
	}{
		{name: "tcp", value: tcpPort},
		{name: "udp", value: quicPort},
	}
	if (tcpPort == "" || tcpPort == "-") && (quicPort == "" || quicPort == "-") {
		return "", errors.New("specify at least one available TCP or QUIC port")
	}

	addresses := make([]string, 0, 2)
	for _, port := range ports {
		if port.value == "" || port.value == "-" {
			continue
		}
		number, parseErr := strconv.ParseUint(port.value, 10, 16)
		if parseErr != nil || number == 0 {
			transport := "QUIC"
			if port.name == "tcp" {
				transport = "TCP"
			}
			return "", fmt.Errorf("invalid %s listener port %q", transport, port.value)
		}
		if port.name == "tcp" {
			addresses = append(addresses, fmt.Sprintf("/%s/%s/tcp/%d/p2p/%s", ipProtocol, ip, number, id))
		} else {
			addresses = append(addresses, fmt.Sprintf("/%s/%s/udp/%d/quic-v1/p2p/%s", ipProtocol, ip, number, id))
		}
	}
	return FormatConnectURI(id, addresses)
}

// ParseConnectURI validates a versioned invitation without treating its
// endpoint claims as proof of reachability.
func ParseConnectURI(raw string) (ConnectTarget, error) {
	if len(raw) == 0 || len(raw) > ConnectURIMaxBytes || strings.TrimSpace(raw) != raw {
		return ConnectTarget{}, fmt.Errorf("connect URI must be between 1 and %d bytes", ConnectURIMaxBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ConnectTarget{}, fmt.Errorf("parse connect URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, ConnectURIScheme) || u.Host != "invite" || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" {
		return ConnectTarget{}, errors.New("expected prnlconnect://invite/v1/<peer-id> URI")
	}
	segments := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segments) != 2 || segments[0] != "v1" || segments[1] == "" || u.Path != "/v1/"+segments[1] {
		return ConnectTarget{}, errors.New("unsupported or malformed connect URI version/path")
	}
	id, err := peer.Decode(segments[1])
	if err != nil {
		return ConnectTarget{}, fmt.Errorf("invalid Peer ID in connect URI: %w", err)
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ConnectTarget{}, fmt.Errorf("invalid connect URI query: %w", err)
	}
	for key := range query {
		if key != "addr" && key != "transport" {
			return ConnectTarget{}, fmt.Errorf("unsupported connect URI parameter %q", key)
		}
	}
	if transports := query["transport"]; len(transports) != 1 || transports[0] != "auto" {
		return ConnectTarget{}, errors.New("connect URI transport must be auto")
	}
	addresses := query["addr"]
	if len(addresses) == 0 || len(addresses) > ConnectURIMaxAddresses {
		return ConnectTarget{}, fmt.Errorf("connect URI must contain 1 to %d addresses", ConnectURIMaxAddresses)
	}
	seen := make(map[string]struct{}, len(addresses))
	for _, address := range addresses {
		if len(address) == 0 || len(address) > connectAddressMaxBytes || strings.TrimSpace(address) != address {
			return ConnectTarget{}, errors.New("connect URI contains an empty, oversized, or malformed address")
		}
		ma, err := multiaddr.NewMultiaddr(address)
		if err != nil {
			return ConnectTarget{}, fmt.Errorf("invalid connect URI address: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(ma)
		if err != nil || info.ID != id || len(info.Addrs) == 0 {
			return ConnectTarget{}, errors.New("connect URI address Peer ID does not match the invitation Peer ID")
		}
		if len(FilterPortableEntryPoints([]string{address})) != 1 {
			return ConnectTarget{}, errors.New("connect URI address is not an allowed portable TCP, QUIC, or Relay endpoint")
		}
		if _, exists := seen[address]; exists {
			return ConnectTarget{}, errors.New("connect URI contains duplicate addresses")
		}
		seen[address] = struct{}{}
	}
	return ConnectTarget{PeerID: id, Addresses: slices.Clone(addresses), URI: true}, nil
}
