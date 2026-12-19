// Package node owns the lifecycle of the libp2p host and Pornaul peer discovery.
package node

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/connmgr"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	routingdiscovery "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	basichost "github.com/libp2p/go-libp2p/p2p/host/basic"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/networkclock"
	"github.com/pornaul/pornaul/internal/portmapping"
	"github.com/pornaul/pornaul/internal/stunservice"
)

const (
	// DHTProtocolPrefix keeps Pornaul routing isolated from Amino and other DHT networks.
	DHTProtocolPrefix = "/pornaul"
	// DiscoveryNamespace is the rendezvous namespace used by all Pornaul v0.2 peers.
	DiscoveryNamespace = "pornaul-v0.2"

	discoveryInterval        = 5 * time.Second
	operationTimeout         = 12 * time.Second
	discoveryAddrDebounce    = 15 * time.Second
	discoveryAddrMinInterval = 5 * time.Minute
)

// Options configures one Pornaul node.
type Options struct {
	ListenAddresses         []string
	WSSTLSCertFile          string
	WSSTLSKeyFile           string
	PortMappingMode         string
	STUNDiagnostic          bool
	Bootstrap               bool
	BootstrapPeer           string
	EntryPoints             []string
	Version                 string
	RegistryPath            string
	Relay                   bool
	RelayMode               string
	RelayLimits             RelayLimits
	RelayDiagnostic         bool
	ForceRelay              string
	BlockDirectPeer         string
	BlockOutboundDirectPeer string
	RelayOnlyPeer           string
	DisableHolePunching     bool
	HolePunchLocalTest      bool
	STUNMode                string
	ExternalSTUN            ExternalSTUNPolicy
	// ExternalSelfSTUNOnly restricts signed invitation candidates to this
	// disposable Connectivity Lab Core's fresh External STUN observations.
	// It is diagnostic input collection only; the Genesis planner is unchanged.
	ExternalSelfSTUNOnly bool
	LabSTUNProvider      string
	EnableLANDiscovery   bool
	CoordinationService  bool
	ClockSource          networkclock.Source
	// testConnectionGater adds restrictions for package-local integration tests.
	testConnectionGater connmgr.ConnectionGater
}

// Event describes a connection or discovery event for the CLI or a future local API.
type Event struct {
	At                        time.Time
	Kind                      string
	PeerID                    peer.ID
	NextHop                   peer.ID
	Connections               int
	RTT                       time.Duration
	Err                       error
	Roles                     []string
	Revision                  uint64
	Reachability              string
	ReachabilitySource        string
	IPv4Reachability          string
	IPv6Reachability          string
	NetworkState              string
	NetworkGeneration         uint64
	NetworkChangeReason       string
	NetworkChangeConfirmed    bool
	Coordination              *coordination.Session
	InteractiveSession        *invite.InteractiveSession
	PortMapping               *portmapping.Event
	ConnectionDetail          string
	CandidateSources          []string
	inspectorSessionID        string
	inspectorDirection        string
	inspectorTransport        string
	inspectorPath             string
	inspectorDialMode         string
	inspectorSocketGeneration uint64
}

// EventSummary is a bounded, credential-free diagnostic record for local
// operator tooling. It is never added to peer state propagation.
type EventSummary struct {
	At                time.Time                  `json:"at"`
	Kind              string                     `json:"kind"`
	PeerID            string                     `json:"peer_id,omitempty"`
	NextHop           string                     `json:"next_hop,omitempty"`
	ConnectionCount   int                        `json:"connection_count,omitempty"`
	RTTMillis         int64                      `json:"rtt_ms,omitempty"`
	Error             string                     `json:"error,omitempty"`
	ConnectionDetail  string                     `json:"connection_detail,omitempty"`
	CandidateSources  []string                   `json:"candidate_sources,omitempty"`
	NetworkGeneration uint64                     `json:"network_generation,omitempty"`
	Interactive       *invite.InteractiveSession `json:"interactive_session,omitempty"`
}

// PeerSummary is a read-only view of one peer known to the routing or connection layers.
type PeerSummary struct {
	PeerID             peer.ID
	Addresses          []string
	AddressDetails     []PeerAddressSummary
	ActivePaths        []string
	ActiveConnections  []PeerConnectionSummary
	Connected          bool
	ConnectionType     string
	DirectConnections  int
	RelayedConnections int
	UpgradeStatus      string
	Recovery           PeerRecoveryStatus
	Bootstrap          bool
	RTT                time.Duration
	LastActivity       time.Time
}

// PeerConnectionSummary contains facts about a currently authenticated local
// libp2p connection. SecurityProtocol is the negotiated ConnState ID when the
// transport exposes it; QUIC uses a descriptive implicit-TLS value because its
// ConnState omits that ID. It is not propagated to other peers.
type PeerConnectionSummary struct {
	ConnectionType   string
	Transport        string
	SecurityProtocol string
	Direction        string
	Opened           time.Time
	LocalAddress     string
	RemoteAddress    string
	Streams          int
	Limited          bool
}

// PeerAddressSummary labels a dial hint without treating it as a live path.
type PeerAddressSummary struct {
	Address string
	Status  string
	Source  string
}

// InteractiveCandidateDiagnostic is a local view of candidate claims attached
// to an Interactive Invite session. It is not shared with peers or persisted.
type InteractiveCandidateDiagnostic struct {
	SessionID         string
	Direction         string
	Side              string
	PeerID            string
	Address           string
	Transport         string
	Family            string
	Source            string
	Claim             string
	ObservedAt        time.Time
	ExpiresAt         time.Time
	Sequence          uint64
	NetworkGeneration uint64
	SocketGeneration  uint64
	Freshness         string
	FreshnessSource   string
}

// Snapshot contains point-in-time node and peer state for diagnostics and frontends.
type Snapshot struct {
	PeerID                    peer.ID
	ConfiguredListenAddresses []string
	ListenAddresses           []string // Compatibility alias for advertised host addresses.
	ListeningAddresses        []string // Actual active network listener addresses.
	DiscoveryMetadata         DiscoveryMetadataSnapshot
	TransportDiagnostics      []string
	ObservedExternalAddresses []ObservedExternalAddress
	AdvertisedAddresses       []AddressReachability // host.Addrs with local source and verification status.
	Mode                      string                // Display label for the startup role; DHTMode reports the DHT policy.
	BootstrapPeer             peer.ID
	BootstrapConnected        bool
	BootstrapError            string
	KnownPeers                []PeerSummary
	ConnectedPeers            int
	RoutingPeers              []peer.ID
	Roles                     []string
	BootstrapReady            bool
	Reachability              string
	IPv4Reachability          string
	IPv6Reachability          string
	ReachabilitySource        string
	ReachabilityChecked       time.Time
	AddressReachability       []AddressReachability
	Network                   NetworkStatus
	DHTMode                   string
	DHTServing                bool
	ControlReady              bool
	ControlRevision           uint64
	ControlRemoteStateCache   control.RemoteStateCacheSnapshot
	PeerRecords               []PeerRecord
	Neighbors                 []NeighborRecord
	Routes                    []RouteSummary
	Recovery                  RecoveryStatus
	Relay                     RelaySnapshot
	HolePunch                 HolePunchSnapshot
	STUN                      STUNSnapshot
	ExternalSTUN              ExternalSTUNSnapshot
	NATProfile                NATBehaviorProfile
	NATDiscovery              NATSelfDiscoveryReport
	PortMapping               portmapping.Snapshot
	STUNDiagnostic            bool
	Coordination              []coordination.Session
	CoordinationCoordinators  int
	CoordinationStats         coordination.Stats
	InteractiveSessions       []invite.InteractiveSession
	Clock                     networkclock.Snapshot
}

// RouteSummary is a route candidate with a status computed by the network core.
type RouteSummary struct {
	Route  RouteCandidate
	Status string // direct, relayed, candidate, stale, or unavailable
}

