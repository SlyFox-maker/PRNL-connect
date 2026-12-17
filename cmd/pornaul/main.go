package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/node"
	"github.com/pornaul/pornaul/internal/tui"
)

const version = "0.5.15"

func run(args []string) error {
	if len(args) > 0 && args[0] == "help" {
		if len(args) > 1 && strings.EqualFold(args[1], "automation") {
			_, err := io.WriteString(os.Stdout, automationHelpText())
			return err
		}
		_, err := io.WriteString(os.Stdout, applicationHelpText())
		return err
	}
	if hasHelpFlag(args) {
		if len(args) > 0 && args[0] == "daemon" && len(args) > 1 && args[1] == "start" {
			_, err := io.WriteString(os.Stdout, applicationHelpText())
			return err
		}
		if len(args) > 0 && isAutomationCommand(args[0]) {
			_, err := io.WriteString(os.Stdout, automationHelpText())
			return err
		}
		_, err := io.WriteString(os.Stdout, applicationHelpText())
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) > 0 && args[0] == "daemon" && len(args) > 1 && args[1] == "start" {
		cfg, err := daemonStartupConfig(args[2:])
		if err != nil {
			return err
		}
		cfg.Headless = true
		cfg.Daemon = true
		if cfg.Profile == "" {
			return errors.New("daemon start requires a named profile; pass -profile <name>")
		}
		return startConfigured(ctx, cfg)
	}
	if isAutomationInvocation(args) {
		return runAutomationCLI(ctx, args)
	}
	if len(args) == 0 {
		if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
			return runStartupWizard(ctx)
		}
		cfg, configured, err := resolveNoArgumentStartup()
		if err != nil {
			return err
		}
		if configured {
			cfg.Headless = !isTerminal(os.Stdin) || !isTerminal(os.Stdout)
			err = startConfigured(ctx, cfg)
			if errors.Is(err, identity.ErrProfileInUse) && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
				return runStartupWizardForProfileConflict(ctx, cfg.Profile)
			}
			return err
		}
		if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
			return runStartupWizard(ctx)
		}
		return errors.New("no saved Pornaul profile or network.json invitation; run in a terminal for the startup wizard or provide CLI configuration")
	}
	cfg, err := config.Parse(args)
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	err = startConfigured(ctx, cfg)
	if errors.Is(err, tui.ErrReturnToWizard) && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		return runStartupWizard(ctx)
	}
	if errors.Is(err, identity.ErrProfileInUse) && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		return runStartupWizardForProfileConflict(ctx, cfg.Profile)
	}
	return err
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

func applicationHelpText() string {
	return `PRNL Connect v` + version + `

Usage:
  pornaul [options]
  pornaul help [automation]

Node options (use -name value or -name=value):
  -listen <multiaddr>                libp2p listen address; repeat or comma-separate
  -identity <path>                   node identity key file
  -profile <name>                    use a named local profile
  -bootstrap                         advertise the Bootstrap entry-point role
  -bootstrap-peer <multiaddr>        entry peer or Connect Link / invitation
  -network-config <path>             import a portable network invitation
  -headless                          run without the interactive dashboard
  -port-mapping enabled|disabled     automatic router mapping (default enabled)
  -relay                             legacy alias for -relay-mode enabled
  -relay-mode auto|enabled|disabled  Circuit Relay v2 policy
  -relay-max-reservations <count>    relay reservation limit
  -relay-max-circuits <count>        global relay circuit limit
  -relay-circuits-per-peer <count>   relay circuit limit per participant
  -relay-reservation-ttl <duration>  reservation lifetime
  -relay-circuit-duration <duration> maximum circuit lifetime
  -relay-circuit-bytes <count>       byte limit per circuit direction
  -stun-mode auto|enabled|disabled   distributed STUN policy
  -external-stun-mode auto|disabled|manual (default: auto; on-demand fallback)
  -external-stun-provider <host:port> add a provider; repeat as needed
  -external-stun-only-provider <host:port> restrict eligible provider requests to this endpoint for the run
  -external-stun-allow-russian       explicitly allow Russian STUN providers
  -external-stun-deny-russian        prohibit Russian STUN providers
  -lan-discovery                     opt in to private-subnet mDNS discovery
  -no-hole-punch                     disable libp2p DCUtR hole punching

Diagnostics (local testing only):
  -relay-diagnostic                  enable explicit local relay diagnostics
  -relay-force <multiaddr>           reserve on a selected relay
  -relay-block-direct <peer-id>      block direct connections to a peer
  -relay-block-outbound-direct <peer-id> block outbound direct only; inbound and relay paths remain allowed
  -relay-only <peer-id>              allow direct connections only to a relay
  -stun-diagnostic                   allow one-shot peer STUN probes
  -hole-punch-local-test             exercise DCUtR on loopback after Relay

Port mapping example: -port-mapping disabled
Automation CLI help: pornaul help automation
Help: -help, --help
` + labBuildHelpText()
}

