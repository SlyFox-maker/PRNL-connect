// Package node owns the lifecycle of the libp2p host and Pornaul peer discovery.
package node

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	routingdiscovery "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
)

const (
	// DHTProtocolPrefix keeps Pornaul routing isolated from Amino and other DHT networks.
	DHTProtocolPrefix = "/pornaul"
	// DiscoveryNamespace is the rendezvous namespace used by all Pornaul v0.2 peers.
	DiscoveryNamespace = "pornaul-v0.2"

	discoveryInterval = 5 * time.Second
	operationTimeout  = 12 * time.Second
)

// Options configures one Pornaul node.
type Options struct {
	ListenAddresses []string
	Bootstrap       bool
	BootstrapPeer   string
	Version         string
	RegistryPath    string
}

// Event describes a connection or discovery event for the CLI or a future local API.
type Event struct {
	Kind        string
	PeerID      peer.ID
	NextHop     peer.ID
	Connections int
	RTT         time.Duration
	Err         error
	Roles       []string
	Revision    uint64
}

// PeerSummary is a read-only view of one peer known to the routing or connection layers.
type PeerSummary struct {
	PeerID       peer.ID
	Addresses    []string
	Connected    bool
	Bootstrap    bool
	RTT          time.Duration
	LastActivity time.Time
}

// Snapshot contains point-in-time node and peer state for diagnostics and frontends.
type Snapshot struct {
	PeerID             peer.ID
	ListenAddresses    []string
	Mode               string // Display label for the startup role; DHTMode reports the DHT policy.
	BootstrapPeer      peer.ID
	BootstrapConnected bool
	BootstrapError     string
	KnownPeers         []PeerSummary
	ConnectedPeers     int
	RoutingPeers       []peer.ID
	Roles              []string
	BootstrapReady     bool
	Reachability       string
	DHTMode            string
	DHTServing         bool
	ControlReady       bool
	ControlRevision    uint64
	PeerRecords        []PeerRecord
	Neighbors          []NeighborRecord
	Routes             []RouteSummary
	Recovery           RecoveryStatus
}

// RouteSummary is a route candidate with a status computed by the network core.
type RouteSummary struct {
	Route  RouteCandidate
	Status string // direct, candidate, stale, or unavailable
}

// Node wraps a libp2p host, its DHT, and its discovery workers.
type Node struct {
	host            host.Host
	control         *control.Service
	dht             *dht.IpfsDHT
	registry        *registry
	registryPath    string
	registryLoadErr error
	syncQueue       chan syncRequest
	bootstrap       peer.ID
	ctx             context.Context
	cancel          context.CancelFunc
	events          chan Event
	pingQueue       chan peer.ID
	notifier        *network.NotifyBundle
	workers         sync.WaitGroup
	discoveredMu    sync.Mutex
	discovered      map[peer.ID]time.Time
	pingedMu        sync.Mutex
	pinged          map[peer.ID]struct{}
	stateMu         sync.RWMutex
	lastActivity    map[peer.ID]time.Time
	bootstrapError  string
	latencies       map[peer.ID]time.Duration
	isBootstrap     bool
	roleMu          sync.Mutex
	dhtMu           sync.RWMutex
	closeOnce       sync.Once
	closeErr        error
	recoveryMu      sync.Mutex
	retries         map[peer.ID]retryState
	recoveryStatus  RecoveryStatus
	recoveryWake    chan struct{}
	dialSem         chan struct{}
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
	if len(options.ListenAddresses) == 0 {
		return nil, fmt.Errorf("at least one listen address is required")
	}
	addresses := make([]multiaddr.Multiaddr, 0, len(options.ListenAddresses))
	for _, raw := range options.ListenAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return nil, fmt.Errorf("parse listen multiaddress %q: %w", raw, err)
		}
		addresses = append(addresses, address)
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
		localID, err := peer.IDFromPrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("derive local peer ID: %w", err)
		}
		if info.ID == localID {
			return nil, fmt.Errorf("cannot connect to this node's own Peer ID (%s); choose another profile or bootstrap address", localID)
		}
		bootstrapInfo = info
	}

	h, err := libp2p.New(libp2p.Identity(key), libp2p.ListenAddrs(addresses...), libp2p.Ping(true))
	if err != nil {
		return nil, fmt.Errorf("start libp2p host: %w", err)
	}
	cleanupHost := true
	defer func() {
		if cleanupHost {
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

	ctx, cancel := context.WithCancel(parent)
	n := &Node{
		host:         h,
		dht:          pornaulDHT,
		ctx:          ctx,
		cancel:       cancel,
		events:       make(chan Event, 128),
		pingQueue:    make(chan peer.ID, 128),
		syncQueue:    make(chan syncRequest, 128),
		discovered:   make(map[peer.ID]time.Time),
		pinged:       make(map[peer.ID]struct{}),
		lastActivity: make(map[peer.ID]time.Time),
		latencies:    make(map[peer.ID]time.Duration),
		retries:      make(map[peer.ID]retryState),
		recoveryWake: make(chan struct{}, 1),
		dialSem:      make(chan struct{}, 2),
		isBootstrap:  options.Bootstrap,
		registryPath: options.RegistryPath,
	}
	n.registry = newRegistry(h.ID().String())
	if err := n.registry.load(options.RegistryPath, time.Now()); err != nil {
		n.registryLoadErr = err
	}
	if bootstrapInfo != nil {
		known := make([]string, 0, len(bootstrapInfo.Addrs))
		for _, address := range bootstrapInfo.Addrs {
			known = append(known, address.String())
		}
		n.registry.addConfiguredEntry(bootstrapInfo.ID.String(), known, time.Now())
	}
	n.restorePeerstore(time.Now())
	if bootstrapInfo != nil {
		n.bootstrap = bootstrapInfo.ID
	}
	roles := []string{"peer"}
	if options.Bootstrap {
		roles = append(roles, "bootstrap")
	}
	version := options.Version
	if version == "" {
		version = "0.4.0"
	}
	n.control = control.New(h, version, roles)
	n.control.ConfigureExchange(n.receivedState, n.provideExchange, n.receivedExchange)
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
		ConnectedF: func(_ network.Network, conn network.Conn) { n.connectionChanged("connected", conn.RemotePeer()) },
		DisconnectedF: func(_ network.Network, conn network.Conn) {
			if len(h.Network().ConnsToPeer(conn.RemotePeer())) == 0 {
				n.connectionChanged("disconnected", conn.RemotePeer())
			}
		},
	}
	h.Network().Notify(n.notifier)
	cleanupHost = false
	if n.registryLoadErr != nil {
		n.emit(Event{Kind: "registry-load-failed", Err: n.registryLoadErr})
	}
	n.workers.Add(1)
	go n.runRecovery()
	n.workers.Add(1)
	go n.runPingQueue()
	n.workers.Add(1)
	go n.runSync()
	n.workers.Add(1)
	go n.runAddressUpdates()
	n.startDiscovery(pornaulDHT)
	return n, nil
}

