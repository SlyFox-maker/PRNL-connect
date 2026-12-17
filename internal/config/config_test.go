package config

import (
	"reflect"
	"testing"
	"time"
)

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0", "/ip4/0.0.0.0/tcp/0/wss", "/ip6/::/tcp/0/wss", "/ip4/0.0.0.0/udp/0/quic-v1", "/ip6/::/udp/0/quic-v1", "/ip4/0.0.0.0/udp/0/webrtc-direct", "/ip6/::/udp/0/webrtc-direct"}
	if !reflect.DeepEqual(cfg.ListenAddresses, want) {
		t.Fatalf("listen addresses = %v, want %v", cfg.ListenAddresses, want)
	}
	if cfg.IdentityPath != "data/identity.key" {
		t.Fatalf("identity path = %q", cfg.IdentityPath)
	}
	if cfg.PortMappingMode != "enabled" {
		t.Fatalf("research default port mapping mode = %q, want enabled", cfg.PortMappingMode)
	}
	if cfg.STUNMode != "auto" {
		t.Fatalf("internal PRNL STUN mode = %q, want auto", cfg.STUNMode)
	}
	if cfg.ExternalSTUNMode != "auto" || cfg.ExternalSTUNAllowRussian || cfg.ExternalSTUNDenyRussian || cfg.ExternalSTUNOnlyProvider != "" {
		t.Fatalf("unexpected External STUN defaults: %+v", cfg)
	}
	if cfg.EnableLANDiscovery {
		t.Fatal("LAN discovery must be opt-in")
	}
}

func TestParseLANDiscoveryIsExplicitlyEnabled(t *testing.T) {
	cfg, err := Parse([]string{"-lan-discovery"})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.EnableLANDiscovery {
		t.Fatal("-lan-discovery did not enable local peer discovery")
	}
}

func TestCoordinationServiceRequiresOptInAndPersistsPerProfile(t *testing.T) {
	configRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configRoot)
	t.Setenv("APPDATA", configRoot)
	defaults, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.CoordinationService {
		t.Fatal("Coordination v2 must be disabled by default")
	}
	enabled, err := Parse([]string{"-coordination-service"})
	if err != nil || !enabled.CoordinationService {
		t.Fatalf("explicit Coordination v2 opt-in = %+v, err=%v", enabled.CoordinationService, err)
	}
	saved := Config{Profile: "nat3-coordinator", IdentityPath: "/task-owned/identity.key", ListenAddresses: []string{"/ip4/0.0.0.0/udp/0/quic-v1"}, NetworkID: NetworkID, CoordinationService: true}
	if err := SaveLastRun(saved); err != nil {
		t.Fatal(err)
	}
	loaded, err := Parse([]string{"-profile", "nat3-coordinator"})
	if err != nil || !loaded.CoordinationService {
		t.Fatalf("saved coordinator opt-in was not loaded: enabled=%t err=%v", loaded.CoordinationService, err)
	}
	disabled, err := Parse([]string{"-profile", "nat3-coordinator", "-coordination-service=false"})
	if err != nil || disabled.CoordinationService {
		t.Fatalf("explicit opt-out did not override the saved profile: enabled=%t err=%v", disabled.CoordinationService, err)
	}
}

