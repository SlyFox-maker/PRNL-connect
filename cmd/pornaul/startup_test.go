package main

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/config"
)

const startupTestPeerID = "12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"

func setTestUserConfigDir(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	t.Setenv("APPDATA", configDir)
}

func TestNoArgumentStartupUsesPortableNetworkAndAutomaticPort(t *testing.T) {
	setTestUserConfigDir(t)
	path, err := config.NetworkConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	points := []string{"/ip4/198.51.100.20/tcp/4001/p2p/" + startupTestPeerID}
	if err := config.WriteNetworkConfig(path, config.DefaultNetworkConfig(points)); err != nil {
		t.Fatal(err)
	}
	cfg, configured, err := resolveNoArgumentStartup()
	if err != nil || !configured {
		t.Fatalf("resolve startup: configured=%t err=%v", configured, err)
	}
	if cfg.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/0" || !reflect.DeepEqual(cfg.EntryPoints, points) || cfg.IdentityPath == "" || cfg.Profile != "default" || cfg.RelayMode != "auto" {
		t.Fatalf("unexpected automatic first-run config: %+v", cfg)
	}
	profileDir, err := config.ProfileDir("default")
	if err != nil || cfg.IdentityPath != filepath.Join(profileDir, "identity.key") {
		t.Fatalf("first-run identity is outside persistent profile directory: %q (profile %q, err %v)", cfg.IdentityPath, profileDir, err)
	}
}

func TestNoArgumentStartupFindsDefaultProfileInvitation(t *testing.T) {
	setTestUserConfigDir(t)
	path, err := config.NetworkConfigPathFor("default")
	if err != nil {
		t.Fatal(err)
	}
	points := []string{"/ip4/198.51.100.21/tcp/4001/p2p/" + startupTestPeerID}
	if err := config.WriteNetworkConfig(path, config.DefaultNetworkConfig(points)); err != nil {
		t.Fatal(err)
	}
	cfg, configured, err := resolveNoArgumentStartup()
	if err != nil || !configured {
		t.Fatalf("resolve default-profile invitation: configured=%t err=%v", configured, err)
	}
	if cfg.Profile != "default" || cfg.IdentityPath == "" || cfg.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/0" {
		t.Fatalf("default-profile invitation did not use persistent identity and automatic port: %+v", cfg)
	}
}

func TestNoArgumentStartupRestoresActiveProfileWithoutChangingIdentity(t *testing.T) {
	setTestUserConfigDir(t)
	want := config.Config{
		Profile: "peer-a", IdentityPath: "/stable/profile/identity.key",
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: config.NetworkID,
		RelayMode: "disabled", RelayMaxReservations: 12, RelayMaxCircuits: 4,
		RelayCircuitsPerPeer: 2, RelayReservationTTL: time.Hour,
		RelayCircuitDuration: time.Minute, RelayCircuitBytes: 4096,
	}
	if err := config.SaveLastRun(want); err != nil {
		t.Fatal(err)
	}
	cfg, configured, err := resolveNoArgumentStartup()
	if err != nil || !configured {
		t.Fatalf("resolve saved profile: configured=%t err=%v", configured, err)
	}
	if cfg.Profile != want.Profile || cfg.IdentityPath != want.IdentityPath || cfg.RelayMode != want.RelayMode || cfg.RelayMaxCircuits != want.RelayMaxCircuits {
		t.Fatalf("saved profile was changed: %+v", cfg)
	}
}

func TestNoArgumentStartupRequestsWizardWhenNoLocalOrNetworkConfig(t *testing.T) {
	setTestUserConfigDir(t)
	_, configured, err := resolveNoArgumentStartup()
	if err != nil || configured {
		t.Fatalf("empty first run: configured=%t err=%v", configured, err)
	}
}
