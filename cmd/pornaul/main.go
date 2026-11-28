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

const version = "0.4.0"

func run(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) == 0 && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		return runStartupWizard(ctx)
	}
	cfg, err := config.Parse(args)
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	err = startConfigured(ctx, cfg)
	if errors.Is(err, tui.ErrReturnToWizard) && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		return runStartupWizard(ctx)
	}
	return err
}

func runStartupWizard(ctx context.Context) error {
	for {
		cfg, selected, err := tui.RunWizard(ctx, version)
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
	peer, err := node.StartWithOptions(ctx, key, node.Options{
		ListenAddresses: cfg.ListenAddresses,
		Bootstrap:       cfg.Bootstrap,
		BootstrapPeer:   cfg.BootstrapPeer,
		Version:         version,
		RegistryPath:    registryPath,
	})
	if err != nil {
		if strings.Contains(err.Error(), "start libp2p host") && cfg.Bootstrap {
			return fmt.Errorf("cannot listen on the selected bootstrap port: %w; choose another port with the startup wizard or -listen", err)
		}
		return err
	}
	if err := config.SaveLastRun(cfg); err != nil {
		_ = peer.Close()
		return fmt.Errorf("save recent settings: %w", err)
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
	fmt.Printf("PRNL CONNECT v%s\nStatus: running\nPeer ID: %s\nListening Multiaddresses:\n", version, peer.PeerID())
	for _, address := range peer.ListenAddresses() {
		fmt.Printf("  %s\n", address)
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
	fmt.Printf("Active connections: %d\n", peer.ConnectionCount())
	recovery := peer.Snapshot().Recovery
	fmt.Printf("Recovery: %s (%d candidates)\n", recovery.State, recovery.Candidates)
	if recovery.LastError != "" {
		fmt.Printf("Recovery detail: %s\n", recovery.LastError)
	}
	go logEvents(ctx, peer.Events())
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

func logEvents(ctx context.Context, events <-chan node.Event) {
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
				fmt.Printf("Peer disconnected: %s\n", event.PeerID)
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
