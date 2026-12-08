//go:build !pornaul_lab

package node

import "testing"

func TestStandardRuntimeRejectsLaboratorySTUNProvider(t *testing.T) {
	if _, err := validateRuntimeSTUNConfig("8.8.8.9:3478", ExternalSTUNPolicy{Mode: "manual"}); err == nil {
		t.Fatal("standard Core accepted a laboratory STUN provider")
	}
}