func automationHelpText() string {
	return `PRNL Connect Automation CLI

Usage:
  pornaul [--profile <name>] [--json|--human] [--timeout <duration>] <command> [arguments]
  pornaul help automation

Options:
  --profile <name>       use an already-running named profile
  --json | --human      choose response format
  --timeout <duration>  bound a local IPC request
  --input FILE|-        read one complete invitation value from file or stdin
  --message TEXT        provide chat message text directly
  --output FILE         write token output without replacing an existing file
  --confirm-peer <id>   confirm the full signed participant ID for connect <URL>

Commands:
  status [summary], peers, connections, diagnostics, nat-profile, events
  nat test [full] | status | export <path> | cancel | record start|stop
  nat analyze <bundle.zip>  validate and summarize a sanitized bundle offline
  connect <peer-id>, disconnect <peer-id>, ping <peer-id>
  wait peer-connected <peer-id>
  invite [create] [v7]|accept|confirm|connect|update
  invite                 create the current compact signed Interactive Invite v7
  invite v4             create a real unpinned Interactive Invite v4
  invite v5             create a real unpinned ICE-assisted Interactive Invite v5
  invite v6             create the legacy signed prediction-capable Invite v6
  invite v7             explicitly create the current compact production Invite
  invite create v1|v2   explicitly create a legacy invite format
  connect <URL>         detect Invite or Accept; repeat with --confirm-peer after reviewing the full ID
  invite create v3 [expected-peer-id]
  invite import v3 --input FILE|-
  invite accept v3 <session-id> | import-accept v3 --input FILE|-
  invite confirm-responder v3 <session-id> <peer-id> | decline v3 <session-id>
  invite update v3 create <session-id> | import --input FILE|- | send <session-id> | approve <session-id>
  session status|cancel|refresh; session status v3 | cancel v3 <session-id>
  stun status|external
  chat send <peer-id> --message "Hello"
  chat send <peer-id> --input FILE|-
  chat list
  chat history <peer-id>
  daemon start|stop|status

Node commands use the named profile through local IPC. Daemon start restores an existing profile.
Invitation input must contain one complete value on one line. Use --output FILE
to create a token file without replacing an existing file, or --output - for
explicit raw output. Interactive Invite v3, v4, v5, v6, and v7 JSON responses redact token
values unless an output destination is selected. For v4/v5/v6/v7, a connect request
without --confirm-peer returns the full signed participant ID and performs no
acceptance or dial; repeat the same connect command with that exact ID. ICE in v5
does not replace libp2p authentication or Invite proof. V7 signed candidate refresh and
readiness messages use the same connect <URL> command. Current v6.1 can carry up to four
short-lived, low-priority predicted candidates when fresh same-socket evidence supports
them; inapplicable models are skipped and ordinary connectivity fallback remains. Legacy v3
responder identities retain their existing explicit confirmation flow.
Chat is one-to-one, in-memory for the current Core process, and Delivered means a
remote Chat Protocol acknowledgement. Use chat history only when message contents
are explicitly requested.
`
}

func daemonStartupConfig(args []string) (config.Config, error) {
	profile, onlyProfile := "", true
	for index := 0; index < len(args); index++ {
		value := args[index]
		switch {
		case value == "-profile" || value == "--profile":
			if index+1 >= len(args) || profile != "" {
				return config.Config{}, errors.New("daemon start requires one named profile")
			}
			index++
			profile = args[index]
		case strings.HasPrefix(value, "-profile=") || strings.HasPrefix(value, "--profile="):
			if profile != "" {
				return config.Config{}, errors.New("daemon start requires one named profile")
			}
			profile = strings.SplitN(value, "=", 2)[1]
		default:
			onlyProfile = false
		}
	}
	if onlyProfile {
		if profile == "" {
			saved, found, err := config.LoadStartupConfig()
			if err != nil {
				return config.Config{}, err
			}
			if !found {
				return config.Config{}, errors.New("daemon start needs a saved profile or -profile <name>")
			}
			saved.Daemon = true
			return saved, nil
		}
		saved, found, err := config.LoadProfileForStartup(profile)
		if err != nil {
			return config.Config{}, err
		}
		if !found {
			return config.Config{}, fmt.Errorf("profile %q has no saved startup configuration; configure it once in the Startup Wizard first", profile)
		}
		saved.Profile = profile
		saved.Daemon = true
		return saved, nil
	}
	cfg, err := config.Parse(args)
	if err != nil {
		return config.Config{}, fmt.Errorf("configuration: %w", err)
	}
	if cfg.Profile == "" {
		return config.Config{}, errors.New("daemon start requires a named profile; pass -profile <name>")
	}
	cfg.Daemon = true
	return cfg, nil
}

func resolveNoArgumentStartup() (config.Config, bool, error) {
	cfg, hasProfile, err := config.LoadStartupConfig()
	if err != nil {
		return config.Config{}, false, err
	}
	executable, _ := os.Executable()
	workingDirectory, _ := os.Getwd()
	profileForNetwork := cfg.Profile
	if !hasProfile {
		profileForNetwork = "default"
	}
	path, hasNetwork, err := config.DiscoverNetworkConfig(executable, workingDirectory, profileForNetwork)
	if err != nil {
		return config.Config{}, false, fmt.Errorf("network invitation: %w", err)
	}
	if hasNetwork {
		network, err := config.ReadNetworkConfig(path)
		if err != nil {
			return config.Config{}, false, err
		}
		if hasProfile && cfg.NetworkID != "" && cfg.NetworkID != network.NetworkID {
			return config.Config{}, false, fmt.Errorf("saved profile belongs to network %q; refusing to switch it to %q", cfg.NetworkID, network.NetworkID)
		}
		if !hasProfile {
			cfg, err = config.DefaultPeerConfig()
			if err != nil {
				return config.Config{}, false, err
			}
		}
		cfg.NetworkID = network.NetworkID
		cfg = config.MergeEntryPoints(cfg, network.EntryPoints)
		if len(cfg.EntryPoints) > 32 {
			return config.Config{}, false, errors.New("saved profile and network.json contain more than 32 distinct entry points")
		}
		cfg.NetworkFile = path
		return cfg, true, nil
	}
	if hasProfile {
		if cfg.NetworkID != "" && cfg.NetworkID != config.NetworkID {
			return config.Config{}, false, fmt.Errorf("saved profile belongs to unsupported network %q", cfg.NetworkID)
		}
		return cfg, true, nil
	}
	return config.Config{}, false, nil
}

func runStartupWizard(ctx context.Context) error {
	return runStartupWizardLoop(ctx, "", false)
}

func runStartupWizardForProfileConflict(ctx context.Context, profile string) error {
	return runStartupWizardLoop(ctx, profile, true)
}

func runStartupWizardLoop(ctx context.Context, profile string, identityConflict bool) error {
	first := true
	for {
		var cfg config.Config
		var selected bool
		var err error
		if first {
			if identityConflict {
				cfg, selected, err = tui.RunWizardAfterProfileConflict(ctx, version, profile)
			} else {
				cfg, selected, err = tui.RunWizard(ctx, version)
			}
			first = false
		} else {
			cfg, selected, err = tui.RunWizard(ctx, version)
		}
		if err != nil {
			return err
		}
		if !selected {
			return nil
		}
		err = startConfigured(ctx, cfg)
		if errors.Is(err, tui.ErrReturnToWizard) {
			continue
		}
		if errors.Is(err, identity.ErrProfileInUse) {
			profile, identityConflict, first = cfg.Profile, true, true
			continue
		}
		return err
	}
}

