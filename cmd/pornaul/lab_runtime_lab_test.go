//go:build pornaul_lab && linux

package main

import (
	"strings"
	"testing"

	"github.com/pornaul/pornaul/internal/config"
)

func TestLaboratoryRuntimeRejectsObserverOutsideIsolatedHarness(t *testing.T) {
	t.Setenv("PRNL_LAB_INNER", "")
	t.Setenv("PRNL_LAB_PARENT_NETNS_INO", "")
	err := validateBuildRuntime(config.Config{
		LabSTUNProvider:  "8.8.8.9:3478",
		ExternalSTUNMode: "manual",
	})
	if err == nil || !strings.Contains(err.Error(), "isolated namespace harness") {
		t.Fatalf("laboratory observer was not blocked outside the harness: %v", err)
	}
}
