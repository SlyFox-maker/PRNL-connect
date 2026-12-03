package config

import (
	"reflect"
	"testing"
	"time"
)

func TestStartupConfigRestoresMostRecentlyUsedProfile(t *testing.T) {
	setTestUserConfigDir(t)
	first := Config{
		Profile: "peer-a", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"},
		IdentityPath: "/profile/peer-a/identity.key", NetworkID: NetworkID, PortMappingMode: "disabled",
		EntryPoints: []string{"/ip4/203.0.113.1/tcp/4001/p2p/" + networkTestPeerID},
		RelayMode:   "auto", RelayMaxReservations: 9, RelayMaxCircuits: 5,
		RelayCircuitsPerPeer: 2, RelayReservationTTL: time.Hour,
		RelayCircuitDuration: time.Minute, RelayCircuitBytes: 8192,
		ExternalSTUNMode: "auto", ExternalSTUNAllowRussian: true, ExternalSTUNDenyRussian: false,
		ExternalSTUNProviders: []string{"stun.example.net:3478", "ru@stun.example.ru:3478"},
		EnableLANDiscovery:    true,
	}
	if err := SaveLastRun(first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Profile = "peer-b"
	second.IdentityPath = "/profile/peer-b/identity.key"
	second.RelayMode = "disabled"
	if err := SaveLastRun(second); err != nil {
		t.Fatal(err)
	}
	got, found, err := LoadStartupConfig()
	if err != nil || !found {
		t.Fatalf("load startup config: found=%t err=%v", found, err)
	}
	if got.Profile != "peer-b" || got.IdentityPath != second.IdentityPath || got.RelayMode != "disabled" || got.PortMappingMode != "disabled" || !reflect.DeepEqual(got.EntryPoints, second.EntryPoints) || got.NetworkID != NetworkID || got.ExternalSTUNMode != "auto" || !got.ExternalSTUNAllowRussian || !got.EnableLANDiscovery || !reflect.DeepEqual(got.ExternalSTUNProviders, first.ExternalSTUNProviders) {
		t.Fatalf("startup config did not restore selected profile: %#v", got)
	}
}

func TestUnprofiledSettingsDoNotReplaceActiveProfile(t *testing.T) {
	setTestUserConfigDir(t)
	profile := Config{
		Profile: "stable", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"},
		IdentityPath: "/profile/stable/identity.key", NetworkID: NetworkID,
	}
	if err := SaveLastRun(profile); err != nil {
		t.Fatal(err)
	}
	legacy := Config{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/5432"},
		IdentityPath:    "/tmp/pornaul-nav-smoke.key",
	}
	if err := SaveLastRun(legacy); err == nil {
		t.Fatal("unnamed settings were saved over the selected profile")
	}
	got, found, err := LoadStartupConfig()
	if err != nil || !found {
		t.Fatalf("load selected profile: found=%t err=%v", found, err)
	}
	if got.Profile != profile.Profile || got.IdentityPath != profile.IdentityPath || got.ListenAddresses[0] != profile.ListenAddresses[0] {
		t.Fatalf("unprofiled settings replaced active profile: %#v", got)
	}
}

func TestLegacyUnprofiledSettingsAreNotAutoStarted(t *testing.T) {
	setTestUserConfigDir(t)
	legacy := Config{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/5432"},
		IdentityPath:    "/tmp/pornaul-nav-smoke.key",
	}
	path, err := RecentConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRecentRun(path, legacy); err != nil {
		t.Fatal(err)
	}
	if _, found, err := LoadStartupConfig(); err != nil || found {
		t.Fatalf("legacy unprofiled settings auto-started: found=%t err=%v", found, err)
	}
}
