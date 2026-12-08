//go:build pornaul_lab && !linux

package main

import (
	"errors"

	"github.com/pornaul/pornaul/internal/config"
)

func validateBuildRuntime(config.Config) error {
	return errors.New("pornaul-lab requires the Linux isolated namespace backend")
}

func labBuildHelpText() string {
	return "\nPornaul laboratory build: Linux isolated namespace backend required; runtime unavailable on this platform.\n"
}
