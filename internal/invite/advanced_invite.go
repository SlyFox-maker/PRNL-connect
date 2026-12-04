package invite

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	AdvancedInviteSchema        = 2
	AdvancedInviteMaxCandidates = 16
	AdvancedInviteMaxBytes      = 8 << 10
	advancedAddressMaxBytes     = 1024
	AdvancedInviteLifetime      = 10 * time.Minute
	AdvancedCandidateMaxAge     = 24 * time.Hour
	advancedInviteClockSkew     = 2 * time.Minute
	advancedInviteDomain        = "PRNL CONNECT Advanced Invite v2\x00"
	advancedInviteScheme        = "prnlconnect"
	advancedInviteNetworkID     = "pornaul-main"
)

// AdvancedInvite is a signed, portable set of bounded connection hints. A
// valid signature authenticates the issuer's claims, not endpoint reachability.
type AdvancedInvite struct {
	SchemaVersion  int               `json:"schema"`
	NetworkID      string            `json:"network_id"`
	PeerID         string            `json:"peer_id"`
	PublicKey      string            `json:"public_key"`
	AppVersion     string            `json:"app_version"`
	Protocols      []string          `json:"protocols"`
	Transports     []string          `json:"transports"`
	Capabilities   []string          `json:"capabilities"`
	ProxyProtocols []string          `json:"proxy_protocols"`
	SessionID      string            `json:"session_id"`
	IssuedAt       int64             `json:"issued_at_unix_ms"`
	ExpiresAt      int64             `json:"expires_at_unix_ms"`
	NetworkEpoch   uint64            `json:"network_epoch,omitempty"`
	Candidates     []InviteCandidate `json:"candidates"`
	Signature      string            `json:"signature"`
}

// InviteCandidate retains the issuer's provenance and freshness claims. Those
// claims remain unverified at the receiver and are never reachability evidence.
type InviteCandidate struct {
	Multiaddr        string `json:"multiaddr"`
	Transport        string `json:"transport"`
	Family           string `json:"family"`
	Source           string `json:"source"`
	Claim            string `json:"claim"`
	ObservedAt       int64  `json:"observed_at_unix_ms"`
	ExpiresAt        int64  `json:"expires_at_unix_ms"`
	NetworkEpoch     uint64 `json:"network_epoch,omitempty"`
	SocketGeneration uint64 `json:"socket_generation,omitempty"`
}

type advancedInvitePayload struct {
	SchemaVersion  int               `json:"schema"`
	NetworkID      string            `json:"network_id"`
	PeerID         string            `json:"peer_id"`
	PublicKey      string            `json:"public_key"`
	AppVersion     string            `json:"app_version"`
	Protocols      []string          `json:"protocols"`
	Transports     []string          `json:"transports"`
	Capabilities   []string          `json:"capabilities"`
	ProxyProtocols []string          `json:"proxy_protocols"`
	SessionID      string            `json:"session_id"`
	IssuedAt       int64             `json:"issued_at_unix_ms"`
	ExpiresAt      int64             `json:"expires_at_unix_ms"`
	NetworkEpoch   uint64            `json:"network_epoch,omitempty"`
	Candidates     []InviteCandidate `json:"candidates"`
}

func (i AdvancedInvite) payload() advancedInvitePayload {
	return advancedInvitePayload{
		SchemaVersion: i.SchemaVersion, NetworkID: i.NetworkID, PeerID: i.PeerID,
		PublicKey: i.PublicKey, AppVersion: i.AppVersion, Protocols: i.Protocols,
		Transports: i.Transports, Capabilities: i.Capabilities, ProxyProtocols: i.ProxyProtocols,
		SessionID: i.SessionID, IssuedAt: i.IssuedAt, ExpiresAt: i.ExpiresAt,
		NetworkEpoch: i.NetworkEpoch, Candidates: i.Candidates,
	}
}