// PeerID returns this host's stable libp2p peer ID.
func (n *Node) PeerID() string { return n.host.ID().String() }

// ControlState requests the latest validated control declaration from a connected peer.
func (n *Node) ControlState(ctx context.Context, id peer.ID) (control.State, error) {
	return n.control.Fetch(ctx, id)
}

// CachedControlState returns the last validated declaration, if available.
func (n *Node) CachedControlState(id peer.ID) (control.State, bool) { return n.control.RemoteState(id) }

// ListenAddresses returns the host's listening addresses with its peer ID appended.
func (n *Node) ListenAddresses() []string {
	addrs := n.host.Addrs()
	result := make([]string, len(addrs))
	for i, address := range addrs {
		result[i] = address.Encapsulate(mustPeerID(n.PeerID())).String()
	}
	return result
}

// Events returns the stream of best-effort connection and discovery events.
func (n *Node) Events() <-chan Event { return n.events }

// ConnectionCount returns the current number of connected peers.
func (n *Node) ConnectionCount() int { return len(n.host.Network().Peers()) }

// Snapshot gathers current routing, address, connection, and latency information.
func (n *Node) Snapshot() Snapshot {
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
	result := Snapshot{
		PeerID:          n.host.ID(),
		ListenAddresses: n.ListenAddresses(),
		RoutingPeers:    routes,
		Roles:           roles,
		BootstrapReady:  bootstrapActive && dhtServing && len(n.host.Addrs()) > 0,
		Reachability:    "unknown",
		DHTMode:         "auto-server",
		DHTServing:      dhtServing,
		ControlReady:    controlReady,
		ControlRevision: n.control.LocalState().Revision,
		PeerRecords:     peerRecords,
		Neighbors:       neighbors,
		Routes:          routeEntries,
		Recovery:        n.recoverySnapshot(),
	}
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
	for _, record := range peerRecords {
		id, err := peer.Decode(record.PeerID)
		if err == nil {
			ids[id] = struct{}{}
			registryByID[id] = record
		}
	}
	n.discoveredMu.Lock()
	for id := range n.discovered {
		ids[id] = struct{}{}
	}
	n.discoveredMu.Unlock()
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
		addresses := make([]string, 0, len(peerInfo.Addrs))
		for _, address := range peerInfo.Addrs {
			addresses = append(addresses, address.String())
		}
		if len(addresses) == 0 {
			addresses = append(addresses, registryByID[id].Addresses...)
		}
		connected := n.Connected(id)
		if connected {
			result.ConnectedPeers++
		}
		result.KnownPeers = append(result.KnownPeers, PeerSummary{
			PeerID:       id,
			Addresses:    addresses,
			Connected:    connected,
			Bootstrap:    id == n.bootstrap,
			RTT:          n.latencies[id],
			LastActivity: n.lastActivity[id],
		})
	}
	return result
}

