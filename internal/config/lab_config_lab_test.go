//go:build pornaul_lab

package config

import (
	"strings"
	"testing"
)

func TestLaboratorySTUNRequiresManualIsolatedObserver(t *testing.T) {
	valid := []string{"-external-stun-mode", "manual", "-lab-local-stun-provider", "8.8.8.9:3478"}
	cfg, err := Parse(valid)
	if err != nil || cfg.LabSTUNProvider != "8.8.8.9:3478" {
		t.Fatalf("valid local observer config = %+v, %v", cfg, err)
	}
	for _, args := range [][]string{
		{"-lab-local-stun-provider", "8.8.8.9:3478"},
		{"-external-stun-mode", "manual", "-lab-local-stun-provider", "stun.example.net:3478"},
		{"-external-stun-mode", "manual", "-lab-local-stun-provider", "8.8.8.9:3479"},
		{"-external-stun-mode", "manual", "-lab-local-stun-provider", "8.8.8.9:3478", "-external-stun-provider", "stun.example.net:3478"},
		{"-external-stun-mode", "manual", "-lab-local-stun-provider", "8.8.8.9:3478", "-external-stun-only-provider", "stun.cloudflare.com:3478"},
		{"-external-stun-mode", "auto", "-lab-local-stun-provider", "8.8.8.9:3478"},
		{"-external-stun-mode", "manual"},
	} {
		if _, err := Parse(args); err == nil {
			t.Errorf("unsafe or incomplete laboratory STUN config was accepted: %v", args)
		}
	}
	if _, err := Parse([]string{"-external-stun-mode", "manual"}); err == nil || !strings.Contains(err.Error(), "blocks external STUN") {
		t.Errorf("catalog External STUN was not blocked: %v", err)
	}
}