// Node wraps a libp2p host, its DHT, and its discovery workers.
type Node struct {
	host                  host.Host
	chat                  *chat.Service
	configuredListen      []string
	control               *control.Service
	dht                   *dht.IpfsDHT
	registry              *registry
	registryPath          string
	externalSelfSTUNOnly  bool
	registryLoadErr       error
	registrySave          chan struct{}
	syncQueue             chan syncRequest
	bootstrap             peer.ID
	ctx                   context.Context
	cancel                context.CancelFunc
	events                chan Event
	pingQueue             chan peer.ID
	notifier              *network.NotifyBundle
	workers               sync.WaitGroup
	discoveredMu          sync.Mutex
	discovered            map[peer.ID]discoveredPeerMetadata
	discoveredStats       discoveryMetadataCounters
	pingedMu              sync.Mutex
	pinged                map[peer.ID]struct{}
	stateMu               sync.RWMutex
	lastActivity          map[peer.ID]time.Time
	bootstrapError        string
	latencies             map[peer.ID]time.Duration
	isBootstrap           bool
	roleMu                sync.Mutex
	relayMode             atomic.Value // string: auto, enabled, or disabled
	relayLastSwitch       time.Time
	dhtMu                 sync.RWMutex
	closeOnce             sync.Once
	closeErr              error
	reachability          *reachabilityManager
	recoveryMu            sync.Mutex
	retries               map[peer.ID]retryState
	recoveryCancels       map[peer.ID]context.CancelFunc
	coordinationNegative  map[string]coordinatorRejectionState
	recoveryPolicy        *recoveryAddressPolicy
	recoveryStatus        RecoveryStatus
	recoveryWake          chan struct{}
	discoveryWake         chan struct{}
	relayPolicyWake       chan struct{}
	dialSem               chan struct{}
	networkMonitor        *networkChangeMonitor
	networkReady          chan struct{}
	networkReadyOnce      sync.Once
	relayMu               sync.RWMutex
	relayEventsReady      atomic.Bool
	relayStateObserved    atomic.Bool
	relayService          *relay.Relay
	relayStats            *relayServiceStats
	relayLimits           RelayLimits
	usedRelays            []string
	relayAddressState     []string
	relaySource           *relayCandidateSource
	forcedRelay           *forcedRelayState
	relayDiagnostic       bool
	testGate              *relayTestGater
	holePunch             *holePunchMonitor
	holePunchLocal        *holepunch.Service
	quicSockets           *sharedQUICManager
	stun                  *stunservice.Service
	stunUnavailable       string
	stunDiagnostic        bool
	stunMode              string
	stunMu                sync.RWMutex
	stunLocalSockets      []string
	stunObservations      map[string]STUNObservation
	stunBackoffs          map[string]stunProbeBackoff
	stunUpdated           time.Time
	stunProbeQueue        chan stunProbe
	natDiscoveryQueue     chan natHairpinProbe
	natDiscoveryMu        sync.RWMutex
	natHairpinBySocket    map[string]natHairpinObservation
	coordCandidates       *coordination.CandidateManager
	coordination          *coordination.Service
	coordinationV2        *coordination.V2Service
	interactiveMu         sync.Mutex
	interactiveV6AcceptMu sync.Mutex
	interactiveSessions   map[string]*interactiveSessionEntry
	interactiveStarted    map[string]time.Duration
	v3Runtime             *interactiveV3Runtime
	interactiveClosing    bool
	eventHistoryMu        sync.Mutex
	eventHistory          []EventSummary
	lanHintsMu            sync.Mutex
	lanHints              map[peer.ID]lanRecoveryHint
	lanDiscovery          mdns.Service
	portMapping           *portmapping.Manager
	externalSTUN          *externalSTUNState
	labSTUNProvider       string
	natProfiler           *natBehaviorProfiler
	clock                 *networkclock.Monitor
	clockObservationQueue chan peer.ID
	clockObservationMu    sync.Mutex
	clockObservationState map[peer.ID]clockObservationAttempt
	lateRelayRecoveryWake chan struct{}
	labTrace              *labTrace
	natInspector          *natInspectorRuntime
}

// Start creates a node without an explicitly configured bootstrap peer.
// It remains available for callers that used the v0.1 API.
func Start(key crypto.PrivKey, listenAddresses []string) (*Node, error) {
	return StartWithOptions(context.Background(), key, Options{ListenAddresses: listenAddresses})
}