// NewAdvancedInvite signs a canonical v2 payload using the persistent
// libp2p identity supplied by the caller.
func NewAdvancedInvite(key libcrypto.PrivKey, appVersion string, protocols, transports, capabilities, proxyProtocols []string, networkEpoch uint64, candidates []InviteCandidate, now time.Time) (AdvancedInvite, error) {
	if key == nil {
		return AdvancedInvite{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if len(candidates) == 0 || len(candidates) > AdvancedInviteMaxCandidates {
		return AdvancedInvite{}, fmt.Errorf("advanced invite requires 1 to %d candidates", AdvancedInviteMaxCandidates)
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return AdvancedInvite{}, fmt.Errorf("marshal identity public key: %w", err)
	}
	id, err := peer.IDFromPublicKey(key.GetPublic())
	if err != nil {
		return AdvancedInvite{}, fmt.Errorf("derive invite Peer ID: %w", err)
	}
	session := make([]byte, 16)
	if _, err := rand.Read(session); err != nil {
		return AdvancedInvite{}, fmt.Errorf("generate invite session ID: %w", err)
	}
	invite := AdvancedInvite{
		SchemaVersion: AdvancedInviteSchema, NetworkID: advancedInviteNetworkID, PeerID: id.String(),
		PublicKey: base64.RawURLEncoding.EncodeToString(publicKey), AppVersion: appVersion,
		Protocols: sortedUnique(protocols), Transports: sortedUnique(transports),
		Capabilities: sortedUnique(capabilities), ProxyProtocols: sortedUnique(proxyProtocols),
		SessionID: hex.EncodeToString(session), IssuedAt: now.UnixMilli(),
		ExpiresAt: now.Add(AdvancedInviteLifetime).UnixMilli(), NetworkEpoch: networkEpoch,
		Candidates: canonicalCandidates(candidates),
	}
	if err := validateAdvancedInvite(invite, now, false); err != nil {
		return AdvancedInvite{}, err
	}
	message, err := invite.signingBytes()
	if err != nil {
		return AdvancedInvite{}, err
	}
	signature, err := key.Sign(message)
	if err != nil {
		return AdvancedInvite{}, fmt.Errorf("sign advanced invite: %w", err)
	}
	invite.Signature = base64.RawURLEncoding.EncodeToString(signature)
	return invite, nil
}

// VerifyAdvancedInvite validates schema, issuer-key binding, signature,
// invitation lifetime, and the bounded public-address candidate policy.
func VerifyAdvancedInvite(invite AdvancedInvite, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := validateAdvancedInvite(invite, now, true); err != nil {
		return err
	}
	publicKeyBytes, err := base64.RawURLEncoding.DecodeString(invite.PublicKey)
	if err != nil {
		return errors.New("invalid advanced invite public key encoding")
	}
	if base64.RawURLEncoding.EncodeToString(publicKeyBytes) != invite.PublicKey {
		return errors.New("non-canonical advanced invite public key encoding")
	}
	publicKey, err := libcrypto.UnmarshalPublicKey(publicKeyBytes)
	if err != nil {
		return fmt.Errorf("invalid advanced invite public key: %w", err)
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil || id.String() != invite.PeerID {
		return errors.New("advanced invite public key does not match its Peer ID")
	}
	signature, err := base64.RawURLEncoding.DecodeString(invite.Signature)
	if err != nil {
		return errors.New("invalid advanced invite signature encoding")
	}
	if base64.RawURLEncoding.EncodeToString(signature) != invite.Signature {
		return errors.New("non-canonical advanced invite signature encoding")
	}
	message, err := invite.signingBytes()
	if err != nil {
		return err
	}
	valid, err := publicKey.Verify(message, signature)
	if err != nil || !valid {
		return errors.New("advanced invite signature is invalid")
	}
	return nil
}

func (i AdvancedInvite) signingBytes() ([]byte, error) {
	payload, err := json.Marshal(i.payload())
	if err != nil {
		return nil, fmt.Errorf("canonicalize advanced invite: %w", err)
	}
	return append([]byte(advancedInviteDomain), payload...), nil
}

func validateAdvancedInvite(i AdvancedInvite, now time.Time, checkExpiry bool) error {
	if i.SchemaVersion != AdvancedInviteSchema {
		return fmt.Errorf("unsupported advanced invite schema %d", i.SchemaVersion)
	}
	if i.NetworkID != advancedInviteNetworkID {
		return errors.New("advanced invite belongs to an incompatible Pornaul network")
	}
	id, err := peer.Decode(i.PeerID)
	if err != nil || id.String() != i.PeerID {
		return errors.New("invalid Peer ID in advanced invite")
	}
	if len(i.PublicKey) == 0 || len(i.PublicKey) > 512 || len(i.AppVersion) == 0 || len(i.AppVersion) > 64 || strings.ContainsFunc(i.AppVersion, unicode.IsControl) {
		return errors.New("advanced invite identity metadata is missing or oversized")
	}
	if i.Protocols == nil || i.Transports == nil || i.Capabilities == nil || i.ProxyProtocols == nil {
		return errors.New("advanced invite metadata lists must be JSON arrays")
	}
	if len(i.SessionID) != 32 {
		return errors.New("advanced invite session ID must contain 128 random bits")
	}
	if _, err := hex.DecodeString(i.SessionID); err != nil || strings.ToLower(i.SessionID) != i.SessionID {
		return errors.New("invalid advanced invite session ID")
	}
	if i.IssuedAt <= 0 || i.ExpiresAt <= i.IssuedAt || i.ExpiresAt-i.IssuedAt > AdvancedInviteLifetime.Milliseconds() {
		return errors.New("advanced invite has an invalid issue or expiry time")
	}
	issued := time.UnixMilli(i.IssuedAt)
	expires := time.UnixMilli(i.ExpiresAt)
	if issued.After(now.Add(advancedInviteClockSkew)) {
		return fmt.Errorf("%w: advanced invite issue time is too far in the future", ErrIssuedInFuture)
	}
	if checkExpiry {
		if now.Before(issued.Add(-advancedInviteClockSkew)) {
			return fmt.Errorf("%w: local clock is too far behind the advanced invite issue time", ErrClockUncertain)
		}
		if !now.Before(expires) {
			return fmt.Errorf("%w: advanced invite has expired", ErrInviteExpired)
		}
	}
	for _, list := range [][]string{i.Protocols, i.Transports, i.Capabilities, i.ProxyProtocols} {
		if len(list) > 32 {
			return errors.New("advanced invite metadata list exceeds its limit")
		}
		for index, item := range list {
			if item == "" || len(item) > 128 || strings.TrimSpace(item) != item || strings.ContainsFunc(item, unicode.IsControl) || (index > 0 && list[index-1] >= item) {
				return errors.New("advanced invite metadata must contain sorted, unique bounded values")
			}
		}
	}
	if len(i.Candidates) == 0 || len(i.Candidates) > AdvancedInviteMaxCandidates {
		return fmt.Errorf("advanced invite must contain 1 to %d candidates", AdvancedInviteMaxCandidates)
	}
	seen := make(map[string]struct{}, len(i.Candidates))
	for index, candidate := range i.Candidates {
		if err := validateInviteCandidate(candidate, id, issued, expires, now, checkExpiry); err != nil {
			return err
		}
		if index > 0 && compareCandidate(i.Candidates[index-1], candidate) > 0 {
			return errors.New("advanced invite candidates are not in canonical priority order")
		}
		if _, ok := seen[candidate.Multiaddr]; ok {
			return errors.New("advanced invite contains duplicate candidates")
		}
		seen[candidate.Multiaddr] = struct{}{}
	}
	if checkExpiry && (i.Signature == "" || len(i.Signature) > 512) {
		return errors.New("advanced invite signature is missing or oversized")
	}
	return nil
}

func validateInviteCandidate(c InviteCandidate, target peer.ID, issued, inviteExpiry, now time.Time, checkExpiry bool) error {
	if len(c.Multiaddr) == 0 || len(c.Multiaddr) > advancedAddressMaxBytes || strings.TrimSpace(c.Multiaddr) != c.Multiaddr {
		return errors.New("advanced invite contains an empty or oversized candidate")
	}
	address, err := multiaddr.NewMultiaddr(c.Multiaddr)
	if err != nil {
		return fmt.Errorf("invalid advanced invite candidate: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil || info.ID != target || len(info.Addrs) != 1 {
		return errors.New("advanced invite candidate Peer ID does not match the issuer")
	}
	base := info.Addrs[0]
	family := ""
	if raw, err := base.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, parseErr := netip.ParseAddr(raw)
		if parseErr != nil || !ip.Is4() {
			return errors.New("invalid IPv4 candidate")
		}
		family = "ipv4"
	} else if raw, err := base.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, parseErr := netip.ParseAddr(raw)
		if parseErr != nil || !netpolicy.IsPublicIPv6(ip) {
			return errors.New("advanced invite contains a non-public IPv6 candidate")
		}
		family = "ipv6"
	} else {
		return errors.New("advanced invite candidates must use literal public IP addresses")
	}
	if c.Family != family {
		return errors.New("advanced invite candidate address family does not match its multiaddress")
	}
	if c.Transport != "tcp" && c.Transport != "quic-v1" && c.Transport != "relay-v2" {
		return fmt.Errorf("unsupported advanced invite transport %q", c.Transport)
	}
	if c.Source != "listener" && c.Source != "autonat" && c.Source != "identify" && c.Source != "peer-assisted" && c.Source != "distributed-stun" && c.Source != "external-stun" && c.Source != "port-mapping" && c.Source != "relay-reservation" && c.Source != "authenticated-history" {
		return fmt.Errorf("unsupported advanced invite candidate source %q", c.Source)
	}
	if c.Claim != "confirmed-for-address" && c.Claim != "observed-unverified" && c.Claim != "mapped-unverified" && c.Claim != "active-relay-unverified" && c.Claim != "historical-authenticated" {
		return fmt.Errorf("unsupported advanced invite candidate claim %q", c.Claim)
	}
	wantClaim := map[string]string{
		"listener": "observed-unverified", "autonat": "confirmed-for-address",
		"identify": "observed-unverified", "peer-assisted": "observed-unverified", "distributed-stun": "observed-unverified",
		"external-stun": "observed-unverified",
		"port-mapping":  "mapped-unverified", "relay-reservation": "active-relay-unverified",
		"authenticated-history": "historical-authenticated",
	}[c.Source]
	if wantClaim != c.Claim {
		return errors.New("advanced invite candidate source and verification claim conflict")
	}
	if c.Transport == "relay-v2" {
		if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err != nil || c.Source != "relay-reservation" {
			return errors.New("relay candidate must be a current relay reservation path")
		}
		relayBase := publicRelayBase(address)
		if relayBase == nil || !validPublicTransportPort(relayBase) {
			return errors.New("relay candidate does not use a public relay endpoint")
		}
	} else {
		if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
			return errors.New("direct candidate cannot contain a relay circuit")
		}
		tcpErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_TCP); return err }()
		udpErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_UDP); return err }()
		quicErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_QUIC_V1); return err }()
		if c.Transport == "tcp" && (tcpErr != nil || udpErr == nil || quicErr == nil) {
			return errors.New("TCP candidate transport does not match its multiaddress")
		}
		if c.Transport == "quic-v1" && (quicErr != nil || udpErr != nil || tcpErr == nil) {
			return errors.New("QUIC candidate transport does not match its multiaddress")
		}
		if !validPublicTransportPort(base) || !netpolicy.IsPublicMultiaddr(base) {
			return errors.New("advanced invite candidate is outside the public address policy")
		}
	}
	if c.ObservedAt <= 0 || c.ExpiresAt <= c.ObservedAt || c.ExpiresAt > inviteExpiry.UnixMilli() || c.ExpiresAt-c.ObservedAt > AdvancedCandidateMaxAge.Milliseconds() {
		return errors.New("advanced invite candidate has invalid freshness limits")
	}
	observed := time.UnixMilli(c.ObservedAt)
	if observed.After(issued.Add(advancedInviteClockSkew)) {
		return errors.New("candidate observation is newer than the invite issue time")
	}
	if checkExpiry {
		if observed.After(now.Add(advancedInviteClockSkew)) {
			return fmt.Errorf("%w: candidate observation time is too far in the future", ErrIssuedInFuture)
		}
	}
	return nil
}

