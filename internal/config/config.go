// Package config parses command-line configuration for the Pornaul node.
package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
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
	Daemon                      bool
	Profile                     string
	Relay                       bool
	RelayMode                   string
	RelayMaxReservations        int
	RelayMaxCircuits            int
	RelayCircuitsPerPeer        int
	RelayReservationTTL         time.Duration
	RelayCircuitDuration        time.Duration
	RelayCircuitBytes           int64
	WSSTLSCertFile              string
	WSSTLSKeyFile               string
	RelayDiagnostic             bool
	ForceRelay                  string
	BlockDirectPeer             string
	BlockOutboundDirectPeer     string
	RelayOnlyPeer               string
	DisableHolePunching         bool
	HolePunchLocalTest          bool
	STUNMode                    string
	STUNDiagnostic              bool
	ExternalSTUNMode            string
	ExternalSTUNAllowRussian    bool
	ExternalSTUNDenyRussian     bool
	ExternalSTUNProviders       []string
	ExternalSTUNOnlyProvider    string // transient provider restriction; intentionally not persisted
	LabSTUNProvider             string
	EnableLANDiscovery          bool
	CoordinationService         bool
}

type labConfigFlags struct {
	localSTUNProvider string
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

type stringListFlag []string

func (l *stringListFlag) String() string { return strings.Join(*l, ",") }

func (l *stringListFlag) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("provider endpoint must not be empty")
	}
	*l = append(*l, value)
	return nil
}

