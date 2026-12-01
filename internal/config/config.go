// Package config parses command-line configuration for the Pornaul node.
package config

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultPortMappingMode is the temporary policy for research builds.
const DefaultPortMappingMode = "enabled"

// Config contains the settings needed to start one libp2p host.
type Config struct {
	ListenAddresses             []string
	PortMappingMode             string
	PreferredUDPListenAddresses []string
	IdentityPath                string
	Bootstrap                   bool
	BootstrapPeer               string
	AdvancedInvite              *AdvancedInvite
	EntryPoints                 []string
	NetworkID                   string
	NetworkFile                 string
	Headless                    bool
	Profile                     string
	Relay                       bool
	RelayMode                   string
	RelayMaxReservations        int
	RelayMaxCircuits            int
	RelayCircuitsPerPeer        int
	RelayReservationTTL         time.Duration
	RelayCircuitDuration        time.Duration
	RelayCircuitBytes           int64
	RelayDiagnostic             bool
	ForceRelay                  string
	BlockDirectPeer             string
	RelayOnlyPeer               string
	DisableHolePunching         bool
	HolePunchLocalTest          bool
	STUNMode                    string
	STUNDiagnostic              bool
}

type listenFlag []string

func (l *listenFlag) String() string { return strings.Join(*l, ",") }

func (l *listenFlag) Set(value string) error {
	for _, address := range strings.Split(value, ",") {
		address = strings.TrimSpace(address)
		if address == "" {
			return errors.New("listen addresses must not contain empty entries")
		}
		*l = append(*l, address)
	}
	return nil
}