// Connected reports whether the node currently has a connection to id.
func (n *Node) Connected(id peer.ID) bool {
	return n.host.Network().Connectedness(id) == network.Connected
}

// Connect attempts a direct libp2p connection using validated known addresses.
func (n *Node) Connect(ctx context.Context, id peer.ID) error {
	if ctx == nil {
		return fmt.Errorf("connect context is required")
	}
	if id == "" || id == n.host.ID() {
		return fmt.Errorf("a remote peer ID is required")
	}
	if n.Connected(id) {
		return nil
	}
	info := n.host.Peerstore().PeerInfo(id)
	for _, record := range n.registry.peerSnapshot() {
		if record.PeerID == id.String() {
			info.Addrs = append(info.Addrs, usableRecordAddresses(record, time.Now())...)
			break
		}
	}
	if len(info.Addrs) == 0 {
		return fmt.Errorf("no usable known addresses for peer %s; add a current entry point", id)
	}
	connectCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	select {
	case n.dialSem <- struct{}{}:
		defer func() { <-n.dialSem }()
	case <-connectCtx.Done():
		return connectCtx.Err()
	}
	if err := n.host.Connect(connectCtx, info); err != nil {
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
		n.latencies[id] = result.RTT
		n.lastActivity[id] = time.Now()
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
		n.roleMu.Lock()
		defer n.roleMu.Unlock()
		n.cancel()
		n.workers.Wait()
		n.host.Network().StopNotify(n.notifier)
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
		if err := n.host.Close(); err != nil {
			n.closeErr = errors.Join(n.closeErr, fmt.Errorf("close libp2p host: %w", err))
		}
	})
	return n.closeErr
}

func (n *Node) connectionChanged(kind string, id peer.ID) {
	if kind == "connected" {
		var addresses []string
		for _, conn := range n.host.Network().ConnsToPeer(id) {
			addresses = append(addresses, conn.RemoteMultiaddr().String())
		}
		n.registry.markConnected(id.String(), addresses, time.Now())
		n.refreshNeighbor(id)
		n.queueSync(id, false)
	} else if kind == "disconnected" {
		for _, route := range n.registry.verifiedRoutesVia(id.String(), time.Now()) {
			destination, err := peer.Decode(route.Destination)
			if err == nil {
				n.emit(Event{Kind: "route-unavailable", PeerID: destination, NextHop: id, Connections: n.ConnectionCount()})
			}
		}
		n.refreshNeighbor(id)
	}
	n.stateMu.Lock()
	n.lastActivity[id] = time.Now()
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
	n.emit(Event{Kind: kind, PeerID: id, Connections: n.ConnectionCount()})
	n.wakeRecovery()
	if kind == "connected" {
		select {
		case n.pingQueue <- id:
		default:
		}
	}
}

func (n *Node) emit(event Event) {
	select {
	case n.events <- event:
	default:
	}
}

func (n *Node) startDiscovery(active *dht.IpfsDHT) {
	n.workers.Add(1)
	go n.runDiscovery(n.ctx, active, routingdiscovery.NewRoutingDiscovery(active))
}

func (n *Node) runDiscovery(runCtx context.Context, active *dht.IpfsDHT, discovery *routingdiscovery.RoutingDiscovery) {
	defer n.workers.Done()
	nextAdvertisement := time.Time{}
	for runCtx.Err() == nil {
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
					nextAdvertisement = time.Now().Add(interval)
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
						n.host.Peerstore().AddAddrs(info.ID, info.Addrs, peerstore.TempAddrTTL)
						n.wakeRecovery()
					}
				}
			}
			cancel()
		}
	nextCycle:
		if !waitContext(runCtx, discoveryInterval) {
			return
		}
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
	addresses := make([]string, 0, len(info.Addrs))
	for _, address := range info.Addrs {
		addresses = append(addresses, address.String())
	}
	n.registry.observeHint(control.PeerHint{PeerID: id.String(), Addresses: addresses}, "dht", time.Now())
	n.stateMu.Lock()
	n.lastActivity[id] = time.Now()
	n.stateMu.Unlock()
	n.discoveredMu.Lock()
	_, known := n.discovered[id]
	n.discovered[id] = time.Now()
	n.discoveredMu.Unlock()
	if !known {
		n.emit(Event{Kind: "peer-discovered", PeerID: id, Connections: n.ConnectionCount()})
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