// StartWithOptions creates a host, configures the Pornaul DHT, and starts discovery.
func StartWithOptions(parent context.Context, key crypto.PrivKey, options Options) (*Node, error) {
	if parent == nil {
		parent = context.Background()
	}
	if key == nil {
		return nil, fmt.Errorf("identity key is required")
	}
	if options.ExternalSelfSTUNOnly && options.Version != "connectivity-lab-external" {
		return nil, errors.New("External Self STUN-only candidate scope is restricted to disposable Connectivity Lab Cores")
	}
	if len(options.ListenAddresses) == 0 {
		return nil, fmt.Errorf("at least one listen address is required")
	}
	portMappingMode := options.PortMappingMode
	if portMappingMode == "" {
		portMappingMode = "disabled"
	}
	if portMappingMode != "enabled" && portMappingMode != "disabled" {
		return nil, fmt.Errorf("port mapping mode must be enabled or disabled")
	}
	limits := options.RelayLimits
	if limits == (RelayLimits{}) {
		limits = DefaultRelayLimits()
	}
	limits = limits.withDefaults()
	if err := limits.validate(); err != nil {
		return nil, err
	}
	mode := options.RelayMode
	if mode == "" {
		mode = "auto"
	}
	if options.Relay && mode == "disabled" {
		return nil, fmt.Errorf("Relay option conflicts with disabled Relay mode")
	}
	if options.Relay {
		mode = "enabled"
	}
	if mode != "auto" && mode != "enabled" && mode != "disabled" {
		return nil, fmt.Errorf("invalid relay mode %q", mode)
	}
	addresses := make([]multiaddr.Multiaddr, 0, len(options.ListenAddresses))
	for _, raw := range options.ListenAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return nil, fmt.Errorf("parse listen multiaddress %q: %w", raw, err)
		}
		addresses = append(addresses, address)
	}

	localID, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("derive local peer ID: %w", err)
	}
	addresses, err = normalizeWSSListenerAddresses(addresses, localID, options.WSSTLSCertFile != "" || options.WSSTLSKeyFile != "")
	if err != nil {
		return nil, fmt.Errorf("configure WSS listener identity: %w", err)
	}
	var bootstrapInfo *peer.AddrInfo
	if options.BootstrapPeer != "" {
		address, err := multiaddr.NewMultiaddr(options.BootstrapPeer)
		if err != nil {
			return nil, fmt.Errorf("parse bootstrap multiaddress: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil {
			return nil, fmt.Errorf("bootstrap address must include a peer ID: %w", err)
		}
		if info.ID == localID {
			return nil, fmt.Errorf("cannot connect to this node's own Peer ID (%s); choose another profile or bootstrap address", localID)
		}
		bootstrapInfo = info
	}
	entryPoints := make(map[peer.ID][]string)
	configuredPoints := append([]string(nil), options.EntryPoints...)
	if options.BootstrapPeer != "" && !slices.Contains(configuredPoints, options.BootstrapPeer) {
		configuredPoints = append(configuredPoints, options.BootstrapPeer)
	}
	if len(configuredPoints) > 32 {
		return nil, fmt.Errorf("at most 32 configured entry points are supported")
	}
	for _, raw := range configuredPoints {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return nil, fmt.Errorf("parse configured entry point: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil {
			return nil, fmt.Errorf("configured entry point must include /p2p/<peer-id>: %w", err)
		}
		if info.ID == localID {
			return nil, fmt.Errorf("configured entry point refers to this node's Peer ID")
		}
		record := PeerRecord{PeerID: info.ID.String(), Addresses: []string{raw}, LastSeen: time.Now()}
		if len(usableRecordAddresses(record, time.Now())) == 0 {
			return nil, fmt.Errorf("configured entry point has no usable IP address and port")
		}
		if !slices.Contains(entryPoints[info.ID], raw) {
			entryPoints[info.ID] = append(entryPoints[info.ID], raw)
		}
	}

	if !options.RelayDiagnostic && (options.ForceRelay != "" || options.BlockDirectPeer != "" || options.BlockOutboundDirectPeer != "" || options.RelayOnlyPeer != "") {
		return nil, fmt.Errorf("relay test options require diagnostic mode")
	}
	if options.HolePunchLocalTest && (!options.RelayDiagnostic || options.ForceRelay == "" || options.RelayOnlyPeer == "" || options.DisableHolePunching) {
		return nil, fmt.Errorf("local hole punching test requires a forced relay, relay-only gate, and enabled hole punching")
	}
	if options.HolePunchLocalTest {
		for _, address := range addresses {
			value, err := address.ValueForProtocol(multiaddr.P_IP4)
			if err != nil {
				value, err = address.ValueForProtocol(multiaddr.P_IP6)
			}
			ip, parseErr := netip.ParseAddr(value)
			if err != nil || parseErr != nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("local hole punching test requires loopback listen addresses")
			}
		}
	}
	var forcedInfo peer.AddrInfo
	var forcedBase multiaddr.Multiaddr
	if options.ForceRelay != "" {
		localID, err := peer.IDFromPrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("derive local peer ID: %w", err)
		}
		forcedInfo, forcedBase, err = validateForcedRelay(options.ForceRelay, localID)
		if err != nil {
			return nil, err
		}
	}
	var blocked peer.ID
	if options.BlockDirectPeer != "" {
		decoded, err := peer.Decode(options.BlockDirectPeer)
		if err != nil {
			return nil, fmt.Errorf("invalid blocked peer ID: %w", err)
		}
		blocked = decoded
	}
	var blockedOutboundDirect peer.ID
	if options.BlockOutboundDirectPeer != "" {
		decoded, err := peer.Decode(options.BlockOutboundDirectPeer)
		if err != nil {
			return nil, fmt.Errorf("invalid outbound-direct-blocked peer ID: %w", err)
		}
		blockedOutboundDirect = decoded
	}
	var only peer.ID
	if options.RelayOnlyPeer != "" {
		decoded, err := peer.Decode(options.RelayOnlyPeer)
		if err != nil {
			return nil, fmt.Errorf("invalid relay-only peer ID: %w", err)
		}
		only = decoded
		if options.ForceRelay != "" && only != forcedInfo.ID {
			return nil, fmt.Errorf("-relay-only must name the peer in -relay-force")
		}
	}
	stunMode := options.STUNMode
	if stunMode == "" {
		stunMode = "auto"
	}
	if stunMode != "auto" && stunMode != "enabled" && stunMode != "disabled" {
		return nil, fmt.Errorf("STUN mode must be auto, enabled, or disabled")
	}
	externalSTUN, err := newExternalSTUNState(options.ExternalSTUN)
	if err != nil {
		return nil, err
	}
	labSTUNProvider, err := validateRuntimeSTUNConfig(options.LabSTUNProvider, options.ExternalSTUN)
	if err != nil {
		return nil, err
	}
	dialTrace, err := newLabTrace()
	if err != nil {
		return nil, err
	}
	traceTransferred := false
	defer func() {
		if !traceTransferred && dialTrace != nil {
			_ = dialTrace.Close()
		}
	}()
	source := &relayCandidateSource{}
	quicSockets := &sharedQUICManager{}
	recoveryPolicy := &recoveryAddressPolicy{diagnostic: options.RelayDiagnostic || options.STUNDiagnostic}
	ctx, cancel := context.WithCancel(parent)
	contextTransferred := false
	defer func() {
		if !contextTransferred {
			cancel()
		}
	}()
	// Enable libp2p's bounded AutoNAT v1 dial-back service as well as the v2
	// service. The default service rate limits remain in effect.
	swarmOptions := []libp2pswarm.Option{libp2pswarm.WithDialRanker(recoveryPolicy.rank)}
	if dialTrace != nil {
		swarmOptions = append(swarmOptions, libp2pswarm.WithMetricsTracer(dialTrace))
	}
	hostOptions := []libp2p.Option{libp2p.Identity(key), libp2p.ListenAddrs(addresses...), libp2p.Ping(true), libp2p.EnableAutoNATv2(), libp2p.EnableNATService(), libp2p.QUICReuse(quicSockets.constructor), libp2p.SwarmOpts(swarmOptions...), libp2p.EnableAutoRelayWithPeerSource(source.peers, autorelay.WithNumRelays(2), autorelay.WithMinCandidates(1), autorelay.WithMaxCandidates(8), autorelay.WithBootDelay(0), autorelay.WithBackoff(relayCandidateRetryDelay), autorelay.WithMinInterval(5*time.Second)),
		// Security order applies to connections using libp2p's transport upgrader.
		// QUIC performs its own TLS 1.3 handshake and is not changed by this order.
		libp2p.Security(noise.ID, noise.New), libp2p.Security(libp2ptls.ID, libp2ptls.New)}
	wssOptions, err := wssTransportOptions(addresses, key, options.WSSTLSCertFile, options.WSSTLSKeyFile)
	if err != nil {
		return nil, err
	}
	hostOptions = append(hostOptions, wssOptions...)
	var portMappingManager *portmapping.Manager
	if portMappingMode == "enabled" {
		hostOptions = append(hostOptions, libp2p.NATManager(func(network network.Network) basichost.NATManager {
			portMappingManager = portmapping.New(ctx, network, portmapping.DiscoverDefaultGateway)
			return portMappingManager
		}))
	}
	var testGate *relayTestGater
	if blocked != "" || blockedOutboundDirect != "" || only != "" {
		testGate = &relayTestGater{blocked: blocked, blockedOutboundDirect: blockedOutboundDirect, only: only}
	}
	var addressGater connmgr.ConnectionGater = recoveryPolicy
	if testGate != nil {
		addressGater = recoveryGaterChain{testGate, recoveryPolicy}
	}
	if options.testConnectionGater != nil {
		addressGater = recoveryGaterChain{addressGater, options.testConnectionGater}
	}
	hostOptions = append(hostOptions, libp2p.ConnectionGater(addressGater))
	var hpGate *relayTestGater
	if options.HolePunchLocalTest {
		hpGate = testGate
	}
	hpMonitor := newHolePunchMonitor(!options.DisableHolePunching, options.HolePunchLocalTest, hpGate)
	if !options.DisableHolePunching && !options.HolePunchLocalTest {
		hostOptions = append(hostOptions, libp2p.EnableHolePunching(holepunch.WithTracer(hpMonitor)))
	}
	h, err := libp2p.New(hostOptions...)
	if err != nil {
		if portMappingManager != nil {
			_ = portMappingManager.Close()
		}
		return nil, fmt.Errorf("start libp2p host: %w", err)
	}
	cleanupHost := true
	defer func() {
		if cleanupHost {
			cancel()
			if portMappingManager != nil {
				_ = portMappingManager.Close()
			}
			_ = h.Close()
		}
	}()

	dhtOptions := []dht.Option{
		dht.ProtocolPrefix(protocol.ID(DHTProtocolPrefix)),
		dht.Mode(dht.ModeAutoServer),
	}
	pornaulDHT, err := dht.New(h, dhtOptions...)
	if err != nil {
		return nil, fmt.Errorf("create Pornaul DHT: %w", err)
	}

	n := &Node{
		host:                  h,
		externalSelfSTUNOnly:  options.ExternalSelfSTUNOnly,
		configuredListen:      slices.Clone(options.ListenAddresses),
		dht:                   pornaulDHT,
		ctx:                   ctx,
		cancel:                cancel,
		events:                make(chan Event, 128),
		pingQueue:             make(chan peer.ID, 128),
		syncQueue:             make(chan syncRequest, 128),
		discovered:            make(map[peer.ID]discoveredPeerMetadata),
		pinged:                make(map[peer.ID]struct{}),
		lastActivity:          make(map[peer.ID]time.Time),
		latencies:             make(map[peer.ID]time.Duration),
		retries:               make(map[peer.ID]retryState),
		recoveryCancels:       make(map[peer.ID]context.CancelFunc),
		coordinationNegative:  make(map[string]coordinatorRejectionState),
		recoveryPolicy:        recoveryPolicy,
		interactiveSessions:   make(map[string]*interactiveSessionEntry),
		interactiveStarted:    make(map[string]time.Duration),
		v3Runtime:             &interactiveV3Runtime{proofLast: make(map[peer.ID]time.Duration), handlerSem: make(chan struct{}, 2)},
		lanHints:              make(map[peer.ID]lanRecoveryHint),
		recoveryWake:          make(chan struct{}, 1),
		discoveryWake:         make(chan struct{}, 1),
		relayPolicyWake:       make(chan struct{}, 1),
		lateRelayRecoveryWake: make(chan struct{}, 1),
		reachability:          newReachabilityManager(),
		natProfiler:           newNATBehaviorProfiler(),
		natDiscoveryQueue:     make(chan natHairpinProbe, 2),
		natHairpinBySocket:    make(map[string]natHairpinObservation),
		networkMonitor:        newNetworkChangeMonitor(nil),
		clock:                 networkclock.NewMonitor(options.ClockSource),
		clockObservationQueue: make(chan peer.ID, 32),
		clockObservationState: make(map[peer.ID]clockObservationAttempt),
		labTrace:              dialTrace,
		natInspector:          newNATInspectorRuntime(),
		networkReady:          make(chan struct{}),
		dialSem:               make(chan struct{}, 2),
		relayLimits:           limits,
		relaySource:           source,
		forcedRelay:           &forcedRelayState{wake: make(chan struct{}, 1)},
		relayDiagnostic:       options.RelayDiagnostic,
		testGate:              testGate,
		holePunch:             hpMonitor,
		isBootstrap:           options.Bootstrap,
		quicSockets:           quicSockets,
		stunMode:              stunMode,
		portMapping:           portMappingManager,
		stunDiagnostic:        options.STUNDiagnostic,
		stunObservations:      make(map[string]STUNObservation),
		stunBackoffs:          make(map[string]stunProbeBackoff),
		stunProbeQueue:        make(chan stunProbe, 32),
		externalSTUN:          externalSTUN,
		labSTUNProvider:       labSTUNProvider,
		registryPath:          options.RegistryPath,
		registrySave:          make(chan struct{}, 1),
	}
	n.relayMode.Store(mode)
	if options.ForceRelay != "" {
		n.forcedRelay.relayID = forcedInfo.ID
		n.forcedRelay.base = forcedBase
	}
	defer func() {
		if cleanupHost && n.holePunchLocal != nil {
			_ = n.holePunchLocal.Close()
		}
		if cleanupHost && n.chat != nil {
			_ = n.chat.Close()
		}
		if cleanupHost && n.stun != nil {
			_ = n.stun.Close()
		}
	}()
	n.registry = newRegistry(h.ID().String())
	recoveryPolicy.setRegistry(n.registry)
	hpMonitor.setReporter(func(kind string, id peer.ID, err error) {
		if n.natProfiler != nil {
			n.natProfiler.recordDCUtRResult(id.String(), kind, n.currentNetworkGeneration(time.Now()), time.Now())
		}
		n.emit(Event{Kind: kind, PeerID: id, Err: err, Connections: n.ConnectionCount()})
	})
	if options.HolePunchLocalTest {
		provider, ok := h.(interface{ IDService() identify.IDService })
		if !ok {
			_ = pornaulDHT.Close()
			return nil, fmt.Errorf("libp2p host does not expose identify service for local DCUtR test")
		}
		service, err := holepunch.NewService(h, provider.IDService(), func() []multiaddr.Multiaddr { return h.Network().ListenAddresses() }, holepunch.WithTracer(hpMonitor))
		if err != nil {
			_ = pornaulDHT.Close()
			return nil, fmt.Errorf("start local DCUtR test service: %w", err)
		}
		n.holePunchLocal = service
	}
	source.setRegistry(n.registry)
	source.setReporter(func(kind string, id peer.ID, reason string) {
		if options.RelayDiagnostic {
			n.emit(Event{Kind: kind, PeerID: id, Err: errors.New(reason), Connections: n.ConnectionCount()})
		}
		// The NAT Inspector is explicitly opt-in. Keep ordinary Core event
		// behavior unchanged while allowing a recording to capture the bounded,
		// sanitized AutoRelay candidate-source boundary.
		n.recordRelayCandidateSourceDiagnostic(kind, id, reason)
	})
	if err := n.registry.load(options.RegistryPath, time.Now()); err != nil {
		n.registryLoadErr = err
	}
	for id, known := range entryPoints {
		if !n.registry.addConfiguredEntry(id.String(), known, time.Now()) {
			_ = pornaulDHT.Close()
			return nil, fmt.Errorf("configured entry point %s could not be added to the local Peer Registry", id)
		}
		for _, raw := range known {
			address, err := multiaddr.NewMultiaddr(raw)
			if err != nil {
				continue
			}
			info, err := peer.AddrInfoFromP2pAddr(address)
			if err == nil {
				n.host.Peerstore().AddAddrs(info.ID, info.Addrs, peerstore.TempAddrTTL)
			}
		}
	}
	n.restorePeerstore(time.Now())
	if bootstrapInfo != nil {
		n.bootstrap = bootstrapInfo.ID
	}
	roles := []string{"peer"}
	if options.Bootstrap {
		roles = append(roles, "bootstrap")
	}
	if mode == "enabled" {
		roles = append(roles, "relay")
	}
	version := options.Version
	if version == "" {
		version = "0.5.15"
	}
	n.control = control.New(h, version, roles)
	h.SetStreamHandler(invite.InteractiveSessionV3ProtocolID, n.handleInteractiveV3Proof)
	h.SetStreamHandler(invite.InteractiveSessionV4ProtocolID, n.handleInteractiveV4Proof)
	h.SetStreamHandler(interactiveV7FastPathProtocolID, n.handleInteractiveV7FastPathAccept)
	n.control.ConfigureClock(func() (networkclock.Point, uint64) {
		point := n.clock.Point()
		return point, n.reachability.snapshot(point.Wall).NetworkGeneration
	})
	capabilities := []string{"connection-coordination-v1", "p2p-chat-v1", "peer-time-observation-v1"}
	protocols := []string{string(coordination.ProtocolID), string(chat.ProtocolID)}
	if options.CoordinationService {
		capabilities = append(capabilities, "connection-coordination-v2")
		protocols = append(protocols, string(coordination.ProtocolV2ID))
	}
	n.control.AddSupport(capabilities, protocols)
	n.chat, err = chat.New(ctx, h, n.Connect)
	if err != nil {
		_ = pornaulDHT.Close()
		return nil, fmt.Errorf("start Pornaul Chat Protocol: %w", err)
	}
	if sockets, socketErr := quicSockets.packetConns(h); socketErr == nil {
		for _, socket := range sockets {
			if address, err := manet.FromNetAddr(socket.LocalAddr()); err == nil {
				n.stunLocalSockets = append(n.stunLocalSockets, address.String())
			} else {
				n.stunLocalSockets = append(n.stunLocalSockets, stunSocketLabel(socket.LocalAddr()))
			}
		}
		serviceMode := stunservice.ModeDisabled
		if stunMode == "enabled" {
			serviceMode = stunservice.ModeEnabled
		}
		if stunMode == "auto" && len(n.reachability.snapshot(time.Now()).PublicAddresses) > 0 {
			serviceMode = stunservice.ModeAuto
		}
		service, serviceErr := stunservice.NewForGeneration(ctx, sockets, serviceMode, n.currentNetworkGeneration(time.Now()))
		if serviceErr != nil {
			for _, socket := range sockets {
				_ = socket.Close()
			}
			_ = pornaulDHT.Close()
			return nil, fmt.Errorf("start shared-socket STUN service: %w", serviceErr)
		}
		n.stun = service
	} else {
		n.stunUnavailable = socketErr.Error()
	}
	n.publishSTUNState()
	n.coordCandidates = coordination.NewCandidateManager()
	if mode == "enabled" {
		if err := n.startRelayService(); err != nil {
			_ = pornaulDHT.Close()
			return nil, fmt.Errorf("start relay service: %w", err)
		}
		n.relayLastSwitch = time.Now()
	}
	n.control.ConfigureExchange(n.receivedState, n.provideExchange, n.receivedExchange)
	n.control.ConfigureRemoteStateAdmission(n.registry.acceptsControlStateRevision)
	n.refreshCoordinationCandidates()
	coordService, coordErr := coordination.NewServiceWithPolicy(ctx, h, key, n.coordCandidates, n.coordinationCandidatePolicy(), n.localCoordinationCandidates, n.dialCoordinationCandidate)
	if coordErr != nil {
		_ = pornaulDHT.Close()
		return nil, fmt.Errorf("start connection coordination: %w", coordErr)
	}
	n.coordination = coordService
	coordinationV2, err := coordination.NewV2Service(ctx, h, key, coordination.V2ServiceOptions{
		CoordinatorOptIn:   options.CoordinationService,
		LocalCandidates:    n.localCoordinationV4Candidates,
		NetworkGeneration:  func() uint64 { return n.currentNetworkGeneration(n.wallNow()) },
		ConnectCoordinator: n.connectV4Coordinator,
		ValidateGrant:      n.validateV4Grant,
		HandleGrant:        n.receiveV4Grant,
	})
	if err != nil {
		_ = pornaulDHT.Close()
		return nil, fmt.Errorf("start connection coordination v2: %w", err)
	}
	n.coordinationV2 = coordinationV2
	n.reachability.setListening(h.Addrs())
	n.recoveryStatus.Candidates = len(n.recoveryCandidates(time.Now()))
	if n.recoveryStatus.Candidates == 0 {
		if options.Bootstrap {
			n.recoveryStatus.State = "awaiting peers"
		} else {
			n.recoveryStatus.State = "no usable candidates"
			n.recoveryStatus.LastError = "No usable saved addresses; add a new entry point manually."
		}
	} else {
		n.recoveryStatus.State = "starting"
	}
	n.notifier = &network.NotifyBundle{
		ConnectedF: func(_ network.Network, conn network.Conn) { n.connectionChanged("connected", conn.RemotePeer(), conn) },
		DisconnectedF: func(_ network.Network, conn network.Conn) {
			if len(h.Network().ConnsToPeer(conn.RemotePeer())) == 0 {
				n.connectionChanged("disconnected", conn.RemotePeer(), conn)
			} else {
				n.connectionChanged("connection-removed", conn.RemotePeer(), conn)
			}
		},
	}
	h.Network().Notify(n.notifier)
	reachabilitySub, err := h.EventBus().Subscribe([]any{
		new(event.EvtLocalReachabilityChanged),
		new(event.EvtHostReachableAddrsChanged),
		new(event.EvtLocalAddressesUpdated),
		new(event.EvtPeerIdentificationCompleted),
	}, eventbus.BufSize(64))
	if err != nil {
		cancel()
		_ = pornaulDHT.Close()
		return nil, fmt.Errorf("subscribe to address and reachability events: %w", err)
	}
	cleanupHost = false
	contextTransferred = true
	traceTransferred = true
	if n.registryLoadErr != nil {
		n.emit(Event{Kind: "registry-load-failed", Err: n.registryLoadErr})
	}
	n.workers.Add(1)
	go n.runRecovery()
	n.workers.Add(1)
	go n.runRegistryPersistence()
	n.requestRegistrySave()
	n.workers.Add(1)
	go n.runPingQueue()
	n.workers.Add(1)
	go n.runSync()
	n.workers.Add(1)
	go n.runAddressUpdates()
	n.workers.Add(1)
	go n.runReachability(reachabilitySub)
	n.workers.Add(1)
	go n.runPeerTimeObservations()
	n.workers.Add(1)
	go n.runAutoRelayEvents()
	n.workers.Add(1)
	go n.runLateRelayRecovery()
	n.workers.Add(1)
	go n.runRelayPolicy()
	if options.ForceRelay != "" {
		n.workers.Add(1)
		go n.runForcedRelay(forcedInfo, forcedBase)
	}
	n.startDiscovery(pornaulDHT)
	n.workers.Add(1)
	go n.runSTUNProbes()
	n.workers.Add(1)
	go n.runNATHairpinDiscovery()
	n.workers.Add(1)
	go n.runCoordinationEvents()
	if n.portMapping != nil {
		n.workers.Add(1)
		go n.runPortMappingEvents()
	}
	if options.EnableLANDiscovery {
		service := mdns.NewMdnsService(n.host, lanDiscoveryServiceName, lanDiscoveryNotifee{node: n})
		if err := service.Start(); err != nil {
			n.emit(Event{Kind: "lan-discovery-start-failed", Err: err})
			_ = service.Close()
		} else {
			n.lanDiscovery = service
			n.emit(Event{Kind: "lan-discovery-started"})
		}
	}
	return n, nil
}

