package config

import (
	"reflect"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/ip4/0.0.0.0/tcp/4001", "/ip6/::/tcp/4001"}
	if !reflect.DeepEqual(cfg.ListenAddresses, want) {
		t.Fatalf("listen addresses = %v, want %v", cfg.ListenAddresses, want)
	}
	if cfg.IdentityPath != "data/identity.key" {
		t.Fatalf("identity path = %q", cfg.IdentityPath)
	}
}

func TestParseCustomListen(t *testing.T) {
	cfg, err := Parse([]string{"-listen", "/ip4/127.0.0.1/tcp/0, /ip6/::1/tcp/0", "-identity", "node.key"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/ip4/127.0.0.1/tcp/0", "/ip6/::1/tcp/0"}
	if !reflect.DeepEqual(cfg.ListenAddresses, want) || cfg.IdentityPath != "node.key" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
}

func TestParseRejectsEmptyListenEntry(t *testing.T) {
	if _, err := Parse([]string{"-listen", "/ip4/127.0.0.1/tcp/0,"}); err == nil {
		t.Fatal("expected empty listen entry to fail")
	}
}

func TestParseBootstrapOptions(t *testing.T) {
	cfg, err := Parse([]string{"-bootstrap-peer", "/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bootstrap || cfg.BootstrapPeer == "" {
		t.Fatalf("unexpected bootstrap config: %#v", cfg)
	}
	server, err := Parse([]string{"-bootstrap"})
	if err != nil {
		t.Fatal(err)
	}
	if !server.Bootstrap {
		t.Fatal("bootstrap mode was not enabled")
	}
}

func TestParseAllowsBootstrapRoleWithEntryHint(t *testing.T) {
	cfg, err := Parse([]string{"-bootstrap", "-bootstrap-peer", "/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"})
	if err != nil || !cfg.Bootstrap || cfg.BootstrapPeer == "" {
		t.Fatalf("bootstrap role and entry hint must be independent: %#v, %v", cfg, err)
	}
}

func TestParseHeadlessOption(t *testing.T) {
	cfg, err := Parse([]string{"-headless"})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Headless {
		t.Fatal("headless mode was not enabled")
	}
}