func startConfigured(ctx context.Context, cfg config.Config) error {
	if err := validateBuildRuntime(cfg); err != nil {
		return err
	}
	for {
		err := startConfiguredOnce(ctx, cfg)
		if !errors.Is(err, tui.ErrRestartCore) {
			return err
		}
		if cfg.Profile == "" {
			return errors.New("cannot restart an unnamed CLI configuration; save this node as a profile first")
		}
		profileName := cfg.Profile
		reloaded, found, err := config.LoadProfileForStartup(profileName)
		if err != nil {
			return fmt.Errorf("reload profile after Settings change: %w", err)
		}
		if !found {
			return fmt.Errorf("profile %q disappeared before restart", profileName)
		}
		reloaded.Profile = profileName
		cfg = reloaded
	}
}

func startConfiguredOnce(ctx context.Context, cfg config.Config) error {
	nodeCtx, cancelNode := context.WithCancel(ctx)
	defer cancelNode()
	if cfg.NetworkID == "" {
		cfg.NetworkID = config.NetworkID
	}
	if cfg.RelayMode == "" {
		cfg.RelayMode = "auto"
	}
	if cfg.STUNMode == "" {
		cfg.STUNMode = "auto"
	}
	if cfg.ExternalSTUNMode == "" {
		cfg.ExternalSTUNMode = "auto"
	}
	if cfg.PortMappingMode == "" {
		cfg.PortMappingMode = config.DefaultPortMappingMode
	}
	if cfg.RelayMaxReservations == 0 {
		limits := node.DefaultRelayLimits()
		cfg.RelayMaxReservations = limits.MaxReservations
		cfg.RelayMaxCircuits = limits.MaxCircuits
		cfg.RelayCircuitsPerPeer = limits.MaxCircuitsPerPeer
		cfg.RelayReservationTTL = limits.ReservationTTL
		cfg.RelayCircuitDuration = limits.CircuitDuration
		cfg.RelayCircuitBytes = limits.CircuitBytes
	}
	if cfg.Profile != "" {
		saved, found, err := config.LoadProfileForStartup(cfg.Profile)
		if err != nil {
			return err
		}
		if found && saved.NetworkID != "" && cfg.NetworkID != saved.NetworkID {
			return fmt.Errorf("profile %q belongs to network %q; use a separate profile to join %q", cfg.Profile, saved.NetworkID, cfg.NetworkID)
		}
	}
	registryPath := cfg.IdentityPath + ".network.json"
	if cfg.Profile != "" {
		profileDir, err := config.ProfileDir(cfg.Profile)
		if err != nil {
			return err
		}
		registryPath = filepath.Join(profileDir, "network-state.json")
	}
	releaseIdentity, err := identity.AcquireProfileLock(cfg.IdentityPath)
	if err != nil {
		return err
	}
	defer releaseIdentity()
	key, err := identity.LoadOrCreate(cfg.IdentityPath)
	if err != nil {
		return err
	}
	startNode := func(listenAddresses []string) (*node.Node, error) {
		return node.StartWithOptions(nodeCtx, key, node.Options{
			ListenAddresses:         listenAddresses,
			WSSTLSCertFile:          cfg.WSSTLSCertFile,
			WSSTLSKeyFile:           cfg.WSSTLSKeyFile,
			PortMappingMode:         cfg.PortMappingMode,
			Bootstrap:               cfg.Bootstrap,
			BootstrapPeer:           cfg.BootstrapPeer,
			EntryPoints:             cfg.EntryPoints,
			Version:                 version,
			STUNMode:                cfg.STUNMode,
			ExternalSTUN:            node.ExternalSTUNPolicy{Mode: cfg.ExternalSTUNMode, AllowRussian: cfg.ExternalSTUNAllowRussian, DenyRussian: cfg.ExternalSTUNDenyRussian, CustomServers: cfg.ExternalSTUNProviders, ProviderOnly: cfg.ExternalSTUNOnlyProvider},
			LabSTUNProvider:         cfg.LabSTUNProvider,
			EnableLANDiscovery:      cfg.EnableLANDiscovery,
			CoordinationService:     cfg.CoordinationService,
			STUNDiagnostic:          cfg.STUNDiagnostic,
			RegistryPath:            registryPath,
			Relay:                   cfg.Relay,
			RelayMode:               cfg.RelayMode,
			RelayLimits:             node.RelayLimits{MaxReservations: cfg.RelayMaxReservations, MaxCircuits: cfg.RelayMaxCircuits, MaxCircuitsPerPeer: cfg.RelayCircuitsPerPeer, ReservationTTL: cfg.RelayReservationTTL, CircuitDuration: cfg.RelayCircuitDuration, CircuitBytes: cfg.RelayCircuitBytes},
			RelayDiagnostic:         cfg.RelayDiagnostic,
			ForceRelay:              cfg.ForceRelay,
			BlockDirectPeer:         cfg.BlockDirectPeer,
			BlockOutboundDirectPeer: cfg.BlockOutboundDirectPeer,
			RelayOnlyPeer:           cfg.RelayOnlyPeer,
			DisableHolePunching:     cfg.DisableHolePunching,
			HolePunchLocalTest:      cfg.HolePunchLocalTest,
		})
	}
	preferredListen, preferredPortUsed := config.ApplyPreferredUDPListenAddresses(cfg.ListenAddresses, cfg.PreferredUDPListenAddresses)
	peer, err := startNode(preferredListen)
	if err != nil && preferredPortUsed {
		preferredErr := err
		peer, err = startNode(cfg.ListenAddresses)
		if err != nil {
			return fmt.Errorf("saved UDP listen port could not be reused (%v); automatic port fallback also failed: %w", preferredErr, err)
		}
		fmt.Fprintln(os.Stderr, "Network: the saved QUIC UDP port was unavailable; using an OS-assigned port")
	}
	if err != nil {
		if strings.Contains(err.Error(), "start libp2p host") && cfg.Bootstrap {
			return fmt.Errorf("cannot listen on the selected bootstrap port: %w; choose another port with the startup wizard or -listen", err)
		}
		return err
	}
	if cfg.AdvancedInvite != nil {
		if err := peer.AddAdvancedInvite(*cfg.AdvancedInvite); err != nil {
			_ = peer.Close()
			return fmt.Errorf("import advanced invite: %w", err)
		}
	}
	if cfg.Profile != "" {
		settings := cfg
		settings.PreferredUDPListenAddresses = config.AssignedUDPListenAddresses(cfg.ListenAddresses, peer.Snapshot().ListeningAddresses, peer.PeerID())
		if err := config.SaveLastRun(settings); err != nil {
			_ = peer.Close()
			return fmt.Errorf("save recent settings: %w", err)
		}
	}
	defer peer.Close()
	controlDir := filepath.Dir(cfg.IdentityPath)
	if cfg.Profile != "" {
		controlDir, err = config.ProfileDir(cfg.Profile)
		if err != nil {
			return err
		}
	}
	apiServer, err := localapi.Listen(controlDir, automationHandler(peer, cancelNode))
	if err != nil {
		return fmt.Errorf("start local control API: %w", err)
	}
	defer apiServer.Close()
	apiErr := make(chan error, 1)
	apiDone := make(chan struct{})
	go func() {
		defer close(apiDone)
		err := apiServer.Serve(nodeCtx)
		apiErr <- err
		if err != nil {
			cancelNode()
		}
	}()
	defer func() {
		cancelNode()
		_ = apiServer.Close()
		<-apiDone
	}()
	if cfg.Daemon {
		fmt.Printf("PRNL CONNECT v%s daemon running · Peer ID: %s\n", version, peer.PeerID())
		fmt.Printf("Local control endpoint: %s\n", apiServer.Endpoint())
		select {
		case <-nodeCtx.Done():
			return nil
		case err := <-apiErr:
			if err != nil {
				return err
			}
			return errors.New("local control API stopped unexpectedly")
		}
	}
	if !cfg.Headless && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		if err := tui.Run(nodeCtx, peer, version, cfg); errors.Is(err, tui.ErrReturnToWizard) {
			return tui.ErrReturnToWizard
		} else if errors.Is(err, tui.ErrRestartCore) {
			return tui.ErrRestartCore
		} else if err != nil {
			return err
		}
		return peer.Close()
	}
	return runHeadless(nodeCtx, peer, cfg)
}

