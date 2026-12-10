package config

import (
	"slices"
	"strings"
	"testing"
)

func TestParseWSSListenerDefaultsToAutomaticIdentityAndKeepsOptionalWebPKI(t *testing.T) {
	address := "/ip4/0.0.0.0/tcp/443/tls/sni/relay.example.test/ws"
	if _, err := Parse([]string{"-listen", "/ip4/0.0.0.0/tcp/0/wss"}); err != nil {
		t.Fatalf("automatic WSS listener without hostname or certificate: %v", err)
	}
	if _, err := Parse([]string{"-listen", address, "-wss-tls-cert", "fullchain.pem"}); err == nil || !strings.Contains(err.Error(), "both -wss-tls-cert and -wss-tls-key") {
		t.Fatalf("WSS listener with partial certificate pair error = %v", err)
	}
	if _, err := Parse([]string{"-listen", "/ip4/0.0.0.0/tcp/443/tls/ws", "-wss-tls-cert", "fullchain.pem", "-wss-tls-key", "privkey.pem"}); err == nil || !strings.Contains(err.Error(), "hostname") {
		t.Fatalf("WebPKI listener without SNI error = %v", err)
	}
	if _, err := Parse([]string{"-listen", address, "-wss-tls-cert", "fullchain.pem", "-wss-tls-key", "privkey.pem"}); err != nil {
		t.Fatalf("valid WSS startup configuration: %v", err)
	}
	if _, err := Parse([]string{"-listen", address, "-listen", "/ip4/0.0.0.0/tcp/444/ws", "-wss-tls-cert", "fullchain.pem", "-wss-tls-key", "privkey.pem"}); err == nil || !strings.Contains(err.Error(), "plaintext WebSocket") {
		t.Fatalf("mixed WSS/plain WebSocket configuration error = %v", err)
	}
	defaults, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(defaults.ListenAddresses, "/ip4/0.0.0.0/tcp/0/wss") || !slices.Contains(defaults.ListenAddresses, "/ip6/::/tcp/0/wss") {
		t.Fatalf("standard defaults lack automatic WSS listeners: %v", defaults.ListenAddresses)
	}
}

func TestWSSCertificatePathsPersistWithProfile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := Config{
		Profile: "wss-relay", IdentityPath: "/task-owned/identity.key", NetworkID: NetworkID,
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/443/tls/sni/relay.example.test/ws"},
		WSSTLSCertFile:  "/etc/pornaul/fullchain.pem", WSSTLSKeyFile: "/etc/pornaul/privkey.pem",
	}
	if err := SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	saved, found, err := LoadProfileForStartup("wss-relay")
	if err != nil || !found {
		t.Fatalf("load saved WSS settings: found=%t err=%v", found, err)
	}
	if saved.WSSTLSCertFile != cfg.WSSTLSCertFile || saved.WSSTLSKeyFile != cfg.WSSTLSKeyFile {
		t.Fatalf("saved WSS certificate paths = %q / %q", saved.WSSTLSCertFile, saved.WSSTLSKeyFile)
	}
}
