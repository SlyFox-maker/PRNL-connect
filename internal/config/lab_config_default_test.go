//go:build !pornaul_lab

package config

import (
	"strings"
	"testing"
)

func TestStandardBuildRejectsLaboratorySTUNFlag(t *testing.T) {
	_, err := Parse([]string{"-lab-local-stun-provider", "8.8.8.9:3478"})
	if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Fatalf("standard build accepted or misreported laboratory flag: %v", err)
	}
}