// PeerID returns this host's stable libp2p peer ID.
func (n *Node) PeerID() string { return n.host.ID().String() }

// waitForInitialNetworkBaseline prevents address discovery from starting while
// the first OS network snapshot can still invalidate its observations.
func (n *Node) waitForInitialNetworkBaseline(ctx context.Context) error {
	if n == nil || n.networkMonitor == nil || n.networkReady == nil || n.ctx == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := n.ctx.Err(); err != nil {
		return err
	}
	select {
	case <-n.networkReady:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-n.ctx.Done():
		return n.ctx.Err()
	}
}

func (n *Node) markInitialNetworkBaselineReady() {
	if n != nil && n.networkReady != nil {
		n.networkReadyOnce.Do(func() { close(n.networkReady) })
	}
}

// SendChat sends a one-to-one application message and waits for a Chat Protocol ACK.
func (n *Node) SendChat(ctx context.Context, id peer.ID, payload string) (chat.Message, error) {
	if n == nil || n.chat == nil {
		return chat.Message{}, errors.New("Chat Protocol is unavailable")
	}
	return n.chat.Send(ctx, id, payload)
}

// ChatConversations returns metadata only; message contents require ChatHistory.
func (n *Node) ChatConversations() []chat.Conversation {
	if n == nil || n.chat == nil {
		return nil
	}
	return n.chat.Conversations()
}

