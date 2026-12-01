package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/node"
	"github.com/pornaul/pornaul/internal/tui"
)

const version = "0.5.13.2"

func run(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) == 0 {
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
	return runStartupWizardForProfileConflict(ctx, "")
}

func runStartupWizardForProfileConflict(ctx context.Context, profile string) error {
	first := true
	for {
		var cfg config.Config
		var selected bool
		var err error
		if first {
			cfg, selected, err = tui.RunWizardAfterProfileConflict(ctx, version, profile)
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
		return err
	}
}

func startConfigured(ctx context.Context, cfg config.Config) error {
	if cfg.NetworkID == "" {
		cfg.NetworkID = config.NetworkID
	}
	if cfg.RelayMode == "" {
		cfg.RelayMode = "auto"
	}
	if cfg.STUNMode == "" {
		cfg.STUNMode = "auto"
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
		saved, found, err := config.LoadProfile(cfg.Profile)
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
		return node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses:     listenAddresses,
			PortMappingMode:     cfg.PortMappingMode,
			Bootstrap:           cfg.Bootstrap,
			BootstrapPeer:       cfg.BootstrapPeer,
			EntryPoints:         cfg.EntryPoints,
			Version:             version,
			STUNMode:            cfg.STUNMode,
			STUNDiagnostic:      cfg.STUNDiagnostic,
			RegistryPath:        registryPath,
			Relay:               cfg.Relay,
			RelayMode:           cfg.RelayMode,
			RelayLimits:         node.RelayLimits{MaxReservations: cfg.RelayMaxReservations, MaxCircuits: cfg.RelayMaxCircuits, MaxCircuitsPerPeer: cfg.RelayCircuitsPerPeer, ReservationTTL: cfg.RelayReservationTTL, CircuitDuration: cfg.RelayCircuitDuration, CircuitBytes: cfg.RelayCircuitBytes},
			RelayDiagnostic:     cfg.RelayDiagnostic,
			ForceRelay:          cfg.ForceRelay,
			BlockDirectPeer:     cfg.BlockDirectPeer,
			RelayOnlyPeer:       cfg.RelayOnlyPeer,
			DisableHolePunching: cfg.DisableHolePunching,
			HolePunchLocalTest:  cfg.HolePunchLocalTest,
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
	if !cfg.Headless && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		if err := tui.Run(ctx, peer, version, cfg); errors.Is(err, tui.ErrReturnToWizard) {
			return tui.ErrReturnToWizard
		} else if err != nil {
			return err
		}
		return peer.Close()
	}
	return runHeadless(ctx, peer, cfg)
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
	go logEvents(ctx, peer, peer.Events())
	<-ctx.Done()
	fmt.Println("Status: shutting down")
	if err := peer.Close(); err != nil {
		return err
	}
	fmt.Println("Status: stopped")
	return nil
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
			case "relay-fallback":
				fmt.Printf("Relay fallback remains: %s\n", event.PeerID)
			}
			fmt.Printf("Active connections: %d\n", event.Connections)
		}
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Pornaul:", err)
		os.Exit(1)
	}
}
