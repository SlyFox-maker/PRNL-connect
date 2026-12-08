//go:build !pornaul_lab

package main

import (
	"strings"
	"testing"

	"github.com/pornaul/pornaul/internal/config"
)

func TestStandardBuildExposesNoLaboratoryRuntimeInterface(t *testing.T) {
	if strings.Contains(applicationHelpText(), "lab-local-stun-provider") {
		t.Fatal("standard help exposes the laboratory observer option")
	}
	if err := validateBuildRuntime(config.Config{LabSTUNProvider: "8.8.8.9:3478"}); err == nil {
		t.Fatal("standard build runtime accepted a laboratory provider")
	}
}