// Parse reads command-line flags. Listen addresses are comma-separated libp2p multiaddresses.
func Parse(args []string) (Config, error) {
	flags := flag.NewFlagSet("pornaul", flag.ContinueOnError)
	flags.SetOutput(new(strings.Builder))
	var listen listenFlag
	flags.Var(&listen, "listen", "libp2p listen multiaddress; may be repeated or comma-separated")
	identity := flags.String("identity", "data/identity.key", "path to the node's private identity key")
	portMappingMode := flags.String("port-mapping", DefaultPortMappingMode, "automatic router port mapping: enabled or disabled")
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
	wssTLSCertFile := flags.String("wss-tls-cert", "", "optional WebPKI certificate chain for secure WebSocket listeners; Peer-ID-bound certificates are automatic")
	wssTLSKeyFile := flags.String("wss-tls-key", "", "private key matching -wss-tls-cert for optional WebPKI mode")
	relayDiagnostic := flags.Bool("relay-diagnostic", false, "enable explicit local Circuit Relay diagnostics")
	forceRelay := flags.String("relay-force", "", "diagnostic: reserve on this relay /p2p/<peer-id> multiaddress")
	blockDirect := flags.String("relay-block-direct", "", "diagnostic: block direct connections to this Peer ID")
	blockOutboundDirect := flags.String("relay-block-outbound-direct", "", "diagnostic: block outbound direct connections to this Peer ID; inbound and relay connections remain allowed")
	relayOnly := flags.String("relay-only", "", "diagnostic: allow direct connections only to this relay Peer ID")
	disableHolePunching := flags.Bool("no-hole-punch", false, "disable libp2p DCUtR hole punching")
	holePunchLocalTest := flags.Bool("hole-punch-local-test", false, "diagnostic: exercise DCUtR on loopback after a relay connection")
	stunMode := flags.String("stun-mode", "auto", "Distributed STUN service policy: auto, enabled, or disabled")
	stunDiagnostic := flags.Bool("stun-diagnostic", false, "allow one-shot STUN probes of explicitly selected connected peers for local testing")
	externalSTUNMode := flags.String("external-stun-mode", "auto", "External STUN fallback: auto on demand (default), disabled, or manual")
	externalSTUNOnlyProvider := flags.String("external-stun-only-provider", "", "restrict external STUN requests to exactly one host:port for this run")
	lanDiscovery := flags.Bool("lan-discovery", false, "discover and connect to peers on matching private LAN subnets with mDNS")
	coordinationService := flags.Bool("coordination-service", false, "opt in to providing bounded, session-scoped NAT.3 coordination to authenticated peers")
	externalSTUNAllowRussian := flags.Bool("external-stun-allow-russian", false, "explicitly allow Russian external STUN providers (off by default)")
	externalSTUNDenyRussian := flags.Bool("external-stun-deny-russian", false, "prohibit Russian external STUN providers regardless of other settings")
	var externalSTUNProviders stringListFlag
	flags.Var(&externalSTUNProviders, "external-stun-provider", "custom STUN endpoint host:port; prefix with ru@ to classify as Russian; may be repeated")
	var labFlags labConfigFlags
	registerLabConfigFlags(flags, &labFlags)
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	listenWasProvided := len(listen) > 0
	portMappingWasProvided := false
	lanDiscoveryWasProvided := false
	coordinationServiceWasProvided := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "port-mapping":
			portMappingWasProvided = true
		case "lan-discovery":
			lanDiscoveryWasProvided = true
		case "coordination-service":
			coordinationServiceWasProvided = true
		}
	})
	addresses := []string(listen)
	if len(addresses) == 0 {
		addresses = defaultListenAddresses(*bootstrap)
	}
	if strings.TrimSpace(*identity) == "" {
		return Config{}, errors.New("identity path must not be empty")
	}
	if *portMappingMode != "enabled" && *portMappingMode != "disabled" {
		return Config{}, errors.New("-port-mapping must be enabled or disabled")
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
		saved, found, err := LoadProfileForStartup(*profile)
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
	if !*relayDiagnostic && (*forceRelay != "" || *blockDirect != "" || *blockOutboundDirect != "" || *relayOnly != "") {
		return Config{}, errors.New("relay diagnostic options require -relay-diagnostic")
	}
	if *holePunchLocalTest && (!*relayDiagnostic || *forceRelay == "" || *relayOnly == "" || *disableHolePunching) {
		return Config{}, errors.New("-hole-punch-local-test requires -relay-diagnostic, -relay-force, and -relay-only; hole punching must be enabled")
	}
	if *stunMode != "auto" && *stunMode != "enabled" && *stunMode != "disabled" {
		return Config{}, errors.New("-stun-mode must be auto, enabled, or disabled")
	}
	if *externalSTUNMode != "disabled" && *externalSTUNMode != "auto" && *externalSTUNMode != "manual" {
		return Config{}, errors.New("-external-stun-mode must be disabled, auto, or manual")
	}
	if len(externalSTUNProviders) > 8 {
		return Config{}, errors.New("at most 8 custom external STUN providers are supported")
	}
	for _, provider := range externalSTUNProviders {
		endpoint := strings.TrimPrefix(provider, "ru@")
		if strings.Contains(provider, "@") && !strings.HasPrefix(provider, "ru@") {
			return Config{}, fmt.Errorf("invalid external STUN provider classification %q", provider)
		}
		if err := validateExternalSTUNEndpoint(endpoint); err != nil {
			return Config{}, fmt.Errorf("invalid external STUN provider %q: %w", provider, err)
		}
	}
	if *externalSTUNOnlyProvider != "" {
		if strings.Contains(*externalSTUNOnlyProvider, "@") {
			return Config{}, errors.New("-external-stun-only-provider accepts host:port without provider classification")
		}
		if err := validateExternalSTUNEndpoint(*externalSTUNOnlyProvider); err != nil {
			return Config{}, fmt.Errorf("invalid -external-stun-only-provider: %w", err)
		}
	}
	cfg := Config{ListenAddresses: addresses, PortMappingMode: *portMappingMode, PreferredUDPListenAddresses: preferredUDPListenAddresses, IdentityPath: *identity, Bootstrap: *bootstrap, BootstrapPeer: strings.TrimSpace(*bootstrapPeer), NetworkID: NetworkID, NetworkFile: strings.TrimSpace(*networkFile), Headless: *headless, Profile: *profile, Relay: *relay, RelayMode: *relayMode, RelayMaxReservations: *relayReservations, RelayMaxCircuits: *relayCircuits, RelayCircuitsPerPeer: *relayCircuitsPerPeer, RelayReservationTTL: *relayReservationTTL, RelayCircuitDuration: *relayDuration, RelayCircuitBytes: *relayBytes, WSSTLSCertFile: strings.TrimSpace(*wssTLSCertFile), WSSTLSKeyFile: strings.TrimSpace(*wssTLSKeyFile), RelayDiagnostic: *relayDiagnostic, ForceRelay: strings.TrimSpace(*forceRelay), BlockDirectPeer: strings.TrimSpace(*blockDirect), BlockOutboundDirectPeer: strings.TrimSpace(*blockOutboundDirect), RelayOnlyPeer: strings.TrimSpace(*relayOnly), DisableHolePunching: *disableHolePunching, HolePunchLocalTest: *holePunchLocalTest, STUNMode: *stunMode, STUNDiagnostic: *stunDiagnostic, ExternalSTUNMode: *externalSTUNMode, ExternalSTUNAllowRussian: *externalSTUNAllowRussian, ExternalSTUNDenyRussian: *externalSTUNDenyRussian, ExternalSTUNProviders: slices.Clone(externalSTUNProviders), ExternalSTUNOnlyProvider: *externalSTUNOnlyProvider, LabSTUNProvider: strings.TrimSpace(labFlags.localSTUNProvider), EnableLANDiscovery: *lanDiscovery, CoordinationService: *coordinationService}
	if *profile != "" {
		var explicitExternalMode, explicitRussianAllow, explicitRussianDeny, explicitExternalProviders bool
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "external-stun-mode":
				explicitExternalMode = true
			case "external-stun-allow-russian":
				explicitRussianAllow = true
			case "external-stun-deny-russian":
				explicitRussianDeny = true
			case "external-stun-provider":
				explicitExternalProviders = true
			}
		})
		if saved, found, err := LoadProfileForStartup(*profile); err != nil {
			return Config{}, fmt.Errorf("load profile %q: %w", *profile, err)
		} else if found {
			if !portMappingWasProvided && saved.PortMappingMode != "" {
				cfg.PortMappingMode = saved.PortMappingMode
			}
			if !lanDiscoveryWasProvided {
				cfg.EnableLANDiscovery = saved.EnableLANDiscovery
			}
			if !coordinationServiceWasProvided {
				cfg.CoordinationService = saved.CoordinationService
			}
			var explicitWSSCert, explicitWSSKey bool
			flags.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "wss-tls-cert":
					explicitWSSCert = true
				case "wss-tls-key":
					explicitWSSKey = true
				}
			})
			if !explicitWSSCert {
				cfg.WSSTLSCertFile = saved.WSSTLSCertFile
			}
			if !explicitWSSKey {
				cfg.WSSTLSKeyFile = saved.WSSTLSKeyFile
			}
			if !explicitExternalMode && saved.ExternalSTUNMode != "" {
				cfg.ExternalSTUNMode = saved.ExternalSTUNMode
			}
			if !explicitRussianAllow {
				cfg.ExternalSTUNAllowRussian = saved.ExternalSTUNAllowRussian
			}
			if !explicitRussianDeny {
				cfg.ExternalSTUNDenyRussian = saved.ExternalSTUNDenyRussian
			}
			if !explicitExternalProviders {
				cfg.ExternalSTUNProviders = slices.Clone(saved.ExternalSTUNProviders)
			}
		}
	}
	if err := applyLabConfigFlags(&cfg, labFlags); err != nil {
		return Config{}, err
	}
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
	if err := validateWSSListenerConfig(cfg.ListenAddresses, cfg.WSSTLSCertFile, cfg.WSSTLSKeyFile); err != nil {
		return Config{}, err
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
		"/ip4/0.0.0.0/tcp/" + port + "/wss",
		"/ip6/::/tcp/" + port + "/wss",
		"/ip4/0.0.0.0/udp/" + port + "/quic-v1",
		"/ip6/::/udp/" + port + "/quic-v1",
		// WebRTC Direct owns a dedicated UDP socket. It cannot share the QUIC
		// socket, so keep its listener ephemeral and let the existing mapping
		// manager treat it as an ordinary bounded UDP listener.
		"/ip4/0.0.0.0/udp/0/webrtc-direct",
		"/ip6/::/udp/0/webrtc-direct",
	}
}