func runHeadless(ctx context.Context, peer *node.Node, cfg config.Config) error {
	fmt.Printf("PRNL CONNECT v%s\nStatus: running\nPeer ID: %s\n", version, peer.PeerID())
	state := peer.Snapshot()
	fmt.Println("Configured listen addresses:")
	for _, address := range state.ConfiguredListenAddresses {
		fmt.Printf("  %s\n", address)
	}
	fmt.Println("Active listening addresses:")
	for _, address := range state.ListeningAddresses {
		fmt.Printf("  %s\n", address)
	}
	for _, diagnostic := range state.TransportDiagnostics {
		fmt.Printf("Transport: %s\n", diagnostic)
	}
	if cfg.Bootstrap {
		fmt.Println("Startup role: bootstrap")
	} else {
		fmt.Println("Startup role: peer")
	}
	if cfg.BootstrapPeer != "" {
		fmt.Printf("Bootstrap connection: connecting to %s\n", cfg.BootstrapPeer)
	} else {
		fmt.Println("Bootstrap connection: not configured")
	}
	fmt.Println("DHT mode: auto-server")
	reachability := peer.Snapshot()
	fmt.Printf("Network reachability: %s (IPv4: %s, IPv6: %s; source: %s)\n", reachability.Reachability, reachability.IPv4Reachability, reachability.IPv6Reachability, reachability.ReachabilitySource)
	localNetwork := reachability.Network
	lastNetworkChange := "none"
	if !localNetwork.LastChange.IsZero() {
		lastNetworkChange = localNetwork.LastChange.Local().Format("2006-01-02 15:04:05")
	}
	changeReason := "none"
	if localNetwork.ChangeReason != "" {
		changeReason = localNetwork.ChangeReason
	}
	recoveryNotice := "none"
	if !localNetwork.RecoveryNotified.IsZero() {
		recoveryNotice = localNetwork.RecoveryNotified.Local().Format("2006-01-02 15:04:05")
	}
	fmt.Printf("Local network: %s (generation %d; route selection only, not Internet reachability)\n", localNetwork.State, localNetwork.Generation)
	ipv4Route, ipv6Route := localNetwork.IPv4Route, localNetwork.IPv6Route
	if ipv4Route == "" {
		ipv4Route = "unknown"
	}
	if ipv6Route == "" {
		ipv6Route = "unknown"
	}
	fmt.Printf("Local route selection: IPv4 %s; IPv6 %s\n", ipv4Route, ipv6Route)
	fmt.Printf("Last network change: %s; reason: %s; confirmed: %t\n", lastNetworkChange, changeReason, localNetwork.ChangeConfirmed)
	fmt.Printf("Network monitor: %s; Recovery notified: %s; reachability reassessment: %s\n", localNetwork.Monitoring, recoveryNotice, localNetwork.ReachabilityReassessment)
	fmt.Printf("Active connections: %d\n", peer.ConnectionCount())
	recovery := peer.Snapshot().Recovery
	fmt.Printf("Recovery: %s (%d candidates)\n", recovery.State, recovery.Candidates)
	portMapping := peer.Snapshot().PortMapping
	fmt.Printf("Automatic port mapping: %s · %s · %d active mapping(s)\n", portMapping.Mode, portMapping.GatewayStatus, portMapping.ActiveMappings)
	if portMapping.Protocol != "" {
		fmt.Println("Port mapping protocol:", portMapping.Protocol)
	}
	if portMapping.LastError != "" {
		fmt.Println("Port mapping detail:", portMapping.LastError)
	}
	relay := peer.Snapshot().Relay
	fmt.Printf("Relay policy: %s\n", relay.Mode)
	fmt.Printf("Relay Service: %s; served reservations: %d/%d; circuits: %d/%d; rejected reservations: %d; rejected circuits: %d; advertised relay paths: %d\n", relay.ServiceStatus, relay.Reservations, relay.Limits.MaxReservations, relay.Circuits, relay.Limits.MaxCircuits, relay.RejectedReservations, relay.RejectedCircuits, len(relay.UsedRelays))
	if relay.Mode == "auto" {
		fmt.Printf("Auto Relay eligibility: %t (%s)\n", relay.PolicyEligible, relay.PolicyReason)
	}
	if relay.Diagnostic {
		fmt.Println("RELAY DIAGNOSTIC MODE: enabled (local test only)")
		if relay.ForcedAddress != "" {
			fmt.Println("Forced relay address:", relay.ForcedAddress)
		}
		if relay.ForcedError != "" {
			fmt.Println("Forced reservation error:", relay.ForcedError)
		}
	}
	if recovery.LastError != "" {
		fmt.Printf("Recovery detail: %s\n", recovery.LastError)
	}
	hp := peer.Snapshot().HolePunch
	fmt.Printf("Hole Punching: enabled=%t; attempts=%d; succeeded=%d; failed=%d\n", hp.Enabled, hp.Attempts, hp.Successes, hp.Failures)
	stun := reachability.STUN
	fmt.Printf("Distributed STUN: mode=%s; service=%s; confirmed public UDP candidates=%d; providers=%d; requests=%d; responses=%d; probes=%d; probe failures=%d; rate-limited=%d\n", stun.Mode, stun.ServiceStatus, stun.PublicQUICCandidates, stun.KnownProviders, stun.Requests, stun.Responses, stun.Probes, stun.Failures, stun.RateLimited)
	if stun.PolicyReason != "" {
		fmt.Println("STUN Auto eligibility:", stun.PolicyReason)
	}
	if hp.LocalTest {
		fmt.Println("LOCAL DCUtR TEST MODE: loopback addresses used only for this test")
	}
	external := peer.Snapshot().ExternalSTUN
	automaticProviders, optionalProviders, russianProviders := 0, 0, 0
	for _, provider := range node.ExternalSTUNProviderCatalog() {
		switch provider.Group {
		case node.ExternalSTUNGroupAutomatic:
			automaticProviders++
		case node.ExternalSTUNGroupOptional:
			optionalProviders++
		case node.ExternalSTUNGroupRussian:
			russianProviders++
		}
	}
	fmt.Printf("External STUN: mode=%s; automatic=%d; optional/manual=%d; Russian=%d; custom=%d; Russian allowed=%t; hard-denied=%t; fresh observations=%d; last=%s\n", external.Policy.Mode, automaticProviders, optionalProviders, russianProviders, len(external.Policy.CustomServers), external.Policy.AllowRussian, external.Policy.DenyRussian, len(external.Observations), external.LastResult)
	fmt.Println("Headless commands: stun external · invite v2 · invite interactive · accept <URI> · confirm <URI> · connect-session <URI> · session status/start/cancel/refresh")
	headlessCtx, cancel := context.WithCancel(ctx)
	commandsDone := make(chan struct{})
	go logEvents(headlessCtx, peer, peer.Events())
	go func() {
		defer close(commandsDone)
		runHeadlessCommands(headlessCtx, peer, os.Stdin, os.Stdout, cancel)
	}()
	<-headlessCtx.Done()
	cancel()
	<-commandsDone
	fmt.Println("Status: shutting down")
	if err := peer.Close(); err != nil {
		return err
	}
	fmt.Println("Status: stopped")
	return nil
}

