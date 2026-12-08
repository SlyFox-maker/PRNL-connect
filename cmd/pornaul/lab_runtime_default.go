//go:build !pornaul_lab

package main

import (
	"errors"

	"github.com/pornaul/pornaul/internal/config"
)

func validateBuildRuntime(cfg config.Config) error {
	if cfg.LabSTUNProvider != "" {
		return errors.New("laboratory options are unavailable in the standard Pornaul build")
	}
	return nil
}

func labBuildHelpText() string { return "" }