func TestParseExternalSTUNPolicyAndProviders(t *testing.T) {
	cfg, err := Parse([]string{"-external-stun-mode", "auto", "-external-stun-provider", "stun.example.net:3478", "-external-stun-provider", "ru@stun.example.ru:3478", "-external-stun-only-provider", "stun.cloudflare.com:3478", "-external-stun-allow-russian"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ExternalSTUNMode != "auto" || !cfg.ExternalSTUNAllowRussian || len(cfg.ExternalSTUNProviders) != 2 || cfg.ExternalSTUNOnlyProvider != "stun.cloudflare.com:3478" {
		t.Fatalf("external STUN flags not applied: %+v", cfg)
	}
	if _, err := Parse([]string{"-external-stun-mode", "always"}); err == nil {
		t.Fatal("unknown external STUN mode accepted")
	}
	if _, err := Parse([]string{"-external-stun-provider", "stun.example.net:3478", "-external-stun-provider", "bad@stun.example.net:3478"}); err == nil {
		t.Fatal("unknown provider classification accepted")
	}
	if _, err := Parse([]string{"-external-stun-provider", "stun.example.net:3478x"}); err == nil {
		t.Fatal("nonnumeric STUN port accepted")
	}
	for _, value := range []string{"bad@stun.cloudflare.com:3478", "stun.cloudflare.com", "stun.cloudflare.com:0"} {
		if _, err := Parse([]string{"-external-stun-only-provider", value}); err == nil {
			t.Errorf("invalid provider-only endpoint %q accepted", value)
		}
	}
}

func TestParsePortMappingModeCanBeDisabledExplicitly(t *testing.T) {
	defaultConfig, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if defaultConfig.PortMappingMode != "enabled" {
		t.Fatalf("default port mapping mode = %q, want enabled", defaultConfig.PortMappingMode)
	}
	for _, args := range [][]string{
		{"-port-mapping", "disabled"},
		{"-port-mapping=disabled"},
		{"--port-mapping=disabled"},
	} {
		disabled, err := Parse(args)
		if err != nil {
			t.Fatalf("Parse(%q): %v", args, err)
		}
		if disabled.PortMappingMode != "disabled" {
			t.Fatalf("Parse(%q) port mapping mode = %q, want disabled", args, disabled.PortMappingMode)
		}
	}
	for _, args := range [][]string{{"-port-mapping", "maybe"}, {"-port-mapping=false"}} {
		if _, err := Parse(args); err == nil {
			t.Fatalf("Parse(%q) accepted an invalid port mapping mode", args)
		}
	}
}

func TestLegacyProfileWithoutExternalSTUNFieldsUsesCurrentDefaults(t *testing.T) {
	setTestUserConfigDir(t)
	if err := SaveLastRun(Config{
		Profile: "legacy", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"},
		IdentityPath: "/profiles/legacy/identity.key", NetworkID: NetworkID,
	}); err != nil {
		t.Fatal(err)
	}
	loaded, found, err := LoadProfile("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if !found || loaded.Profile != "legacy" || loaded.IdentityPath != "/profiles/legacy/identity.key" {
		t.Fatalf("legacy profile did not load: found=%t config=%+v", found, loaded)
	}
	cfg, err := Parse([]string{"-profile", "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ExternalSTUNMode != "auto" || cfg.ExternalSTUNAllowRussian || cfg.ExternalSTUNDenyRussian || len(cfg.ExternalSTUNProviders) != 0 {
		t.Fatalf("missing legacy STUN fields did not receive current defaults: %+v", cfg)
	}
}

func TestExternalSTUNDefaultCanBeDisabledAndRussianRemainsOptIn(t *testing.T) {
	for _, args := range [][]string{{"-external-stun-mode", "disabled"}, {"--external-stun-mode=disabled"}} {
		cfg, err := Parse(args)
		if err != nil {
			t.Fatalf("Parse(%q): %v", args, err)
		}
		if cfg.ExternalSTUNMode != "disabled" || cfg.ExternalSTUNAllowRussian {
			t.Fatalf("Parse(%q) did not preserve External STUN opt-out: %+v", args, cfg)
		}
	}
	cfg, err := NewPeerProfileConfig("stun-defaults")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.STUNMode != "auto" || cfg.ExternalSTUNMode != "auto" || cfg.ExternalSTUNAllowRussian || cfg.ExternalSTUNDenyRussian {
		t.Fatalf("new profile STUN defaults = %+v", cfg)
	}
}

func TestSavedExternalSTUNOptOutRemainsProfileSpecific(t *testing.T) {
	setTestUserConfigDir(t)
	if err := SaveLastRun(Config{
		Profile: "stun-disabled", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"},
		IdentityPath: "/profiles/stun-disabled/identity.key", NetworkID: NetworkID,
		ExternalSTUNMode: "disabled",
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"-profile", "stun-disabled"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ExternalSTUNMode != "disabled" {
		t.Fatalf("saved profile opt-out = %q, want disabled", cfg.ExternalSTUNMode)
	}
}

func TestExplicitProfileRestoresLANDiscoveryUnlessOverridden(t *testing.T) {
	setTestUserConfigDir(t)
	if err := SaveLastRun(Config{
		Profile: "lan-profile", ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0"},
		IdentityPath: "/profile/lan-profile/identity.key", NetworkID: NetworkID,
		PortMappingMode: "disabled", EnableLANDiscovery: true,
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := Parse([]string{"-profile", "lan-profile"})
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.EnableLANDiscovery {
		t.Fatal("explicit profile did not restore LAN Discovery")
	}
	configured, err := Parse([]string{"-profile", "lan-profile", "-lan-discovery=false"})
	if err != nil {
		t.Fatal(err)
	}
	if configured.EnableLANDiscovery {
		t.Fatal("explicit LAN Discovery flag did not override profile settings")
	}
}

func TestProfileRestoresPortMappingPolicyUnlessExplicitlyOverridden(t *testing.T) {
	setTestUserConfigDir(t)
	if err := SaveLastRun(Config{
		Profile: "mapping", ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		IdentityPath: "/profiles/mapping/identity.key", NetworkID: NetworkID, PortMappingMode: "disabled",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := Parse([]string{"-profile", "mapping"})
	if err != nil {
		t.Fatal(err)
	}
	if got.PortMappingMode != "disabled" {
		t.Fatalf("profile port mapping mode = %q, want saved disabled policy", got.PortMappingMode)
	}

	overridden, err := Parse([]string{"-profile", "mapping", "-port-mapping", "enabled"})
	if err != nil {
		t.Fatal(err)
	}
	if overridden.PortMappingMode != "enabled" {
		t.Fatalf("explicit port mapping mode = %q, want enabled override", overridden.PortMappingMode)
	}
}

func TestParseBootstrapDefaultsToPort4001(t *testing.T) {
	cfg, err := Parse([]string{"-bootstrap"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/ip4/0.0.0.0/tcp/4001", "/ip6/::/tcp/4001", "/ip4/0.0.0.0/tcp/4001/wss", "/ip6/::/tcp/4001/wss", "/ip4/0.0.0.0/udp/4001/quic-v1", "/ip6/::/udp/4001/quic-v1", "/ip4/0.0.0.0/udp/0/webrtc-direct", "/ip6/::/udp/0/webrtc-direct"}
	if !reflect.DeepEqual(cfg.ListenAddresses, want) {
		t.Fatalf("bootstrap listen addresses = %v, want %v", cfg.ListenAddresses, want)
	}
}

func TestParseSTUNDiagnosticIsOptIn(t *testing.T) {
	ordinary, err := Parse(nil)
	if err != nil || ordinary.STUNDiagnostic {
		t.Fatalf("STUN diagnostic should be disabled by default: %+v, %v", ordinary, err)
	}
	diagnostic, err := Parse([]string{"-stun-diagnostic"})
	if err != nil || !diagnostic.STUNDiagnostic {
		t.Fatalf("STUN diagnostic flag was not applied: %+v, %v", diagnostic, err)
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

func TestParseAccumulatesRepeatedListenFlags(t *testing.T) {
	cfg, err := Parse([]string{"-listen", "/ip4/127.0.0.1/tcp/0", "-listen", "/ip4/127.0.0.1/udp/0/quic-v1", "-listen", "/ip6/::1/tcp/0,/ip6/::1/udp/0/quic-v1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1", "/ip6/::1/tcp/0", "/ip6/::1/udp/0/quic-v1"}
	if !reflect.DeepEqual(cfg.ListenAddresses, want) {
		t.Fatalf("listen addresses = %v, want %v", cfg.ListenAddresses, want)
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

func TestBootstrapPeerFlagAcceptsConnectURIAndKeepsAllTransportHints(t *testing.T) {
	id := connectTestPeerID(t)
	addresses := []string{
		"/ip4/203.0.113.11/tcp/4101/p2p/" + id.String(),
		"/ip6/2001:db8::11/udp/4102/quic-v1/p2p/" + id.String(),
	}
	link, err := FormatConnectURI(id, addresses)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"-bootstrap-peer", link})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bootstrap || cfg.BootstrapPeer != addresses[0] || !reflect.DeepEqual(cfg.EntryPoints, addresses) {
		t.Fatalf("CLI invitation config = %#v, want first peer hint and all transport hints", cfg)
	}
}

func TestBootstrapEntryHintDoesNotSelectBootstrapPort(t *testing.T) {
	cfg, err := Parse([]string{"-bootstrap-peer", "/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bootstrap || cfg.ListenAddresses[0] != "/ip4/0.0.0.0/tcp/0" || cfg.ListenAddresses[4] != "/ip4/0.0.0.0/udp/0/quic-v1" {
		t.Fatalf("ordinary peer with entry hint did not get automatic listen ports: %+v", cfg)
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

func TestParseRelayLimits(t *testing.T) {
	cfg, err := Parse([]string{"-relay", "-relay-max-reservations", "4", "-relay-max-circuits", "2", "-relay-circuit-duration", "1m", "-relay-circuit-bytes", "65536"})
	if err != nil || !cfg.Relay || cfg.RelayMaxReservations != 4 || cfg.RelayMaxCircuits != 2 || cfg.RelayCircuitsPerPeer != 2 || cfg.RelayReservationTTL != time.Hour || cfg.RelayCircuitDuration != time.Minute || cfg.RelayCircuitBytes != 65536 {
		t.Fatalf("relay config: %+v, %v", cfg, err)
	}
	custom, err := Parse([]string{"-relay-max-circuits", "3", "-relay-circuits-per-peer", "2", "-relay-reservation-ttl", "30m"})
	if err != nil || custom.RelayCircuitsPerPeer != 2 || custom.RelayReservationTTL != 30*time.Minute {
		t.Fatalf("custom relay limits: %+v, %v", custom, err)
	}
	if _, err := Parse([]string{"-relay-max-circuits", "2", "-relay-circuits-per-peer", "3"}); err == nil {
		t.Fatal("per-peer circuit limit exceeded global limit")
	}
	if _, err := Parse([]string{"-relay-reservation-ttl", "5s"}); err == nil {
		t.Fatal("unsafe reservation TTL accepted")
	}
	if _, err := Parse([]string{"-relay-max-circuits", "0"}); err == nil {
		t.Fatal("invalid relay circuit limit accepted")
	}
}

func TestRelayPolicyModes(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil || cfg.RelayMode != "auto" {
		t.Fatalf("default Relay policy: %+v, %v", cfg, err)
	}
	for _, mode := range []string{"auto", "enabled", "disabled"} {
		cfg, err := Parse([]string{"-relay-mode", mode})
		if err != nil || cfg.RelayMode != mode {
			t.Fatalf("Relay mode %s: %+v, %v", mode, cfg, err)
		}
	}
	cfg, err = Parse([]string{"-relay"})
	if err != nil || cfg.RelayMode != "enabled" {
		t.Fatalf("legacy Relay flag: %+v, %v", cfg, err)
	}
	if _, err := Parse([]string{"-relay-mode", "unknown"}); err == nil {
		t.Fatal("unknown Relay mode accepted")
	}
	if _, err := Parse([]string{"-relay", "-relay-mode", "disabled"}); err == nil {
		t.Fatal("conflicting Relay flags accepted")
	}
}

func TestRelayDiagnosticRequiresExplicitOptIn(t *testing.T) {
	if _, err := Parse([]string{"-relay-only", "not-an-id"}); err == nil {
		t.Fatal("relay-only accepted without diagnostic mode")
	}
	if _, err := Parse([]string{"-relay-block-outbound-direct", "peer-id"}); err == nil {
		t.Fatal("outbound-only direct gate accepted without diagnostic mode")
	}
	cfg, err := Parse([]string{"-relay-diagnostic", "-relay-force", "/ip4/127.0.0.1/tcp/4001/p2p/test", "-relay-only", "test"})
	if err != nil || !cfg.RelayDiagnostic || cfg.ForceRelay == "" || cfg.RelayOnlyPeer != "test" {
		t.Fatalf("diagnostic flags were lost: %+v, %v", cfg, err)
	}
	cfg, err = Parse([]string{"-relay-diagnostic", "-relay-block-outbound-direct", "peer-id"})
	if err != nil || cfg.BlockOutboundDirectPeer != "peer-id" {
		t.Fatalf("outbound-only direct gate was not parsed: %+v, %v", cfg, err)
	}
}

func TestHolePunchDiagnosticFlags(t *testing.T) {
	if _, err := Parse([]string{"-hole-punch-local-test"}); err == nil {
		t.Fatal("local DCUtR test accepted without explicit relay diagnostics")
	}
	if _, err := Parse([]string{"-hole-punch-local-test", "-relay-diagnostic", "-relay-force", "relay", "-relay-only", "relay", "-no-hole-punch"}); err == nil {
		t.Fatal("local DCUtR test accepted while hole punching is disabled")
	}
	cfg, err := Parse([]string{"-hole-punch-local-test", "-relay-diagnostic", "-relay-force", "relay", "-relay-only", "relay"})
	if err != nil || !cfg.HolePunchLocalTest || cfg.DisableHolePunching {
		t.Fatalf("diagnostic DCUtR flags: %+v, %v", cfg, err)
	}
}