// ChatHistory returns the bounded in-memory history for one conversation.
func (n *Node) ChatHistory(id peer.ID) []chat.Message {
	if n == nil || n.chat == nil {
		return nil
	}
	return n.chat.History(id)
}

// MarkChatRead clears the local unread count for one conversation.
func (n *Node) MarkChatRead(id peer.ID) {
	if n != nil && n.chat != nil {
		n.chat.MarkRead(id)
	}
}

// ChatEvents returns bounded, payload-free events for the interactive frontend.
func (n *Node) ChatEvents() <-chan chat.Event {
	if n == nil || n.chat == nil {
		return nil
	}
	return n.chat.Events()
}

// ControlState requests the latest validated control declaration from a connected peer.
func (n *Node) ControlState(ctx context.Context, id peer.ID) (control.State, error) {
	return n.control.Fetch(ctx, id)
}

// CachedControlState returns the current live Control declaration for a peer
// with an authenticated connection, if available.
func (n *Node) CachedControlState(id peer.ID) (control.State, bool) { return n.control.RemoteState(id) }

// ListenAddresses returns the host's listening addresses with its peer ID appended.
func (n *Node) ListenAddresses() []string {
	addrs := n.host.Addrs()
	result := make([]string, len(addrs))
	for i, address := range addrs {
		result[i] = address.Encapsulate(mustPeerID(n.PeerID())).String()
	}
	if n.forcedRelay != nil {
		if address, _, _ := n.forcedRelay.snapshot(); address != "" {
			result = append(result, address)
		}
	}
	return result
}

// ExportableEntryPoints returns usable endpoints witnessed by authenticated
// current connections or confirmed AutoNAT/AutoRelay observations. Diagnostic
// paths and unverified registry claims are never exported.
func (n *Node) ExportableEntryPoints() []string {
	if n.relayDiagnostic {
		return nil
	}
	set := make(map[string]struct{})
	for _, id := range n.host.Network().Peers() {
		for _, conn := range n.host.Network().ConnsToPeer(id) {
			address := conn.RemoteMultiaddr()
			if address == nil || transportFor(address) != "libp2p-relay-v2" && !exportableIP(address) {
				continue
			}
			set[address.Encapsulate(mustPeerID(id.String())).String()] = struct{}{}
		}
	}
	for _, raw := range n.reachability.snapshot(time.Now()).PublicAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err == nil && exportableIP(address) {
			set[address.Encapsulate(mustPeerID(n.host.ID().String())).String()] = struct{}{}
		}
	}
	for _, address := range n.host.Addrs() {
		if transportFor(address) != "libp2p-relay-v2" || !n.relayAddressConfirmed(address) {
			continue
		}
		set[address.Encapsulate(mustPeerID(n.host.ID().String())).String()] = struct{}{}
	}
	result := make([]string, 0, len(set))
	for address := range set {
		result = append(result, address)
	}
	slices.Sort(result)
	if len(result) > 32 {
		result = result[:32]
	}
	return result
}

func exportableIP(address multiaddr.Multiaddr) bool {
	if address == nil || transportFor(address) == "libp2p-relay-v2" {
		return false
	}
	for _, protocol := range []int{multiaddr.P_IP4, multiaddr.P_IP6} {
		raw, err := address.ValueForProtocol(protocol)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		if err != nil || !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return false
		}
		if ip.Is6() && (ip.Is4In6() || !ip.IsPrivate() && !netpolicy.IsPublicIPv6(ip)) {
			return false
		}
		return true
	}
	return false
}

func (n *Node) relayAddressConfirmed(address multiaddr.Multiaddr) bool {
	id, err := address.ValueForProtocol(multiaddr.P_P2P)
	if err != nil {
		return false
	}
	n.relayMu.RLock()
	defer n.relayMu.RUnlock()
	return slices.Contains(n.usedRelays, id)
}

// Events returns the stream of best-effort connection and discovery events.
func (n *Node) Events() <-chan Event { return n.events }

func (n *Node) RecentEvents(limit int) []EventSummary {
	if n == nil || limit <= 0 {
		return nil
	}
	if limit > 200 {
		limit = 200
	}
	n.eventHistoryMu.Lock()
	defer n.eventHistoryMu.Unlock()
	start := len(n.eventHistory) - limit
	if start < 0 {
		start = 0
	}
	result := append([]EventSummary(nil), n.eventHistory[start:]...)
	for i := range result {
		result[i].CandidateSources = append([]string(nil), result[i].CandidateSources...)
		if result[i].Interactive != nil {
			copyView := *result[i].Interactive
			result[i].Interactive = &copyView
		}
	}
	return result
}

// CandidateSnapshot returns bounded local connection hints with their
// provenance and age. Candidates remain hints, not proof of reachability.
func (n *Node) CandidateSnapshot(now time.Time) []coordination.Candidate {
	if n == nil || n.coordCandidates == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	return n.coordCandidates.Snapshot(now)
}

// ConnectionCount returns the current number of connected peers.
func (n *Node) ConnectionCount() int { return len(n.host.Network().Peers()) }

