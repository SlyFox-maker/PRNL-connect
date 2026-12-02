// Package coordination implements authenticated, short-lived direct connection coordination.
package coordination

import (
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	MaxCandidatesPerPeer = 12
	MaxCandidateLifetime = 5 * time.Minute
	MinCandidateLifetime = time.Second
	maxPeerCandidateSets = 256
)

// CandidatePolicy controls explicitly scoped local and diagnostic candidates.
// Production defaults allow only publicly routable addresses.
type CandidatePolicy struct {
	AllowLoopback          bool
	AllowPrivate           bool
	AllowedLocalIPv6Ranges []netip.Prefix
}

func localCandidatePolicy(allowLocal bool) CandidatePolicy {
	return CandidatePolicy{AllowLoopback: allowLocal, AllowPrivate: allowLocal}
}

// CandidateDiagnostics records why local address candidates were omitted.
// Reasons are bounded and contain validation categories, not raw addresses.
type CandidateDiagnostics struct {
	Accepted  int       `json:"accepted"`
	Rejected  int       `json:"rejected"`
	Reasons   []string  `json:"reasons,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type CandidateSource string

const (
	SourceLocal    CandidateSource = "local"
	SourceObserved CandidateSource = "observed"
	SourceSTUN     CandidateSource = "stun"
	SourceVerified CandidateSource = "verified"
	SourceRelay    CandidateSource = "relay"
)

// Candidate is a bounded dial hint. Its verification field is descriptive and
// never replaces libp2p authentication of a resulting connection.
type Candidate struct {
	PeerID            string          `json:"peer_id"`
	Transport         string          `json:"transport"`
	Address           string          `json:"multiaddress"`
	Family            string          `json:"family"`
	Source            CandidateSource `json:"source"`
	Priority          uint8           `json:"priority"`
	ObservedAt        time.Time       `json:"observed_at"`
	TTLMillis         uint32          `json:"ttl_ms"`
	Verification      string          `json:"verification"`
	SocketID          string          `json:"socket_id,omitempty"`
	SocketGeneration  uint64          `json:"socket_generation,omitempty"`
	NetworkGeneration uint64          `json:"-"`
	ReceivedAt        time.Time       `json:"-"`
	ExpiresAt         time.Time       `json:"-"`
}

func ValidateCandidate(candidate Candidate, expected peer.ID, allowLocal bool) error {
	return ValidateCandidateWithPolicy(candidate, expected, localCandidatePolicy(allowLocal))
}

func ValidateCandidateWithPolicy(candidate Candidate, expected peer.ID, policy CandidatePolicy) error {
	if expected == "" || candidate.PeerID != expected.String() {
		return errors.New("candidate Peer ID does not match its offer")
	}
	if candidate.TTLMillis < uint32(MinCandidateLifetime/time.Millisecond) || candidate.TTLMillis > uint32(MaxCandidateLifetime/time.Millisecond) {
		return errors.New("candidate TTL is outside supported limits")
	}
	if candidate.Priority > 100 || candidate.ObservedAt.IsZero() {
		return errors.New("candidate metadata is invalid")
	}
	switch candidate.Source {
	case SourceLocal, SourceObserved, SourceSTUN, SourceVerified, SourceRelay:
	default:
		return errors.New("candidate source is unsupported")
	}
	if candidate.Verification != "unverified" && candidate.Verification != "verified" {
		return errors.New("candidate verification status is invalid")
	}
	if len(candidate.Address) == 0 || len(candidate.Address) > 512 {
		return errors.New("candidate address is invalid")
	}
	address, err := multiaddr.NewMultiaddr(candidate.Address)
	if err != nil {
		return fmt.Errorf("invalid candidate multiaddress: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil || info.ID != expected || len(info.Addrs) != 1 {
		return errors.New("candidate multiaddress must end in the offered Peer ID")
	}
	base := info.Addrs[0]
	if candidate.Transport == "quic-v1" {
		if _, err := base.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
			return errors.New("relay path cannot be used as a direct QUIC candidate")
		}
		port, err := base.ValueForProtocol(multiaddr.P_UDP)
		if err != nil {
			return errors.New("QUIC candidate must use UDP")
		}
		var portNumber int
		if _, err := fmt.Sscanf(port, "%d", &portNumber); err != nil || portNumber < 1 || portNumber > 65535 {
			return errors.New("QUIC candidate UDP port is invalid")
		}
		if _, err := base.ValueForProtocol(multiaddr.P_QUIC_V1); err != nil {
			return errors.New("candidate does not identify QUIC v1")
		}
		if candidate.SocketID == "" || candidate.SocketGeneration == 0 {
			return errors.New("QUIC candidate is not bound to a local socket generation")
		}
	} else if candidate.Transport == "relay-v2" {
		if _, err := base.ValueForProtocol(multiaddr.P_CIRCUIT); err != nil || candidate.Source != SourceRelay {
			return errors.New("relay candidate is not a Circuit Relay path")
		}
	} else {
		return errors.New("unsupported coordination transport")
	}
	if candidate.Family != "ipv4" && candidate.Family != "ipv6" {
		return errors.New("candidate address family is invalid")
	}
	if candidate.Transport == "quic-v1" {
		var raw string
		if raw, err = base.ValueForProtocol(multiaddr.P_IP4); err == nil {
			ip, parseErr := netip.ParseAddr(raw)
			if parseErr != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || candidate.Family != "ipv4" {
				return errors.New("IPv4 candidate is not permitted by local candidate policy")
			}
			if err := candidateIPPolicyError(ip, base, candidate.Source, policy); err != nil {
				return err
			}
		} else if raw, err = base.ValueForProtocol(multiaddr.P_IP6); err == nil {
			ip, parseErr := netip.ParseAddr(raw)
			if parseErr != nil || !ip.Is6() || ip.Is4In6() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || candidate.Family != "ipv6" {
				return errors.New("IPv6 candidate is not permitted by local candidate policy")
			}
			if err := candidateIPPolicyError(ip, base, candidate.Source, policy); err != nil {
				return err
			}
		} else {
			return errors.New("QUIC candidate must use an IP literal")
		}
	}
	return nil
}

func candidateIPPolicyError(ip netip.Addr, address multiaddr.Multiaddr, source CandidateSource, policy CandidatePolicy) error {
	if ip.IsLoopback() {
		if !policy.AllowLoopback {
			return errors.New("loopback candidate rejected; enable -relay-diagnostic for an explicit loopback test")
		}
		return nil
	}
	if manet.IsPrivateAddr(address) {
		if policy.AllowPrivate {
			return nil
		}
		// ULA candidates are useful between peers on the same IPv6 LAN. Permit
		// them only when the address falls within a locally observed ULA prefix;
		// this does not authorize arbitrary private-network dialing.
		if ip.Is6() && !ip.Is4In6() && source != SourceSTUN && source != SourceRelay {
			for _, prefix := range policy.AllowedLocalIPv6Ranges {
				if prefix.IsValid() && prefix.Addr().Is6() && !prefix.Addr().Is4In6() && prefix.Contains(ip) {
					return nil
				}
			}
		}
		return errors.New("private candidate rejected; private addresses require a matching local IPv6 prefix or -stun-diagnostic")
	}
	if !ip.IsGlobalUnicast() {
		return errors.New("candidate address is not a global unicast IP")
	}
	if ip.Is6() && !netpolicy.IsPublicIPv6(ip) {
		return errors.New("IPv6 candidate is in a special-purpose or non-global range")
	}
	if !manet.IsPublicAddr(address) {
		return errors.New("candidate address is in a non-public or special-use range")
	}
	return nil
}

func isConnected(state network.Connectedness) bool {
	return state == network.Connected || state == network.Limited
}

// CandidateManager stores only bounded, expiring peer-specific hints.
type CandidateManager struct {
	mu          sync.RWMutex
	byPeer      map[peer.ID][]Candidate
	diagnostics map[peer.ID]CandidateDiagnostics
}

func NewCandidateManager() *CandidateManager {
	return &CandidateManager{byPeer: make(map[peer.ID][]Candidate), diagnostics: make(map[peer.ID]CandidateDiagnostics)}
}

// Replace installs a fresh candidate set. Expiry is based on local receipt
// time, never on a remote participant's wall clock.
func (m *CandidateManager) Replace(id peer.ID, candidates []Candidate, received time.Time, allowLocal bool) error {
	return m.ReplaceWithPolicy(id, candidates, received, localCandidatePolicy(allowLocal))
}

func (m *CandidateManager) ReplaceWithPolicy(id peer.ID, candidates []Candidate, received time.Time, policy CandidatePolicy) error {
	if id == "" || len(candidates) > MaxCandidatesPerPeer {
		return errors.New("candidate set is invalid or too large")
	}
	validated := make([]Candidate, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if err := ValidateCandidateWithPolicy(candidate, id, policy); err != nil {
			return err
		}
		key := candidate.Transport + "\x00" + candidate.Address + "\x00" + string(candidate.Source)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		candidate.ReceivedAt = received
		candidate.ExpiresAt = received.Add(time.Duration(candidate.TTLMillis) * time.Millisecond)
		validated = append(validated, candidate)
	}
	sort.Slice(validated, func(i, j int) bool {
		if validated[i].Priority != validated[j].Priority {
			return validated[i].Priority > validated[j].Priority
		}
		if validated[i].Transport != validated[j].Transport {
			return validated[i].Transport < validated[j].Transport
		}
		return validated[i].Address < validated[j].Address
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byPeer[id]; !ok && len(m.byPeer) >= maxPeerCandidateSets {
		m.pruneLocked(received)
		if len(m.byPeer) >= maxPeerCandidateSets {
			return errors.New("candidate peer registry is full")
		}
	}
	m.byPeer[id] = validated
	return nil
}

// SetDiagnostics replaces the summary for one peer. The caller supplies
// sanitized validation reasons rather than raw addresses.
func (m *CandidateManager) SetDiagnostics(id peer.ID, accepted, rejected int, reasons []string, updated time.Time) {
	if id == "" {
		return
	}
	if len(reasons) > 8 {
		reasons = reasons[:8]
	}
	reasons = append([]string(nil), reasons...)
	if updated.IsZero() {
		updated = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.diagnostics[id]; !exists && len(m.diagnostics) >= maxPeerCandidateSets {
		m.pruneLocked(updated)
		if len(m.diagnostics) >= maxPeerCandidateSets {
			return
		}
	}
	if rejected < 0 {
		rejected = 0
	}
	m.diagnostics[id] = CandidateDiagnostics{Accepted: accepted, Rejected: rejected, Reasons: reasons, UpdatedAt: updated}
}

func (m *CandidateManager) Diagnostics(id peer.ID) CandidateDiagnostics {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d := m.diagnostics[id]
	d.Reasons = append([]string(nil), d.Reasons...)
	return d
}

func (m *CandidateManager) ForPeer(id peer.ID, now time.Time) []Candidate {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	return cloneCandidates(m.byPeer[id])
}

func (m *CandidateManager) Snapshot(now time.Time) []Candidate {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	var result []Candidate
	for _, candidates := range m.byPeer {
		result = append(result, candidates...)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].PeerID != result[j].PeerID {
			return result[i].PeerID < result[j].PeerID
		}
		if result[i].Priority != result[j].Priority {
			return result[i].Priority > result[j].Priority
		}
		return result[i].Address < result[j].Address
	})
	return result
}

func (m *CandidateManager) pruneLocked(now time.Time) {
	for id, candidates := range m.byPeer {
		fresh := candidates[:0]
		for _, candidate := range candidates {
			if candidate.ExpiresAt.After(now) {
				fresh = append(fresh, candidate)
			}
		}
		if len(fresh) == 0 {
			delete(m.byPeer, id)
		} else {
			m.byPeer[id] = fresh
		}
	}
	for id, diagnostics := range m.diagnostics {
		if now.Sub(diagnostics.UpdatedAt) > MaxCandidateLifetime {
			delete(m.diagnostics, id)
		}
	}
}

func cloneCandidates(candidates []Candidate) []Candidate {
	return append([]Candidate(nil), candidates...)
}