type headlessSessionResult struct {
	action  string
	session invite.InteractiveSession
	err     error
}

func runHeadlessCommands(ctx context.Context, core *node.Node, input io.Reader, output io.Writer, stop context.CancelFunc) {
	lines := make(chan string, 8)
	results := make(chan headlessSessionResult, 2)
	inputDone := make(chan struct{})
	var workers sync.WaitGroup
	defer func() {
		if closer, ok := input.(io.Closer); ok {
			_ = closer.Close()
			<-inputDone
		}
		workers.Wait()
	}()
	go func() {
		defer close(inputDone)
		defer close(lines)
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 4096), invite.InteractiveSessionMaxBytes+1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case lines <- "__input_error__ " + err.Error():
			case <-ctx.Done():
			}
		}
	}()
	active := 0
	latestInvitationToken := ""
	start := func(action string, work func() (invite.InteractiveSession, error)) {
		if active >= 2 {
			fmt.Fprintln(output, "Interactive attempt concurrency limit reached; wait or cancel a session.")
			return
		}
		active++
		workers.Add(1)
		go func() {
			defer workers.Done()
			view, err := work()
			select {
			case results <- headlessSessionResult{action: action, session: view, err: err}:
			case <-ctx.Done():
			}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case result := <-results:
			if active > 0 {
				active--
			}
			if result.err != nil {
				fmt.Fprintf(output, "Interactive %s: %s: %v\n", result.action, result.session.State, result.err)
			} else {
				fmt.Fprintf(output, "Interactive %s: %s · peer=%s · transport=%s · attempts=%d\n", result.action, result.session.State, result.session.PeerID, result.session.Transport, result.session.Attempts)
			}
		case line, ok := <-lines:
			if !ok {
				lines = nil
				continue
			}
			if strings.HasPrefix(line, "__input_error__ ") {
				fmt.Fprintln(output, "Command input:", strings.TrimPrefix(line, "__input_error__ "))
				continue
			}
			args := strings.Fields(line)
			if len(args) == 0 {
				continue
			}
			switch strings.ToLower(args[0]) {
			case "help":
				fmt.Fprintln(output, "status | ping <Peer-ID> | invite v2 | invite interactive | invite show latest | invite export latest <path>")
				fmt.Fprintln(output, "accept <Invite-URI> | confirm <Accept-URI> | connect-session <Confirm-URI>")
				fmt.Fprintln(output, "stun external (one-shot user-enabled request) | session status | session start <id> | session cancel <id> | session refresh | exit")
			case "status":
				if len(args) != 1 {
					fmt.Fprintln(output, "Usage: status")
					continue
				}
				snapshot := core.Snapshot()
				external := snapshot.ExternalSTUN
				fmt.Fprintf(output, "Status: Peer ID=%s · connections=%d · external-stun=%s · requests=%d · fresh-observations=%d · last=%s\n",
					snapshot.PeerID, core.ConnectionCount(), external.Policy.Mode, external.Requests, len(external.Observations), external.LastResult)
				fmt.Fprintf(output, "Reachability: global=%s · IPv4=%s · IPv6=%s · port-mapping=%s · active-mappings=%d\n",
					snapshot.Reachability, snapshot.IPv4Reachability, snapshot.IPv6Reachability, snapshot.PortMapping.Mode, snapshot.PortMapping.ActiveMappings)
				for _, known := range snapshot.KnownPeers {
					if !known.Connected {
						continue
					}
					for _, connection := range known.ActiveConnections {
						fmt.Fprintf(output, "Active connection: peer=%s · type=%s · transport=%s · direction=%s · local=%s · remote=%s\n",
							known.PeerID, connection.ConnectionType, connection.Transport, connection.Direction, connection.LocalAddress, connection.RemoteAddress)
					}
				}
				for _, observation := range external.Observations {
					fmt.Fprintf(output, "External observation: provider=%s · endpoint=%s · status=%s · socket=%s/%d · network-generation=%d · age=%s\n",
						observation.Provider, observation.Endpoint, observation.Status, observation.SocketID, observation.SocketGeneration, observation.NetworkGeneration, time.Since(observation.Checked).Round(time.Millisecond))
				}
			case "ping":
				if len(args) != 2 {
					fmt.Fprintln(output, "Usage: ping <Peer-ID>")
					continue
				}
				id, err := peer.Decode(args[1])
				if err != nil {
					fmt.Fprintln(output, "Invalid Peer ID:", err)
					continue
				}
				pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				rtt, err := core.Ping(pingCtx, id)
				cancel()
				if err != nil {
					fmt.Fprintf(output, "Ping failed · peer=%s · %v\n", id, err)
					continue
				}
				fmt.Fprintf(output, "Ping succeeded · peer=%s · RTT=%s\n", id, rtt)
			case "stun":
				if len(args) != 2 || !strings.EqualFold(args[1], "external") {
					fmt.Fprintln(output, "Usage: stun external")
					continue
				}
				if err := core.RequestExternalSTUN(ctx); err != nil {
					fmt.Fprintln(output, "External STUN failed:", err)
					continue
				}
				state := core.Snapshot().ExternalSTUN
				for _, observation := range state.Observations {
					fmt.Fprintf(output, "Observed-unverified endpoint: %s · %s · RTT=%s · expires=%s\n", observation.Provider, observation.Endpoint, observation.RTT, observation.ExpiresAt.Format(time.RFC3339))
				}
			case "invite":
				if len(args) == 3 && strings.EqualFold(args[1], "show") && strings.EqualFold(args[2], "latest") {
					if latestInvitationToken == "" {
						fmt.Fprintln(output, "No invitation token has been created in this session.")
					} else {
						fmt.Fprintln(output, latestInvitationToken)
					}
					continue
				}
				if len(args) >= 4 && strings.EqualFold(args[1], "export") && strings.EqualFold(args[2], "latest") {
					path := strings.TrimSpace(strings.Join(args[3:], " "))
					if len(path) >= 2 && (path[0] == '"' && path[len(path)-1] == '"' || path[0] == '\'' && path[len(path)-1] == '\'') {
						path = path[1 : len(path)-1]
					}
					if latestInvitationToken == "" {
						fmt.Fprintln(output, "No invitation token is available to export.")
					} else if err := invite.WriteTokenFile(path, latestInvitationToken); err != nil {
						fmt.Fprintln(output, "Invitation export failed:", err)
					} else {
						fmt.Fprintln(output, "Latest invitation exported to", path)
					}
					continue
				}
				if len(args) == 2 && strings.EqualFold(args[1], "v2") {
					value, err := core.CreateAdvancedInviteContext(ctx)
					if err != nil {
						fmt.Fprintln(output, "Advanced Invite failed:", err)
						continue
					}
					token, err := config.FormatAdvancedInviteURI(value)
					if err != nil {
						fmt.Fprintln(output, "Advanced Invite encoding failed:", err)
						continue
					}
					fmt.Fprintf(output, "Advanced Invite · %d candidate(s) · claims are not reachability proof\n", len(value.Candidates))
					printInviteCandidates(output, value.Candidates)
					latestInvitationToken = token
					fmt.Fprintf(output, "PRNLCONNECT_URI=%s\n", token)
					continue
				}
				if len(args) != 2 || !strings.EqualFold(args[1], "interactive") {
					fmt.Fprintln(output, "Usage: invite v2 | invite interactive")
					continue
				}
				var token string
				var session invite.InteractiveSession
				var err error
				if ctxCore, ok := any(core).(interface {
					CreateInteractiveInviteContext(context.Context) (string, invite.InteractiveSession, error)
				}); ok {
					token, session, err = ctxCore.CreateInteractiveInviteContext(ctx)
				} else {
					token, session, err = core.CreateInteractiveInvite()
				}
				if err != nil {
					fmt.Fprintln(output, "Interactive Invite failed:", err)
					continue
				}
				fmt.Fprintf(output, "Interactive Invite ready · session=%s · candidates=%d · session %s · candidates available for up to %s\n", session.ID, session.CandidateCount, remaining(session.ExpiresAt), remaining(session.CandidateFreshUntil))
				if value, parseErr := invite.ParseInteractiveInviteURI(token, time.Now()); parseErr == nil {
					printInviteCandidates(output, value.State.Candidates)
				}
				latestInvitationToken = token
				fmt.Fprintf(output, "INTERACTIVE_INVITE_URI=%s\n", token)
			case "accept":
				if len(args) != 2 {
					fmt.Fprintln(output, "Usage: accept <interactive-Invite-URI>")
					continue
				}
				var token string
				var session invite.InteractiveSession
				var err error
				if ctxCore, ok := any(core).(interface {
					AcceptInteractiveInviteContext(context.Context, string) (string, invite.InteractiveSession, error)
				}); ok {
					token, session, err = ctxCore.AcceptInteractiveInviteContext(ctx, args[1])
				} else {
					token, session, err = core.AcceptInteractiveInvite(args[1])
				}
				if err != nil {
					fmt.Fprintln(output, "Interactive Invite rejected:", err)
					continue
				}
				latestInvitationToken = token
				fmt.Fprintf(output, "Interactive Invite accepted · no dial started\nINTERACTIVE_ACCEPT_URI=%s\n", token)
				fmt.Fprintf(output, "Session %s · peer=%s · candidates=%d\n", session.ID, session.PeerID, session.CandidateCount)
			case "confirm":
				if len(args) != 2 {
					fmt.Fprintln(output, "Usage: confirm <interactive-Accept-URI>")
					continue
				}
				token, session, err := core.ConfirmInteractiveAccept(args[1])
				if err != nil {
					fmt.Fprintln(output, "Interactive Accept rejected:", err)
					continue
				}
				latestInvitationToken = token
				fmt.Fprintf(output, "Confirm ready · initiator checks are starting while you deliver this token\nINTERACTIVE_CONFIRM_URI=%s\n", token)
				fmt.Fprintln(output, "The responder must review the Confirm and explicitly run connect-session.")
				id := session.ID
				start("start", func() (invite.InteractiveSession, error) { return core.StartInteractiveSession(ctx, id) })
			case "connect-session":
				if len(args) != 2 {
					fmt.Fprintln(output, "Usage: connect-session <interactive-Confirm-URI>")
					continue
				}
				_, session, err := core.ReviewInteractiveConfirm(args[1])
				if err != nil {
					fmt.Fprintln(output, "Interactive Confirm rejected:", err)
					continue
				}
				fmt.Fprintf(output, "Explicit CLI confirmation accepted · peer=%s · candidates=%d\n", session.PeerID, session.CandidateCount)
				confirmURI := args[1]
				start("connect", func() (invite.InteractiveSession, error) { return core.StartInteractiveConnection(ctx, confirmURI) })
			case "session":
				if len(args) == 2 && strings.EqualFold(args[1], "status") {
					for _, session := range core.Snapshot().InteractiveSessions {
						fmt.Fprintf(output, "%s · %s · %s · %d candidates · session %s · candidates available for up to %s%s\n", session.ID, session.PeerID, session.State, session.CandidateCount, remaining(session.ExpiresAt), remaining(session.CandidateFreshUntil), headlessSessionError(session.LastError))
					}
					continue
				}
				if len(args) == 2 && strings.EqualFold(args[1], "refresh") {
					token, session, err := core.RefreshInteractiveInvite()
					if err != nil {
						fmt.Fprintln(output, "Candidate refresh failed:", err)
						continue
					}
					latestInvitationToken = token
					fmt.Fprintf(output, "Fresh Invite · session=%s · candidates=%d\nINTERACTIVE_INVITE_URI=%s\n", session.ID, session.CandidateCount, token)
					continue
				}
				if len(args) == 3 && strings.EqualFold(args[1], "start") {
					id := args[2]
					start("start", func() (invite.InteractiveSession, error) { return core.StartInteractiveSession(ctx, id) })
					continue
				}
				if len(args) == 3 && strings.EqualFold(args[1], "cancel") {
					if core.CancelInteractiveSession(args[2]) {
						fmt.Fprintln(output, "Interactive session cancelled; established connections remain open.")
					} else {
						fmt.Fprintln(output, "No cancellable session with that ID.")
					}
					continue
				}
				fmt.Fprintln(output, "Usage: session status | session start <id> | session cancel <id> | session refresh")
			case "exit", "quit":
				stop()
				return
			default:
				fmt.Fprintln(output, "Unknown headless command. Type help.")
			}
		}
	}
}