// Snapshot gathers current routing, address, connection, and latency information.
func (n *Node) Snapshot() Snapshot {
	discoveryEntries, discoveryMetadata := n.discoveryMetadataSnapshot()
	n.dhtMu.RLock()
	routes := n.dht.RoutingTable().ListPeers()
	bootstrapActive := n.isBootstrap
	roles := n.ActiveRoles()
	n.dhtMu.RUnlock()
	dhtServing := false
	controlReady := false
	for _, id := range n.host.Mux().Protocols() {
		if id == protocol.ID(DHTProtocolPrefix+"/kad/1.0.0") {
			dhtServing = true
		}
		if id == control.ProtocolID {
			controlReady = true
		}
	}
	peerRecords := n.registry.peerSnapshot()
	neighbors := n.registry.neighborSnapshot()
	routeEntries := n.routeSummaries(neighbors, time.Now())
	snapshotTime := time.Now()
	socketGenerations := n.currentSocketGenerations()
	reachability := n.reachability.snapshot(snapshotTime, socketGenerations)
	addressStates := make(map[string]AddressReachability, len(reachability.Addresses))
	for _, entry := range reachability.Addresses {
		addressStates[entry.Address] = entry
	}
	listenAddresses := n.ListenAddresses()
	statuses := make([]AddressReachability, 0, len(listenAddresses))
	for _, full := range listenAddresses {
		status := AddressReachability{Address: full, Status: "unverified", Source: "libp2p advertised"}
		if address, err := multiaddr.NewMultiaddr(full); err == nil {
			if transportFor(address) == "libp2p-relay-v2" {
				status.Status = "reservation unverified"
				status.Source = "autorelay candidate"
				if n.relayAddressConfirmed(address) {
					status.Status = "reservation confirmed"
					status.Source = "autorelay"
				}
			}
			if info, err := peer.AddrInfoFromP2pAddr(address); err == nil && len(info.Addrs) == 1 {
				if transportFor(info.Addrs[0]) != "libp2p-relay-v2" {
					if isLocalAddress(info.Addrs[0]) {
						status.Status = "local only"
						status.Source = "libp2p local address"
					} else if publicIPFamily(info.Addrs[0]) != 0 {
						status.Status = "unconfirmed"
					}
				}
				if known, ok := addressStates[info.Addrs[0].String()]; ok && (known.Status != "unknown" || known.Source == "stale") {
					status = known
					status.Address = full
				}
			}
		}
		statuses = append(statuses, status)
	}
	coordinationSessions := n.coordination.Snapshot()
	natProfile := NATBehaviorProfile{NetworkGeneration: reachability.NetworkGeneration, IPv4: emptyNATFamily("ipv4"), IPv6: emptyNATFamily("ipv6")}
	if n.natProfiler != nil {
		natProfile = n.natProfiler.snapshot(snapshotTime, reachability.NetworkGeneration, n.CandidateSnapshot(snapshotTime), n.InteractiveCandidateSnapshot(snapshotTime), socketGenerations)
	}
	portMappingStatus := portmapping.Snapshot{Mode: "disabled", GatewayStatus: "disabled"}
	if n.portMapping != nil {
		portMappingStatus = n.portMapping.Snapshot()
	}
	enrichNATBehaviorProfile(&natProfile, reachability, portMappingStatus)
	coordinatorCount := 0
	for _, id := range n.host.Network().Peers() {
		state, ok := n.control.RemoteState(id)
		if ok && slices.Contains(state.Capabilities, "connection-coordination-v1") && slices.Contains(state.ControlProtocols, string(coordination.ProtocolID)) {
			coordinatorCount++
		}
	}
	clockSnapshot := networkclock.Snapshot{Status: "unknown", PeerState: networkclock.PeerStateUnknown, Confidence: "unknown", SourceProvenance: "local system wall clock · unverified"}
	if n.clock != nil {
		clockSnapshot = n.clock.SnapshotForGeneration(reachability.NetworkGeneration)
	}
	activeListeners := listeningAddresses(n.host.Network().ListenAddresses(), n.host.ID())
	result := Snapshot{
		PeerID:                    n.host.ID(),
		ConfiguredListenAddresses: slices.Clone(n.configuredListen),
		ListenAddresses:           listenAddresses,
		ListeningAddresses:        activeListeners,
		DiscoveryMetadata:         discoveryMetadata,
		ObservedExternalAddresses: reachability.Observed,
		AdvertisedAddresses:       statuses,
		RoutingPeers:              routes,
		Roles:                     roles,
		BootstrapReady:            bootstrapActive && dhtServing && len(n.host.Addrs()) > 0,
		Reachability:              reachability.Global,
		IPv4Reachability:          reachability.IPv4,
		IPv6Reachability:          reachability.IPv6,
		ReachabilitySource:        reachability.Source,
		ReachabilityChecked:       reachability.LastChecked,
		AddressReachability:       statuses,
		Network:                   n.networkMonitor.Snapshot(),
		DHTMode:                   "auto-server",
		DHTServing:                dhtServing,
		ControlReady:              controlReady,
		ControlRevision:           n.control.LocalState().Revision,
		ControlRemoteStateCache:   n.control.RemoteStateCacheSnapshot(),
		PeerRecords:               peerRecords,
		Neighbors:                 neighbors,
		Routes:                    routeEntries,
		Recovery:                  n.recoverySnapshot(),
		Relay:                     n.relaySnapshot(),
		HolePunch:                 n.holePunch.snapshot(),
		STUN:                      n.stunSnapshot(),
		ExternalSTUN:              n.externalSTUN.snapshot(time.Now(), reachability.NetworkGeneration),
		NATProfile:                natProfile,
		NATDiscovery:              buildNATSelfDiscovery(natProfile, portMappingStatus, activeListeners, snapshotTime),
		PortMapping:               portMappingStatus,
		STUNDiagnostic:            n.stunDiagnostic,
		Coordination:              coordinationSessions,
		CoordinationCoordinators:  coordinatorCount,
		CoordinationStats:         n.coordination.Stats(),
		InteractiveSessions:       n.interactiveSnapshot(),
		Clock:                     clockSnapshot,
	}
	result.NATDiscovery.Hairpin = n.natHairpinSnapshot(reachability.NetworkGeneration, snapshotTime)
	result.TransportDiagnostics = transportDiagnostics(result.ConfiguredListenAddresses, result.ListeningAddresses, result.STUN.UnavailableReason)
	result.Relay.PolicyEligible, result.Relay.PolicyReason = n.autoRelayEligibilityWithResources(time.Now(), result.Relay.Resources)
	n.stateMu.RLock()
	result.BootstrapError = n.bootstrapError
	n.stateMu.RUnlock()
	sort.Slice(result.RoutingPeers, func(i, j int) bool { return result.RoutingPeers[i].String() < result.RoutingPeers[j].String() })
	if bootstrapActive {
		result.Mode = "bootstrap"
	} else {
		result.Mode = "peer"
	}
	result.BootstrapPeer = n.bootstrap
	result.BootstrapConnected = n.bootstrap != "" && n.Connected(n.bootstrap)

	ids := make(map[peer.ID]struct{})
	registryByID := make(map[peer.ID]PeerRecord, len(peerRecords))
	discoveredByID := make(map[peer.ID]discoveredPeerMetadata, len(discoveryEntries))
	for _, record := range peerRecords {
		id, err := peer.Decode(record.PeerID)
		if err == nil {
			ids[id] = struct{}{}
			registryByID[id] = record
		}
	}
	for _, entry := range discoveryEntries {
		ids[entry.id] = struct{}{}
		discoveredByID[entry.id] = entry.metadata
	}
	for _, id := range result.RoutingPeers {
		ids[id] = struct{}{}
	}
	for _, id := range n.host.Network().Peers() {
		ids[id] = struct{}{}
	}
	if n.bootstrap != "" {
		ids[n.bootstrap] = struct{}{}
	}
	ordered := make([]peer.ID, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].String() < ordered[j].String() })
	n.stateMu.RLock()
	defer n.stateMu.RUnlock()
	for _, id := range ordered {
		peerInfo := n.host.Peerstore().PeerInfo(id)
		connections := n.host.Network().ConnsToPeer(id)
		addressDetails := makePeerAddressDetails(connections, peerInfo.Addrs, registryByID[id].Addresses, registryByID[id].LastSuccessfulAddresses, registryByID[id].Source, time.Now())
		addressDetails = addDiscoveryAddressHints(addressDetails, discoveredByID[id].addresses)
		addressDetails = addRoutingAddressHints(addressDetails, registryByID[id].RoutingAddressHints, id.String(), time.Now())
		addresses := make([]string, 0, len(addressDetails))
		for _, detail := range addressDetails {
			addresses = append(addresses, detail.Address)
		}
		connected := n.Connected(id)
		if connected {
			result.ConnectedPeers++
		}
		lastActivity := n.lastActivity[id]
		if lastActivity.IsZero() {
			lastActivity = registryByID[id].LastSeen
		}
		result.KnownPeers = append(result.KnownPeers, PeerSummary{
			PeerID:             id,
			Addresses:          addresses,
			AddressDetails:     addressDetails,
			ActivePaths:        activeConnectionPaths(n.host.Network().ConnsToPeer(id)),
			ActiveConnections:  summarizePeerConnections(connections),
			Connected:          connected,
			ConnectionType:     n.connectionType(id),
			DirectConnections:  n.connectionCounts(id).direct,
			RelayedConnections: n.connectionCounts(id).relayed,
			UpgradeStatus:      n.holePunch.lastResult(id),
			Recovery:           n.peerRecoverySnapshot(id),
			Bootstrap:          id == n.bootstrap,
			RTT:                n.latencies[id],
			LastActivity:       lastActivity,
		})
	}
	return result
}

func listeningAddresses(addresses []multiaddr.Multiaddr, id peer.ID) []string {
	result := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address == nil {
			continue
		}
		if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
			continue
		}
		result = append(result, address.Encapsulate(mustPeerID(id.String())).String())
	}
	slices.Sort(result)
	return result
}

func isLocalAddress(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	for _, protocol := range []int{multiaddr.P_IP4, multiaddr.P_IP6} {
		raw, err := address.ValueForProtocol(protocol)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			return false
		}
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	return false
}

// Connected reports whether the node has a direct or limited relay connection.
func (n *Node) Connected(id peer.ID) bool {
	status := n.host.Network().Connectedness(id)
	return status == network.Connected || status == network.Limited
}

// Disconnect closes all libp2p connections to one peer. It does not remove the
// peer from the local registry, so normal recovery policy may reconnect later.
func (n *Node) Disconnect(id peer.ID) error {
	if n == nil || n.ctx.Err() != nil {
		return errors.New("node is not running")
	}
	if id == "" || id == n.host.ID() {
		return errors.New("a remote peer ID is required")
	}
	if !n.Connected(id) {
		return nil
	}
	n.labTrace.disconnectRequested(id)
	return n.host.Network().ClosePeer(id)
}

func (n *Node) connectionType(id peer.ID) string {
	counts := n.connectionCounts(id)
	switch {
	case counts.direct > 0 && counts.relayed > 0:
		return "Direct + Relayed"
	case counts.direct > 0:
		return "Direct"
	case counts.relayed > 0:
		return "Relayed"
	default:
		return ""
	}
}

type connectionCounts struct{ direct, relayed int }

func (n *Node) connectionCounts(id peer.ID) connectionCounts {
	var result connectionCounts
	for _, connection := range n.host.Network().ConnsToPeer(id) {
		if connectionTransport(connection) == "libp2p-relay-v2" {
			result.relayed++
		} else {
			result.direct++
		}
	}
	return result
}

// Connect attempts a libp2p connection using validated direct or relay addresses.
func (n *Node) Connect(ctx context.Context, id peer.ID) error {
	err := n.connectWithAddressPolicy(ctx, id, true)
	if err == nil || ctx == nil || ctx.Err() != nil || id == "" || id == n.host.ID() || n.coordination == nil {
		return err
	}
	// An explicit target Peer ID is a local connection need, not permission
	// to disclose the registry. Ask only already-authenticated coordinators
	// for this target's signed offer after ordinary address dialing fails.
	if len(n.coordinationCoordinators(id)) == 0 {
		return err
	}
	if _, coordinationErr := n.CoordinatePeer(ctx, id); coordinationErr != nil {
		return fmt.Errorf("%w; peer-assisted introduction failed: %w", err, coordinationErr)
	}
	return nil
}

func (n *Node) connectForRecovery(ctx context.Context, id peer.ID) error {
	return n.connectWithAddressPolicy(ctx, id, false)
}

// connectHost records the PRNL-level request and leaves connection racing to
// libp2p's native scheduler.
func (n *Node) connectHost(ctx context.Context, info peer.AddrInfo, source string) error {
	return n.connectHostMode(ctx, info, source, false)
}

// connectInteractiveDirectHost cancels a redundant direct candidate dial
// when a connection to the expected authenticated peer arrives. Relay,
// Recovery, and coordination dials use connectHost and libp2p's normal path.
func (n *Node) connectInteractiveDirectHost(ctx context.Context, info peer.AddrInfo, source string) error {
	return n.connectHostMode(ctx, info, source, true)
}

