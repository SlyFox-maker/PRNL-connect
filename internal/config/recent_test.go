package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

func TestListProfilesReturnsStableNamesAndPreservesSavedIdentity(t *testing.T) {
	setTestUserConfigDir(t)
	alpha := Config{Profile: "alpha", IdentityPath: filepath.Join(t.TempDir(), "custom-alpha.key"), NetworkID: NetworkID, ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}}
	zulu := Config{Profile: "zulu", IdentityPath: filepath.Join(t.TempDir(), "custom-zulu.key"), NetworkID: NetworkID, ListenAddresses: []string{"/ip4/0.0.0.0/tcp/1234"}}
	if err := SaveLastRun(zulu); err != nil {
		t.Fatal(err)
	}
	if err := SaveLastRun(alpha); err != nil {
		t.Fatal(err)
	}
	profiles, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, profile := range profiles {
		names = append(names, profile.Name)
		if profile.Name == "alpha" && profile.Config.IdentityPath != alpha.IdentityPath {
			t.Fatalf("profile identity path changed: got %q want %q", profile.Config.IdentityPath, alpha.IdentityPath)
		}
	}
	if !slices.Equal(names, []string{"alpha", "zulu"}) {
		t.Fatalf("profile order = %v, want [alpha zulu]", names)
	}
}

func TestListProfilesIncludesIdentityOnlyDirectoryWithoutMigratingIt(t *testing.T) {
	setTestUserConfigDir(t)
	dir, err := ProfileDir("identity-only")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identityPath := filepath.Join(dir, "identity.key")
	if err := os.WriteFile(identityPath, []byte("test identity bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	profiles, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 || profiles[0].Name != "identity-only" || profiles[0].Config.IdentityPath != identityPath {
		t.Fatalf("identity-only profile was not exposed: %+v", profiles)
	}
	if _, err := os.Stat(filepath.Join(dir, "last-run.json")); !os.IsNotExist(err) {
		t.Fatalf("listing profiles wrote or changed settings: stat err=%v", err)
	}
}

func TestListProfilesSkipsIncompleteOrphanWithoutHidingOtherProfiles(t *testing.T) {
	setTestUserConfigDir(t)
	valid := Config{
		Profile: "valid", IdentityPath: filepath.Join(t.TempDir(), "valid.key"),
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: NetworkID,
	}
	if err := SaveLastRun(valid); err != nil {
		t.Fatal(err)
	}
	orphanDir, err := ProfileDir("orphan")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRecentRun(filepath.Join(orphanDir, "last-run.json"), Config{
		Profile: "orphan", IdentityPath: filepath.Join(orphanDir, "identity.key"), NetworkID: NetworkID,
	}); err != nil {
		t.Fatal(err)
	}

	profiles, err := ListProfiles()
	if err != nil {
		t.Fatalf("list profiles with one incomplete orphan: %v", err)
	}
	if len(profiles) != 1 || profiles[0].Name != "valid" {
		t.Fatalf("incomplete orphan hid or added selectable profiles: %+v", profiles)
	}
	if _, found, err := LoadProfileForStartup("orphan"); err != nil || found {
		t.Fatalf("orphan without an identity was restored: found=%t err=%v", found, err)
	}
}

func TestIncompleteProfileSettingsPreserveIdentityAndRestoreWithDefaults(t *testing.T) {
	setTestUserConfigDir(t)
	profileDir, err := ProfileDir("recoverable")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		t.Fatal(err)
	}
	identityPath := filepath.Join(profileDir, "identity.key")
	if err := os.WriteFile(identityPath, []byte("test-owned placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	valid := Config{
		Profile: "recoverable", IdentityPath: identityPath,
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: NetworkID,
	}
	if err := SaveLastRun(valid); err != nil {
		t.Fatal(err)
	}
	if err := saveRecentRun(filepath.Join(profileDir, "last-run.json"), Config{
		Profile: "recoverable", IdentityPath: identityPath, NetworkID: NetworkID,
		PortMappingMode: "disabled",
	}); err != nil {
		t.Fatal(err)
	}

	profiles, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 || profiles[0].Name != "recoverable" {
		t.Fatalf("incomplete profile was not recoverable: %+v", profiles)
	}
	listed := profiles[0].Config
	if listed.IdentityPath != identityPath || len(listed.ListenAddresses) == 0 || listed.PortMappingMode != "disabled" {
		t.Fatalf("profile defaults did not preserve identity and valid saved options: %+v", listed)
	}

	startup, found, err := LoadStartupConfig()
	if err != nil || !found {
		t.Fatalf("restore incomplete active profile: found=%t err=%v", found, err)
	}
	if startup.Profile != "recoverable" || startup.IdentityPath != identityPath || len(startup.ListenAddresses) == 0 {
		t.Fatalf("startup did not preserve the existing identity with usable defaults: %+v", startup)
	}
}

func TestSaveLastRunRejectsIncompleteSettingsWithoutReplacingValidProfile(t *testing.T) {
	setTestUserConfigDir(t)
	valid := Config{
		Profile: "stable", IdentityPath: filepath.Join(t.TempDir(), "stable.key"),
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"}, NetworkID: NetworkID,
	}
	if err := SaveLastRun(valid); err != nil {
		t.Fatal(err)
	}
	path, err := RecentConfigPathFor(valid.Profile)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveLastRun(Config{Profile: valid.Profile, IdentityPath: valid.IdentityPath, NetworkID: NetworkID}); !errors.Is(err, ErrIncompleteProfileSettings) {
		t.Fatalf("SaveLastRun error = %v, want ErrIncompleteProfileSettings", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatal("incomplete settings replaced an existing valid profile")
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