func printInviteCandidates(output io.Writer, candidates []invite.InviteCandidate) {
	for index, candidate := range candidates {
		fmt.Fprintf(output, "Invite candidate %02d · source=%s · claim=%s · transport=%s · family=%s · address=%s\n",
			index+1, candidate.Source, candidate.Claim, candidate.Transport, candidate.Family, candidate.Multiaddr)
	}
}

func headlessSessionError(value string) string {
	if value == "" {
		return ""
	}
	return " · " + value
}

func remaining(until time.Time) string {
	if until.IsZero() {
		return "unknown"
	}
	left := time.Until(until).Round(time.Second)
	if left <= 0 {
		return "stale"
	}
	return left.String()
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func logEvents(ctx context.Context, peer *node.Node, events <-chan node.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-events:
			switch event.Kind {
			case "bootstrap-connected":
				fmt.Printf("Bootstrap connection: connected (%s)\n", event.PeerID)
			case "bootstrap-disconnected":
				fmt.Printf("Bootstrap connection: disconnected (%s); recovery active\n", event.PeerID)
			case "bootstrap-connect-failed":
				fmt.Printf("Bootstrap connection: unavailable (%s): %v; retry scheduled\n", event.PeerID, event.Err)
			case "peer-discovered":
				fmt.Printf("Discovered participant: %s\n", event.PeerID)
			case "ping-succeeded":
				fmt.Printf("Ping succeeded: %s RTT=%s\n", event.PeerID, event.RTT)
			case "ping-failed":
				fmt.Printf("Ping failed: %s: %v\n", event.PeerID, event.Err)
			case "peer-connect-failed":
				fmt.Printf("Peer connection failed: %s: %v\n", event.PeerID, event.Err)
			case "recovery-connect-failed":
				fmt.Printf("Recovery connection failed: %s: %v\n", event.PeerID, event.Err)
			case "connected":
				fmt.Printf("Peer connected: %s\n", event.PeerID)
			case "disconnected":
				fmt.Printf("Peer disconnected: %s (%s)\n", event.PeerID, event.ConnectionDetail)
			case "peer-indirect":
				fmt.Printf("Indirect peer learned: %s via %s\n", event.PeerID, event.NextHop)
			case "peer-state-received", "peer-state-changed":
				fmt.Printf("Peer state updated: %s revision %d\n", event.PeerID, event.Revision)
			case "state-changed", "role-changed":
				fmt.Printf("Local control state changed: revision %d\n", event.Revision)
			case "route-added":
				fmt.Printf("Route candidate added: %s via %s\n", event.PeerID, event.NextHop)
			case "route-withdrawn":
				fmt.Printf("Route withdrawn: %s via %s\n", event.PeerID, event.NextHop)
			case "route-unavailable":
				fmt.Printf("Route unavailable: %s via %s\n", event.PeerID, event.NextHop)
			case "registry-load-failed":
				fmt.Printf("Peer registry was not loaded: %v; existing file preserved\n", event.Err)
			case "reachability-changed":
				fmt.Printf("Network reachability: %s (IPv4: %s, IPv6: %s; source: %s)\n", event.Reachability, event.IPv4Reachability, event.IPv6Reachability, event.ReachabilitySource)
			case "network-changed":
				label := "recheck"
				if event.NetworkChangeConfirmed {
					label = "changed"
				}
				fmt.Printf("Local network %s: generation %d (%s)\n", label, event.NetworkGeneration, event.NetworkChangeReason)
			case "port-mapping-gateway-discovered", "port-mapping-gateway-unavailable", "port-mapping-mapping-active", "port-mapping-mapping-failed", "port-mapping-mapping-removed":
				if event.PortMapping != nil {
					fmt.Printf("Port mapping %s: %s %s", strings.TrimPrefix(event.Kind, "port-mapping-"), event.PortMapping.Protocol, event.PortMapping.Internal)
					if event.PortMapping.External != "" {
						fmt.Printf(" → %s", event.PortMapping.External)
					}
					if event.PortMapping.Reason != "" {
						fmt.Printf(" (%s)", event.PortMapping.Reason)
					}
					fmt.Println()
				}
			case "reachability-subscription-failed":
				fmt.Printf("Reachability monitoring unavailable: %v\n", event.Err)
			case "stun-state-changed", "stun-policy-changed":
				state := peer.Snapshot().STUN
				fmt.Printf("Distributed STUN: mode=%s; service=%s; confirmed public UDP candidates=%d; providers=%d\n", state.Mode, state.ServiceStatus, state.PublicQUICCandidates, state.KnownProviders)
			case "stun-probe-succeeded":
				fmt.Printf("STUN observation received from %s RTT=%s (unverified)\n", event.PeerID, event.RTT)
			case "stun-probe-failed":
				fmt.Printf("STUN probe failed for %s: %v\n", event.PeerID, event.Err)
			case "external-stun-started":
				fmt.Printf("External STUN one-shot started: %s\n", event.ConnectionDetail)
			case "external-stun-succeeded":
				fmt.Println("External STUN returned observed-unverified endpoint(s)")
			case "external-stun-failed", "external-stun-cancelled":
				fmt.Printf("External STUN %s: %v\n", strings.TrimPrefix(event.Kind, "external-stun-"), event.Err)
			case "peer-assisted-request", "peer-assisted-response", "peer-assisted-request-failed":
				fmt.Printf("Peer-assisted observation %s: %s", strings.TrimPrefix(event.Kind, "peer-assisted-"), event.PeerID)
				if event.Err != nil {
					fmt.Printf(" (%v)", event.Err)
				}
				fmt.Println()
			case "external-address-observed":
				fmt.Printf("Identify observation received from %s (unverified)\n", event.PeerID)
			case "invite-candidates-selected":
				fmt.Printf("Invite candidate provenance: %s\n", strings.Join(event.CandidateSources, ", "))
			case "relay-reservation-established":
				fmt.Printf("Relay reservation established: %s\n", event.PeerID)
				if path := peer.Snapshot().Relay.ForcedAddress; path != "" {
					fmt.Println("Diagnostic relay path:", path)
				}
			case "relay-reservation-lost":
				fmt.Printf("Relay reservation lost: %s\n", event.PeerID)
			case "relay-connected":
				fmt.Printf("Relayed peer connected: %s\n", event.PeerID)
			case "relay-resource-rejected":
				fmt.Printf("Relay request rejected: %v\n", event.Err)
			case "relay-mode-changed", "relay-draining", "relay-drain-cancelled", "relay-policy-failed":
				fmt.Printf("Relay policy: %s: %v\n", event.Kind, event.Err)
			case "relay-policy-wait":
				fmt.Printf("Relay Auto is waiting: %v\n", event.Err)
			case "relay-candidate-offered", "relay-candidate-skipped", "relay-source-empty", "relay-reservation-attempt", "relay-reservation-failed":
				fmt.Printf("Relay diagnostic: %s %s: %v\n", event.Kind, event.PeerID, event.Err)
			case "hole-punch-started":
				fmt.Printf("DCUtR started: %s\n", event.PeerID)
			case "hole-punch-succeeded":
				fmt.Printf("DCUtR succeeded: %s\n", event.PeerID)
			case "hole-punch-failed":
				fmt.Printf("DCUtR failed: %s: %v\n", event.PeerID, event.Err)
			case "direct-connected":
				fmt.Printf("Direct connection established: %s\n", event.PeerID)
			case "coordination-started", "coordination-state", "coordination-connected", "coordination-failed", "coordination-rejected", "coordination-cancelled":
				if event.Coordination != nil {
					fmt.Printf("Connection coordination %s: peer=%s coordinator=%s session=%s", strings.TrimPrefix(event.Kind, "coordination-"), event.Coordination.Peer, event.Coordination.Coordinator, event.Coordination.ID)
					if event.Err != nil {
						fmt.Printf(" error=%v", event.Err)
					}
					fmt.Println()
				} else if event.Err != nil {
					fmt.Printf("Connection coordination %s: %v\n", strings.TrimPrefix(event.Kind, "coordination-"), event.Err)
				}
			case "interactive-invite-created", "interactive-invite-accepted", "interactive-confirm-created", "interactive-connectivity-started", "interactive-connectivity-attempt", "interactive-connectivity-succeeded", "interactive-connectivity-failed", "interactive-candidates-stale", "interactive-relay-fallback", "interactive-session-cancelled":
				if event.InteractiveSession != nil {
					fmt.Printf("Interactive session %s: %s peer=%s attempts=%d", strings.TrimPrefix(event.Kind, "interactive-"), event.InteractiveSession.State, event.InteractiveSession.PeerID, event.InteractiveSession.Attempts)
					if event.Err != nil {
						fmt.Printf(" error=%v", event.Err)
					}
					fmt.Println()
				}
			case "relay-fallback":
				fmt.Printf("Relay fallback remains: %s\n", event.PeerID)
			}
			fmt.Printf("Active connections: %d\n", event.Connections)
		}
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		var automationErr *automationExitError
		if errors.As(err, &automationErr) {
			if !automationErr.printed {
				fmt.Fprintln(os.Stderr, "pornaul:", automationErr.err)
			}
			os.Exit(automationErr.code)
		}
		fmt.Fprintln(os.Stderr, "Pornaul:", err)
		os.Exit(1)
	}
}
