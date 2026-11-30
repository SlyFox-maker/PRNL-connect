package config

import (
	"reflect"
	"slices"
	"testing"
)

const listenPersistencePeerID = "12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"

func TestAssignedUDPListenAddressesAreStoredWithoutPeerIdentity(t *testing.T) {
	configured := []string{
		"/ip4/0.0.0.0/tcp/0",
		"/ip4/0.0.0.0/udp/0/quic-v1",
		"/ip6/::/udp/0/quic-v1",
	}
	active := []string{
		"/ip4/0.0.0.0/tcp/49151/p2p/" + listenPersistencePeerID,
		"/ip4/0.0.0.0/udp/49152/quic-v1/p2p/" + listenPersistencePeerID,
		"/ip6/::/udp/49153/quic-v1/p2p/" + listenPersistencePeerID,
		"/ip4/192.168.1.10/udp/49154/quic-v1/p2p/" + listenPersistencePeerID,
	}
	want := []string{
		"/ip4/0.0.0.0/udp/49152/quic-v1",
		"/ip6/::/udp/49153/quic-v1",
	}
	if got := AssignedUDPListenAddresses(configured, active, listenPersistencePeerID); !reflect.DeepEqual(got, want) {
		t.Fatalf("assigned UDP addresses = %v, want %v", got, want)
	}
}

func TestApplyPreferredUDPListenAddressesOnlyReusesMatchingAutoPorts(t *testing.T) {
	configured := []string{
		"/ip4/0.0.0.0/tcp/0",
		"/ip4/0.0.0.0/udp/0/quic-v1",
		"/ip6/::/udp/0/quic-v1",
	}
	preferred := []string{
		"/ip4/0.0.0.0/udp/49152/quic-v1",
		"/ip6/::/udp/49153/quic-v1",
	}
	want := []string{
		"/ip4/0.0.0.0/tcp/0",
		"/ip4/0.0.0.0/udp/49152/quic-v1",
		"/ip6/::/udp/49153/quic-v1",
	}
	got, applied := ApplyPreferredUDPListenAddresses(configured, preferred)
	if !applied || !reflect.DeepEqual(got, want) {
		t.Fatalf("preferred listen addresses = %v, applied=%t; want %v", got, applied, want)
	}
	specific := []string{"/ip4/127.0.0.1/udp/0/quic-v1"}
	unchanged, applied := ApplyPreferredUDPListenAddresses(specific, []string{"/ip4/192.168.1.10/udp/49152/quic-v1"})
	if applied || !reflect.DeepEqual(unchanged, specific) {
		t.Fatalf("unmatched local address changed config: %v, applied=%t", unchanged, applied)
	}
}

func TestApplyPreferredPortMatchesConcreteAddressForWildcardListener(t *testing.T) {
	configured := []string{"/ip4/0.0.0.0/udp/0/quic-v1", "/ip6/::/udp/0/quic-v1"}
	preferred := []string{
		"/ip4/192.168.1.12/udp/45231/quic-v1",
		"/ip6/2001:db8::12/udp/45232/quic-v1",
	}
	want := []string{"/ip4/0.0.0.0/udp/45231/quic-v1", "/ip6/::/udp/45232/quic-v1"}
	got, applied := ApplyPreferredUDPListenAddresses(configured, preferred)
	if !applied || !reflect.DeepEqual(got, want) {
		t.Fatalf("wildcard listener did not reuse its saved port: got %v applied=%t want %v", got, applied, want)
	}
}

func TestPreferredPortsAreConsumedOnceForRepeatedFamilyListeners(t *testing.T) {
	configured := []string{"/ip4/0.0.0.0/udp/0/quic-v1", "/ip4/0.0.0.0/udp/0/quic-v1"}
	preferred := []string{"/ip4/0.0.0.0/udp/45231/quic-v1", "/ip4/0.0.0.0/udp/45232/quic-v1"}
	want := []string{"/ip4/0.0.0.0/udp/45231/quic-v1", "/ip4/0.0.0.0/udp/45232/quic-v1"}
	got, applied := ApplyPreferredUDPListenAddresses(configured, preferred)
	if !applied || !reflect.DeepEqual(got, want) {
		t.Fatalf("repeated listeners reused or lost a port: got=%v applied=%t want=%v", got, applied, want)
	}
	active := []string{
		"/ip4/0.0.0.0/udp/45231/quic-v1",
		"/ip4/0.0.0.0/udp/45232/quic-v1",
	}
	if got := AssignedUDPListenAddresses(configured, active, ""); !reflect.DeepEqual(got, preferred) {
		t.Fatalf("repeated active listener ports were not saved independently: %v", got)
	}
}

func TestProfilePersistsPreferredUDPListenAddresses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	want := []string{"/ip4/0.0.0.0/udp/49152/quic-v1"}
	cfg := Config{
		Profile: "stable", IdentityPath: "/profile/stable/identity.key",
		ListenAddresses:             []string{"/ip4/0.0.0.0/udp/0/quic-v1"},
		PreferredUDPListenAddresses: want,
	}
	if err := SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	got, found, err := LoadStartupConfig()
	if err != nil || !found {
		t.Fatalf("load saved profile: found=%t err=%v", found, err)
	}
	if !reflect.DeepEqual(got.PreferredUDPListenAddresses, want) {
		t.Fatalf("preferred UDP listen addresses = %v, want %v", got.PreferredUDPListenAddresses, want)
	}
}

func TestParseExplicitProfileRestoresSavedUDPPortUnlessListenIsOverridden(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	profile := Config{
		Profile: "portable-peer", IdentityPath: "/profile/portable-peer/identity.key",
		ListenAddresses: []string{
			"/ip4/0.0.0.0/tcp/0",
			"/ip4/0.0.0.0/udp/0/quic-v1",
		},
		PreferredUDPListenAddresses: []string{"/ip4/0.0.0.0/udp/45321/quic-v1"},
	}
	if err := SaveLastRun(profile); err != nil {
		t.Fatal(err)
	}

	parsed, err := Parse([]string{"-profile", profile.Profile})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed.PreferredUDPListenAddresses, profile.PreferredUDPListenAddresses) {
		t.Fatalf("explicit profile lost saved UDP listen preference: got %v, want %v", parsed.PreferredUDPListenAddresses, profile.PreferredUDPListenAddresses)
	}
	listen, applied := ApplyPreferredUDPListenAddresses(parsed.ListenAddresses, parsed.PreferredUDPListenAddresses)
	if !applied || !slices.Contains(listen, "/ip4/0.0.0.0/udp/45321/quic-v1") {
		t.Fatalf("explicit profile did not reuse saved UDP port: applied=%t listen=%v", applied, listen)
	}

	overridden, err := Parse([]string{"-profile", profile.Profile, "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(overridden.PreferredUDPListenAddresses) != 0 {
		t.Fatalf("explicit -listen unexpectedly inherited saved UDP preference: %v", overridden.PreferredUDPListenAddresses)
	}
}