func (n *Node) connectHostMode(ctx context.Context, info peer.AddrInfo, source string, cancelAfterAuthenticatedConnection bool) error {
	if n == nil || n.host == nil {
		return errors.New("node is not running")
	}
	if ctx == nil {
		return errors.New("connect context is required")
	}
	if info.ID == "" || info.ID == n.host.ID() {
		return errors.New("a remote peer ID is required")
	}
	if n.Connected(info.ID) {
		return nil
	}
	request := n.labTrace.hostConnectStarted(info, source, n.currentNetworkGeneration(time.Now()), n.currentSocketGenerations())
	dialCtx := ctx
	if cancelAfterAuthenticatedConnection {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		var cancelOnce sync.Once
		notifier := &network.NotifyBundle{ConnectedF: func(_ network.Network, conn network.Conn) {
			if conn.RemotePeer() == info.ID {
				cancelOnce.Do(cancel)
			}
		}}
		n.host.Network().Notify(notifier)
		defer n.host.Network().StopNotify(notifier)
	}
	err := n.host.Connect(dialCtx, info)
	connected := n.Connected(info.ID)
	n.labTrace.hostConnectFinished(request, info.ID, err, connected)
	if connected {
		return nil
	}
	return err
}

func (n *Node) connectWithAddressPolicy(ctx context.Context, id peer.ID, explicit bool) error {
	if ctx == nil {
		return fmt.Errorf("connect context is required")
	}
	if id == "" || id == n.host.ID() {
		return fmt.Errorf("a remote peer ID is required")
	}
	if n.Connected(id) {
		return nil
	}
	info := peer.AddrInfo{ID: id}
	if explicit {
		info.Addrs = append(n.currentDiscoveredAddresses(id), n.host.Peerstore().Addrs(id)...)
	}
	var foundRecord bool
	for _, record := range n.registry.peerSnapshot() {
		if record.PeerID == id.String() {
			foundRecord = true
			if explicit {
				info.Addrs = append(info.Addrs, usableRecordAddresses(record, time.Now())...)
				for _, hint := range record.RoutingAddressHints {
					if validRoutingAddressHint(hint, record.PeerID, time.Now()) {
						if address, err := multiaddr.NewMultiaddr(hint.Address); err == nil {
							info.Addrs = append(info.Addrs, address)
						}
					}
				}
			} else {
				info.Addrs = n.recoveryAddresses(record, time.Now())
			}
			if n.relayDiagnostic && time.Since(record.LastSeen) < 10*time.Minute && n.Connected(n.forcedRelay.relayPeer()) {
				if circuit := n.forcedRelay.circuitHint(id); circuit != nil {
					info.Addrs = append(info.Addrs, circuit)
				}
			}
			break
		}
	}
	if !explicit {
		info.Addrs = append(info.Addrs, n.currentDiscoveryAddresses(id, time.Now())...)
		info.Addrs = append(info.Addrs, n.localLANAddresses(id, time.Now())...)
		if !foundRecord && len(info.Addrs) == 0 {
			return fmt.Errorf("no local peer record or fresh policy-approved DHT/LAN hint for %s; refresh discovery or add an entry point", id)
		}
	}
	info.Addrs = uniqueMultiaddrs(info.Addrs)
	if len(info.Addrs) == 0 {
		return fmt.Errorf("no usable policy-approved addresses for peer %s; waiting for a DHT peer-routing result or add a current entry point", id)
	}
	connectCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	select {
	case n.dialSem <- struct{}{}:
		defer func() { <-n.dialSem }()
	case <-connectCtx.Done():
		return connectCtx.Err()
	}
	if explicit && n.recoveryPolicy != nil {
		release := n.recoveryPolicy.authorizeManualDial(id, info.Addrs)
		defer release()
	}
	source := "recovery"
	if explicit {
		source = "manual-connect"
	}
	if err := n.connectHost(connectCtx, info, source); err != nil {
		return fmt.Errorf("connect to peer %s: %w", id, err)
	}
	return nil
}

// Ping sends one libp2p Ping Protocol request and returns the first round-trip time.
func (n *Node) Ping(ctx context.Context, id peer.ID) (time.Duration, error) {
	if ctx == nil {
		return 0, fmt.Errorf("ping context is required")
	}
	if !n.Connected(id) {
		if noDial, reason := network.GetNoDial(ctx); noDial {
			if reason == "" {
				reason = "no-dial context"
			}
			return 0, fmt.Errorf("cannot ping disconnected peer without dialing: %s", reason)
		}
		if err := n.Connect(ctx, id); err != nil {
			return 0, fmt.Errorf("cannot ping disconnected peer: %w", err)
		}
	}
	pingCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := ping.Ping(pingCtx, n.host, id)
	select {
	case result, ok := <-results:
		if !ok {
			return 0, fmt.Errorf("ping ended without a result")
		}
		if result.Error != nil {
			return 0, result.Error
		}
		n.stateMu.Lock()
		if n.Connected(id) {
			n.latencies[id] = result.RTT
			n.lastActivity[id] = time.Now()
		}
		n.stateMu.Unlock()
		n.registry.updateRTT(id.String(), result.RTT, time.Now())
		return result.RTT, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Close stops background work, then closes the DHT and the host.
func (n *Node) Close() error {
	if n == nil {
		return nil
	}
	n.closeOnce.Do(func() {
		n.cancel()
		n.inspectorShutdown()
		if n.chat != nil {
			if err := n.chat.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close Chat Protocol: %w", err))
			}
		}
		n.interactiveMu.Lock()
		n.interactiveClosing = true
		var interactiveV5IDs []string
		for id, entry := range n.interactiveSessions {
			if entry.v5 != nil {
				interactiveV5IDs = append(interactiveV5IDs, id)
			}
		}
		n.interactiveMu.Unlock()
		for _, id := range interactiveV5IDs {
			n.expireInteractiveV5ICE(id, "node shutdown")
		}
		n.workers.Wait()
		if n.lanDiscovery != nil {
			if err := n.lanDiscovery.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close LAN discovery: %w", err))
			}
		}
		if n.externalSTUN != nil {
			n.externalSTUN.wait()
		}
		if n.control != nil {
			n.control.Close()
		}
		n.roleMu.Lock()
		defer n.roleMu.Unlock()
		n.host.Network().StopNotify(n.notifier)
		if n.portMapping != nil {
			if err := n.portMapping.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close port mapping manager: %w", err))
			}
		}
		if n.coordination != nil {
			if err := n.coordination.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close connection coordination: %w", err))
			}
		}
		if n.coordinationV2 != nil {
			if err := n.coordinationV2.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close connection coordination v2: %w", err))
			}
		}
		if n.stun != nil {
			if err := n.stun.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close STUN service: %w", err))
			}
		}
		if n.registryLoadErr == nil {
			if err := n.registry.save(n.registryPath, time.Now()); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("save peer registry: %w", err))
			}
		}
		n.dhtMu.Lock()
		if err := n.dht.Close(); err != nil {
			n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close Pornaul DHT: %w", err))
		}
		n.dhtMu.Unlock()
		if n.holePunchLocal != nil {
			if err := n.holePunchLocal.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close local DCUtR service: %w", err))
			}
		}
		if err := n.stopRelayService(); err != nil {
			n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close relay service: %w", err))
		}
		if err := n.host.Close(); err != nil {
			n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close libp2p host: %w", err))
		}
		if n.labTrace != nil {
			if err := n.labTrace.Close(); err != nil {
				n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close lab connectivity trace: %w", err))
			}
		}
		if n.natProfiler != nil {
			n.natProfiler.clear()
		}
	})
	return n.closeErr
}