func publicRelayBase(address multiaddr.Multiaddr) multiaddr.Multiaddr {
	beforeCircuit := strings.SplitN(address.String(), "/p2p-circuit", 2)[0]
	peerIndex := strings.LastIndex(beforeCircuit, "/p2p/")
	if peerIndex < 0 {
		return nil
	}
	base, err := multiaddr.NewMultiaddr(beforeCircuit[:peerIndex])
	if err != nil {
		return nil
	}
	if !netpolicy.IsPublicMultiaddr(base) {
		return nil
	}
	tcpErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_TCP); return err }()
	udpErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_UDP); return err }()
	quicErr := func() error { _, err := base.ValueForProtocol(multiaddr.P_QUIC_V1); return err }()
	isTCP := tcpErr == nil && udpErr != nil && quicErr != nil
	isQUIC := tcpErr != nil && udpErr == nil && quicErr == nil
	if !isTCP && !isQUIC {
		return nil
	}
	return base
}

func validPublicTransportPort(address multiaddr.Multiaddr) bool {
	port, err := address.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		port, err = address.ValueForProtocol(multiaddr.P_UDP)
	}
	if err != nil {
		return false
	}
	value, err := strconv.ParseUint(port, 10, 16)
	return err == nil && value > 0
}

// UsableCandidates returns only candidates whose signed lifetime has not
// expired. It does not change their observation time or upgrade their trust.
func (i AdvancedInvite) UsableCandidates(now time.Time) []InviteCandidate {
	if now.IsZero() {
		now = time.Now()
	}
	if i.ExpiresAt <= now.UnixMilli() {
		return nil
	}
	result := make([]InviteCandidate, 0, len(i.Candidates))
	for _, candidate := range i.Candidates {
		if candidate.ExpiresAt > now.UnixMilli() && !time.UnixMilli(candidate.ObservedAt).After(now.Add(advancedInviteClockSkew)) {
			result = append(result, candidate)
		}
	}
	return result
}