// DefaultPeerConfig creates a new peer profile with an OS-assigned listening port.
func DefaultPeerConfig() (Config, error) {
	return NewPeerProfileConfig("default")
}

// NewPeerProfileConfig returns conservative peer defaults for a new named
// profile. It does not create the profile directory or identity file.
func NewPeerProfileConfig(profile string) (Config, error) {
	profileDir, err := ProfileDir(profile)
	if err != nil {
		return Config{}, err
	}
	return Config{
		ListenAddresses: defaultListenAddresses(false),
		PortMappingMode: DefaultPortMappingMode,
		IdentityPath:    filepath.Join(profileDir, "identity.key"),
		Profile:         profile,
		NetworkID:       NetworkID, RelayMode: "auto",
		STUNMode:             "auto",
		ExternalSTUNMode:     "auto",
		RelayMaxReservations: 128, RelayMaxCircuits: 16, RelayCircuitsPerPeer: 4,
		RelayReservationTTL: time.Hour, RelayCircuitDuration: 2 * time.Minute, RelayCircuitBytes: 128 * 1024,
	}, nil
}

func validateExternalSTUNEndpoint(endpoint string) error {
	host, portText, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" || portText == "" {
		return errors.New("expected host:port")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("invalid UDP port")
	}
	if strings.ContainsAny(host, "/\\ \t\r\n") {
		return errors.New("invalid host")
	}
	return nil
}

func MergeEntryPoints(config Config, points []string) Config {
	for _, point := range points {
		if !slices.Contains(config.EntryPoints, point) {
			config.EntryPoints = append(config.EntryPoints, point)
		}
	}
	return config
}