func (n *Node) connectionChanged(kind string, id peer.ID, connection network.Conn) {
	connectionDetail := ""
	if kind == "disconnected" {
		connectionDetail = connectionCloseDetail(connection, time.Now())
		n.labTrace.peerDisconnected(id, n.currentNetworkGeneration(time.Now()), n.currentSocketGenerations())
	}
	if kind == "connected" {
		n.labTrace.connection(kind, id, connection, n.currentNetworkGeneration(time.Now()), n.currentSocketGenerations())
		if n.natProfiler != nil {
			now := time.Now()
			socketID, socketGeneration, socketProvenance := n.connectionSocketEvidence(connection.LocalMultiaddr())
			n.natProfiler.recordAuthenticatedConnection(connection, n.reachability.snapshot(now).NetworkGeneration,
				socketID, socketGeneration, socketProvenance, now)
		}
		// A libp2p connection is identity-authenticated; stop any external
		// fallback work and let the internal observation mechanisms take over.
		if n.externalSTUN != nil {
			n.externalSTUN.cancelOnConnection()
		}
		if connectionTransport(connection) != "libp2p-relay-v2" && n.connectionCounts(id).relayed > 0 {
			n.emit(Event{Kind: "direct-connected", PeerID: id, Connections: n.ConnectionCount()})
		}
		n.recoveryMu.Lock()
		n.recoveryStatus.LastError = ""
		n.recoveryStatus.LastFailureClass = ""
		n.recoveryStatus.NextAttempt = time.Time{}
		n.recoveryStatus.State = "connected"
		recoveryState := n.retries[id]
		recoveryState.currentStrategy = ""
		recoveryState.lastErr = ""
		recoveryState.lastFailureClass = ""
		recoveryState.next = time.Time{}
		recoveryState.failures = 0
		transport := connectionTransport(connection)
		if transport == "libp2p-relay-v2" {
			recoveryState.lastSuccessfulStrategy = "circuit-relay"
			recoveryState.selectedTransport = "relay"
		} else {
			recoveryState.lastSuccessfulStrategy = "direct"
			recoveryState.selectedTransport = strings.TrimPrefix(transport, "libp2p-")
		}
		n.retries[id] = recoveryState
		n.recoveryMu.Unlock()
		var addresses []string
		for _, conn := range n.host.Network().ConnsToPeer(id) {
			addresses = append(addresses, conn.RemoteMultiaddr().String())
		}
		n.registry.markConnected(id.String(), addresses, time.Now())
		n.requestRegistrySave()
		if connectionTransport(connection) == "libp2p-relay-v2" {
			n.emit(Event{Kind: "relay-connected", PeerID: id, Connections: n.ConnectionCount()})
		}
		n.refreshNeighbor(id)
		if n.connectionCounts(id).direct > 0 && n.holePunch != nil {
			n.holePunch.noteDirectConnection(id)
		}
		n.queueSync(id, false)
	} else if kind == "connection-removed" {
		n.refreshNeighbor(id)
		if connectionTransport(connection) != "libp2p-relay-v2" && n.connectionCounts(id).relayed > 0 {
			n.emit(Event{Kind: "relay-fallback", PeerID: id, Connections: n.ConnectionCount()})
		}
		return
	} else if kind == "disconnected" {
		if n.forcedRelay != nil && n.forcedRelay.lost(id) {
			n.emit(Event{Kind: "relay-reservation-lost", PeerID: id, Connections: n.ConnectionCount()})
		}
		for _, route := range n.registry.verifiedRoutesVia(id.String(), time.Now()) {
			destination, err := peer.Decode(route.Destination)
			if err == nil {
				n.emit(Event{Kind: "route-unavailable", PeerID: destination, NextHop: id, Connections: n.ConnectionCount()})
			}
		}
		n.refreshNeighbor(id)
	}
	n.stateMu.Lock()
	if kind == "connected" {
		n.lastActivity[id] = time.Now()
	} else if kind == "disconnected" {
		delete(n.lastActivity, id)
		delete(n.latencies, id)
	}
	n.stateMu.Unlock()
	if kind == "disconnected" {
		n.pingedMu.Lock()
		delete(n.pinged, id)
		n.pingedMu.Unlock()
	}
	if id == n.bootstrap {
		if kind == "connected" {
			n.stateMu.Lock()
			n.bootstrapError = ""
			n.stateMu.Unlock()
			kind = "bootstrap-connected"
		} else {
			kind = "bootstrap-disconnected"
		}
	}
	socketGeneration := uint64(0)
	if connection != nil {
		_, socketGeneration, _ = n.connectionSocketEvidence(connection.LocalMultiaddr())
	}
	n.emit(Event{Kind: kind, PeerID: id, Connections: n.ConnectionCount(), ConnectionDetail: connectionDetail,
		NetworkGeneration:  n.currentNetworkGeneration(time.Now()),
		inspectorDirection: localConnectionDirection(connection), inspectorTransport: diagnosticTransport(connectionTransport(connection)),
		inspectorPath: localConnectionPath(connection), inspectorSocketGeneration: socketGeneration})
	n.refreshSTUNPolicy()
	n.wakeRecovery()
	if kind == "connected" {
		select {
		case n.pingQueue <- id:
		default:
		}
	}
}

func (n *Node) emit(event Event) {
	if event.At.IsZero() {
		event.At = time.Now()
	}
	n.recordNATDiagnostic(event)
	summary := EventSummary{At: event.At, Kind: event.Kind, ConnectionCount: event.Connections,
		RTTMillis: event.RTT.Milliseconds(), ConnectionDetail: event.ConnectionDetail,
		CandidateSources: append([]string(nil), event.CandidateSources...), NetworkGeneration: event.NetworkGeneration}
	if event.PeerID != "" {
		summary.PeerID = event.PeerID.String()
	}
	if event.NextHop != "" {
		summary.NextHop = event.NextHop.String()
	}
	if event.Err != nil {
		summary.Error = sanitizeDiagnosticError(event.Err.Error())
	}
	if event.InteractiveSession != nil {
		copyView := *event.InteractiveSession
		copyView.LastError = sanitizeDiagnosticError(copyView.LastError)
		summary.Interactive = &copyView
	}
	n.eventHistoryMu.Lock()
	if len(n.eventHistory) == 200 {
		copy(n.eventHistory, n.eventHistory[1:])
		n.eventHistory = n.eventHistory[:199]
	}
	n.eventHistory = append(n.eventHistory, summary)
	n.eventHistoryMu.Unlock()
	select {
	case n.events <- event:
	default:
	}
}

func sanitizeDiagnosticError(value string) string {
	if strings.Contains(value, "prnlconnect://") || strings.Contains(value, "PRNLCONNECT_URI=") {
		return "interactive message validation failed (message payload redacted)"
	}
	return value
}

func (n *Node) startDiscovery(active *dht.IpfsDHT) {
	n.workers.Add(1)
	go n.runDiscovery(n.ctx, active, routingdiscovery.NewRoutingDiscovery(active))
}

func (n *Node) runDiscovery(runCtx context.Context, active *dht.IpfsDHT, discovery *routingdiscovery.RoutingDiscovery) {
	defer n.workers.Done()
	nextAdvertisement := time.Time{}
	lastAdvertisement := time.Time{}
	for runCtx.Err() == nil {
		n.pruneDiscoveryMetadata()
		if active.RoutingTable().Size() > 0 {
			if nextAdvertisement.IsZero() || time.Now().After(nextAdvertisement) {
				ctx, cancel := context.WithTimeout(runCtx, operationTimeout)
				ttl, err := discovery.Advertise(ctx, DiscoveryNamespace)
				cancel()
				if err == nil {
					interval := ttl / 2
					if interval <= 0 {
						interval = discoveryInterval
					}
					lastAdvertisement = time.Now()
					nextAdvertisement = lastAdvertisement.Add(interval)
				} else {
					nextAdvertisement = time.Now().Add(discoveryInterval)
				}
			}
			ctx, cancel := context.WithTimeout(runCtx, operationTimeout)
			peers, err := discovery.FindPeers(ctx, DiscoveryNamespace)
			if err == nil {
				for {
					select {
					case <-ctx.Done():
						cancel()
						goto nextCycle
					case info, ok := <-peers:
						if !ok {
							cancel()
							goto nextCycle
						}
						if info.ID == n.host.ID() || info.ID == n.bootstrap {
							continue
						}
						n.noteDiscovered(info)
					}
				}
			}
			cancel()
		}
	nextCycle:
		wait := discoveryInterval
		if !nextAdvertisement.IsZero() && time.Until(nextAdvertisement) > 0 {
			wait = min(wait, time.Until(nextAdvertisement))
		}
		if !waitDiscovery(runCtx, wait, n.discoveryWake, func() {
			due := time.Now().Add(discoveryAddrDebounce + time.Duration(rand.Int64N(int64(30*time.Second))))
			if !lastAdvertisement.IsZero() {
				earliest := lastAdvertisement.Add(discoveryAddrMinInterval + time.Duration(rand.Int64N(int64(30*time.Second))))
				if earliest.After(due) {
					due = earliest
				}
			}
			if nextAdvertisement.IsZero() || due.Before(nextAdvertisement) {
				nextAdvertisement = due
			}
		}) {
			return
		}
	}
}

func waitDiscovery(ctx context.Context, duration time.Duration, wake <-chan struct{}, onWake func()) bool {
	if duration <= 0 {
		duration = time.Millisecond
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		if onWake != nil {
			onWake()
		}
		return true
	case <-timer.C:
		return true
	}
}

func (n *Node) runPingQueue() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case id := <-n.pingQueue:
			if id != n.host.ID() && id != n.bootstrap {
				n.pingPeer(id)
			}
		}
	}
}

func (n *Node) noteDiscovered(info peer.AddrInfo) {
	id := info.ID
	if id == "" || id == n.host.ID() {
		return
	}
	metadata, isNew, changed := n.noteDiscoveryMetadata(id, info.Addrs)
	if len(metadata.addresses) > 0 {
		n.host.Peerstore().AddAddrs(id, metadata.addresses, peerstore.TempAddrTTL)
	}
	if isNew {
		n.emit(Event{Kind: "peer-discovered", PeerID: id, Connections: n.ConnectionCount()})
	}
	if changed && len(metadata.addresses) > 0 {
		n.wakeRecovery()
	}
}

func (n *Node) pingPeer(id peer.ID) {
	n.pingedMu.Lock()
	if _, alreadyPinged := n.pinged[id]; alreadyPinged {
		n.pingedMu.Unlock()
		return
	}
	n.pinged[id] = struct{}{}
	n.pingedMu.Unlock()

	ctx, cancel := context.WithTimeout(n.ctx, operationTimeout)
	rtt, err := n.Ping(ctx, id)
	cancel()
	if err != nil {
		n.pingedMu.Lock()
		delete(n.pinged, id)
		n.pingedMu.Unlock()
		n.emit(Event{Kind: "ping-failed", PeerID: id, Connections: n.ConnectionCount(), Err: err})
		return
	}
	n.emit(Event{Kind: "ping-succeeded", PeerID: id, RTT: rtt, Connections: n.ConnectionCount()})
}

func waitContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func mustPeerID(id string) multiaddr.Multiaddr {
	address, _ := multiaddr.NewMultiaddr("/p2p/" + id)
	return address
}