func (i AdvancedInvite) UsableAddresses(now time.Time) []string {
	candidates := i.UsableCandidates(now)
	addresses := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		addresses = append(addresses, candidate.Multiaddr)
	}
	return addresses
}

// FormatAdvancedInviteURI serializes the signed envelope as canonical JSON,
// then base64url encodes it without padding in the v2 URI path.
func FormatAdvancedInviteURI(invite AdvancedInvite) (string, error) {
	if err := VerifyAdvancedInvite(invite, time.UnixMilli(invite.IssuedAt)); err != nil {
		return "", err
	}
	body, err := json.Marshal(invite)
	if err != nil {
		return "", fmt.Errorf("encode advanced invite: %w", err)
	}
	uri := advancedInviteScheme + "://invite/v2/" + base64.RawURLEncoding.EncodeToString(body)
	if len(uri) > AdvancedInviteMaxBytes {
		return "", fmt.Errorf("advanced invite URI exceeds %d bytes", AdvancedInviteMaxBytes)
	}
	return uri, nil
}

// ParseAdvancedInviteURI decodes a bounded canonical v2 envelope and verifies
// identity binding, signature, network, expiry, and each candidate.
func ParseAdvancedInviteURI(raw string, now time.Time) (AdvancedInvite, error) {
	if len(raw) == 0 || len(raw) > AdvancedInviteMaxBytes || strings.TrimSpace(raw) != raw {
		return AdvancedInvite{}, fmt.Errorf("advanced invite URI must be between 1 and %d bytes", AdvancedInviteMaxBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return AdvancedInvite{}, fmt.Errorf("parse advanced invite URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, advancedInviteScheme) || u.Host != "invite" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.RawPath != "" || !strings.HasPrefix(u.Path, "/v2/") {
		return AdvancedInvite{}, errors.New("expected prnlconnect://invite/v2/<signed-payload>")
	}
	encoded := strings.TrimPrefix(u.Path, "/v2/")
	if encoded == "" || strings.Contains(encoded, "/") {
		return AdvancedInvite{}, errors.New("malformed advanced invite payload path")
	}
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(body) > AdvancedInviteMaxBytes {
		return AdvancedInvite{}, errors.New("invalid or oversized advanced invite payload encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var invite AdvancedInvite
	if err := decoder.Decode(&invite); err != nil {
		return AdvancedInvite{}, fmt.Errorf("decode advanced invite: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return AdvancedInvite{}, errors.New("advanced invite contains trailing JSON data")
	}
	canonical, err := json.Marshal(invite)
	if err != nil || !bytes.Equal(canonical, body) {
		return AdvancedInvite{}, errors.New("advanced invite JSON is not in canonical form")
	}
	if err := VerifyAdvancedInvite(invite, now); err != nil {
		return AdvancedInvite{}, err
	}
	return invite, nil
}

func sortedUnique(values []string) []string {
	result := append([]string{}, values...)
	sort.Strings(result)
	return slices.Compact(result)
}

func canonicalCandidates(values []InviteCandidate) []InviteCandidate {
	result := slices.Clone(values)
	sort.Slice(result, func(i, j int) bool { return compareCandidate(result[i], result[j]) < 0 })
	return result
}

func compareCandidate(a, b InviteCandidate) int {
	rank := func(value InviteCandidate) int {
		switch value.Claim {
		case "confirmed-for-address":
			return 0
		case "mapped-unverified":
			return 1
		case "active-relay-unverified":
			return 2
		case "observed-unverified":
			return 3
		case "historical-authenticated":
			return 4
		default:
			return 5
		}
	}
	if delta := rank(a) - rank(b); delta != 0 {
		return delta
	}
	if a.ObservedAt != b.ObservedAt {
		if a.ObservedAt > b.ObservedAt {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.Multiaddr, b.Multiaddr)
}
