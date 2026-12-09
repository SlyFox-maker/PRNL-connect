//go:build pornaul_lab

package node

import "testing"

func TestLaboratoryCoreAllowsOnlyConfiguredManualObserver(t *testing.T) {
	policy := ExternalSTUNPolicy{Mode: "manual"}
	provider, err := validateRuntimeSTUNConfig("8.8.8.9:3478", policy)
	if err != nil {
		t.Fatal(err)
	}
	providers := runtimeExternalSTUNProviders(provider, policy, true)
	if len(providers) != 1 || providers[0].address != "8.8.8.9:3478" {
		t.Fatalf("local-only provider selection = %+v", providers)
	}
	if got := runtimeExternalSTUNProviders(provider, policy, false); len(got) != 0 {
		t.Fatalf("automatic/manual-fallback request was allowed: %+v", got)
	}
	if got := runtimeExternalSTUNProviders("", ExternalSTUNPolicy{Mode: "auto"}, true); len(got) != 0 {
		t.Fatalf("provider catalog was reachable in lab build: %+v", got)
	}
	for _, invalid := range []struct {
		provider string
		policy   ExternalSTUNPolicy
	}{
		{"", policy},
		{"stun.example.net:3478", policy},
		{"8.8.8.9:3479", policy},
		{"8.8.8.9:3478", ExternalSTUNPolicy{Mode: "auto"}},
		{"8.8.8.9:3478", ExternalSTUNPolicy{Mode: "manual", CustomServers: []string{"stun.example.net:3478"}}},
		{"8.8.8.9:3478", ExternalSTUNPolicy{Mode: "manual", ProviderOnly: "stun.cloudflare.com:3478"}},
	} {
		if _, err := validateRuntimeSTUNConfig(invalid.provider, invalid.policy); err == nil {
			t.Errorf("unsafe laboratory provider config accepted: %+v", invalid)
		}
	}
}