// Parse reads command-line flags. Listen addresses are comma-separated libp2p multiaddresses.
func Parse(args []string) (Config, error) {
	flags := flag.NewFlagSet("pornaul", flag.ContinueOnError)
	flags.SetOutput(new(strings.Builder))
	var listen listenFlag
	flags.Var(&listen, "listen", "libp2p listen multiaddress; may be repeated or comma-separated")
	identity := flags.String("identity", "data/identity.key", "path to the node's private identity key")
	bootstrap := flags.Bool("bootstrap", false, "advertise the Bootstrap entry-point role")
	bootstrapPeer := flags.String("bootstrap-peer", "", "entry peer multiaddress or prnlconnect:// invitation")
	networkFile := flags.String("network-config", "", "import a portable network.json invitation")
	headless := flags.Bool("headless", false, "run without the interactive terminal dashboard")
	profile := flags.String("profile", "", "named local node profile (separate identity and settings)")
	relay := flags.Bool("relay", false, "legacy alias for -relay-mode enabled")
	relayMode := flags.String("relay-mode", "auto", "Relay Service policy: auto, enabled, or disabled")
	relayReservations := flags.Int("relay-max-reservations", 128, "maximum active relay reservations")
	relayCircuits := flags.Int("relay-max-circuits", 16, "maximum active circuits globally and per peer")
	relayCircuitsPerPeer := flags.Int("relay-circuits-per-peer", 4, "maximum active relay circuits involving one participant")
	relayReservationTTL := flags.Duration("relay-reservation-ttl", time.Hour, "relay reservation lifetime (renewed by libp2p clients)")
	relayDuration := flags.Duration("relay-circuit-duration", 2*time.Minute, "maximum circuit duration")
	relayBytes := flags.Int64("relay-circuit-bytes", 128*1024, "maximum bytes per circuit direction")
	relayDiagnostic := flags.Bool("relay-diagnostic", false, "enable explicit local Circuit Relay diagnostics")
	forceRelay := flags.String("relay-force", "", "diagnostic: reserve on this relay /p2p/<peer-id> multiaddress")
	blockDirect := flags.String("relay-block-direct", "", "diagnostic: block direct connections to this Peer ID")
	relayOnly := flags.String("relay-only", "", "diagnostic: allow direct connections only to this relay Peer ID")
	disableHolePunching := flags.Bool("no-hole-punch", false, "disable libp2p DCUtR hole punching")
	holePunchLocalTest := flags.Bool("hole-punch-local-test", false, "diagnostic: exercise DCUtR on loopback after a relay connection")
	stunMode := flags.String("stun-mode", "auto", "Distributed STUN service policy: auto, enabled, or disabled")
	stunDiagnostic := flags.Bool("stun-diagnostic", false, "allow one-shot STUN probes of explicitly selected connected peers for local testing")
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	listenWasProvided := len(listen) > 0
	addresses := []string(listen)
	if len(addresses) == 0 {
		addresses = defaultListenAddresses(*bootstrap)
	}
	if strings.TrimSpace(*identity) == "" {
		return Config{}, errors.New("identity path must not be empty")
	}
	perPeerExplicit := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "relay-circuits-per-peer" {
			perPeerExplicit = true
		}
	})
	if !perPeerExplicit && *relayCircuitsPerPeer > *relayCircuits {
		*relayCircuitsPerPeer = *relayCircuits
	}
	if *profile != "" {
		profileDir, err := ProfileDir(*profile)
		if err != nil {
			return Config{}, err
		}
		if *identity == "data/identity.key" {
			*identity = filepath.Join(profileDir, "identity.key")
		}
	}
	var preferredUDPListenAddresses []string
	if *profile != "" && !listenWasProvided {
		saved, found, err := LoadProfile(*profile)
		if err != nil {
			return Config{}, fmt.Errorf("load profile %q: %w", *profile, err)
		}
		if found {
			preferredUDPListenAddresses = append(preferredUDPListenAddresses, saved.PreferredUDPListenAddresses...)
		}
	}
	if *relayReservations < 1 || *relayReservations > 4096 || *relayCircuits < 1 || *relayCircuits > 128 || *relayCircuitsPerPeer < 1 || *relayCircuitsPerPeer > *relayCircuits || *relayReservationTTL < time.Minute || *relayReservationTTL > 24*time.Hour || *relayDuration < time.Second || *relayDuration > time.Hour || *relayBytes < 1024 || *relayBytes > 1<<30 {
		return Config{}, errors.New("relay resource limits are outside supported bounds")
	}
	if *relayMode != "auto" && *relayMode != "enabled" && *relayMode != "disabled" {
		return Config{}, errors.New("relay mode must be auto, enabled, or disabled")
	}
	if *relay && *relayMode == "disabled" {
		return Config{}, errors.New("-relay conflicts with -relay-mode disabled")
	}
	if *relay {
		*relayMode = "enabled"
	}
	if !*relayDiagnostic && (*forceRelay != "" || *blockDirect != "" || *relayOnly != "") {
		return Config{}, errors.New("relay diagnostic options require -relay-diagnostic")
	}
	if *holePunchLocalTest && (!*relayDiagnostic || *forceRelay == "" || *relayOnly == "" || *disableHolePunching) {
		return Config{}, errors.New("-hole-punch-local-test requires -relay-diagnostic, -relay-force, and -relay-only; hole punching must be enabled")
	}
	if *stunMode != "auto" && *stunMode != "enabled" && *stunMode != "disabled" {
		return Config{}, errors.New("-stun-mode must be auto, enabled, or disabled")
	}
	cfg := Config{ListenAddresses: addresses, PortMappingMode: DefaultPortMappingMode, PreferredUDPListenAddresses: preferredUDPListenAddresses, IdentityPath: *identity, Bootstrap: *bootstrap, BootstrapPeer: strings.TrimSpace(*bootstrapPeer), NetworkID: NetworkID, NetworkFile: strings.TrimSpace(*networkFile), Headless: *headless, Profile: *profile, Relay: *relay, RelayMode: *relayMode, RelayMaxReservations: *relayReservations, RelayMaxCircuits: *relayCircuits, RelayCircuitsPerPeer: *relayCircuitsPerPeer, RelayReservationTTL: *relayReservationTTL, RelayCircuitDuration: *relayDuration, RelayCircuitBytes: *relayBytes, RelayDiagnostic: *relayDiagnostic, ForceRelay: strings.TrimSpace(*forceRelay), BlockDirectPeer: strings.TrimSpace(*blockDirect), RelayOnlyPeer: strings.TrimSpace(*relayOnly), DisableHolePunching: *disableHolePunching, HolePunchLocalTest: *holePunchLocalTest, STUNMode: *stunMode, STUNDiagnostic: *stunDiagnostic}
	if strings.HasPrefix(strings.ToLower(cfg.BootstrapPeer), ConnectURIScheme+":") {
		target, err := ParseConnectTarget(cfg.BootstrapPeer)
		if err != nil {
			return Config{}, fmt.Errorf("bootstrap connect link: %w", err)
		}
		if target.AdvancedInvite != nil {
			cfg.AdvancedInvite = target.AdvancedInvite
			cfg.BootstrapPeer = ""
		} else {
			cfg.BootstrapPeer = target.Addresses[0]
			cfg.EntryPoints = append(cfg.EntryPoints, target.Addresses...)
		}
	}
	if cfg.NetworkFile != "" {
		network, err := ReadNetworkConfig(cfg.NetworkFile)
		if err != nil {
			return Config{}, err
		}
		cfg.NetworkID = network.NetworkID
		cfg.EntryPoints = append(cfg.EntryPoints, network.EntryPoints...)
	}
	entryPoints := slices.Clone(cfg.EntryPoints)
	cfg.EntryPoints = nil
	cfg = MergeEntryPoints(cfg, entryPoints)
	if len(cfg.EntryPoints) > 32 {
		return Config{}, errors.New("configuration contains more than 32 distinct entry points")
	}
	return cfg, nil
}

func defaultListenAddresses(bootstrap bool) []string {
	port := "0"
	if bootstrap {
		port = "4001"
	}
	return []string{
		"/ip4/0.0.0.0/tcp/" + port,
		"/ip6/::/tcp/" + port,
		"/ip4/0.0.0.0/udp/" + port + "/quic-v1",
		"/ip6/::/udp/" + port + "/quic-v1",
	}
}

// DefaultPeerConfig creates a new peer profile with an OS-assigned listening port.
func DefaultPeerConfig() (Config, error) {
	profileDir, err := ProfileDir("default")
	if err != nil {
		return Config{}, err
	}
	return Config{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1", "/ip6/::/udp/0/quic-v1"},
		PortMappingMode: DefaultPortMappingMode,
		IdentityPath:    filepath.Join(profileDir, "identity.key"),
		Profile:         "default",
		NetworkID:       NetworkID, RelayMode: "auto",
		STUNMode:             "auto",
		RelayMaxReservations: 128, RelayMaxCircuits: 16, RelayCircuitsPerPeer: 4,
		RelayReservationTTL: time.Hour, RelayCircuitDuration: 2 * time.Minute, RelayCircuitBytes: 128 * 1024,
	}, nil
}

func MergeEntryPoints(config Config, points []string) Config {
	for _, point := range points {
		if !slices.Contains(config.EntryPoints, point) {
			config.EntryPoints = append(config.EntryPoints, point)
		}
	}
	return config
}
