//go:build pornaul_lab && linux

package main

import (
	"errors"
	"os"
	"strconv"
	"syscall"

	"github.com/pornaul/pornaul/internal/config"
)

func validateBuildRuntime(cfg config.Config) error {
	if cfg.LabSTUNProvider == "" {
		return nil
	}
	if cfg.ExternalSTUNMode != "manual" || len(cfg.ExternalSTUNProviders) != 0 {
		return errors.New("pornaul-lab requires a manually requested isolated observer and rejects external providers")
	}
	if os.Getenv("PRNL_LAB_INNER") != "1" {
		return errors.New("laboratory STUN requires the isolated namespace harness")
	}
	parent, err := strconv.ParseUint(os.Getenv("PRNL_LAB_PARENT_NETNS_INO"), 10, 64)
	if err != nil || parent == 0 {
		return errors.New("laboratory STUN requires a valid parent network-namespace marker")
	}
	current, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		return errors.New("cannot verify the laboratory network namespace")
	}
	stat, ok := current.Sys().(*syscall.Stat_t)
	if !ok || uint64(stat.Ino) == parent {
		return errors.New("laboratory STUN is blocked outside a distinct isolated network namespace")
	}
	return nil
}

func labBuildHelpText() string {
	return "\nPornaul laboratory build only:\n  -lab-local-stun-provider <8.8.8.x:3478>  isolated IX observer; explicit manual request only\n"
}
