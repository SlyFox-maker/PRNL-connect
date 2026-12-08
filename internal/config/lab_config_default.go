//go:build !pornaul_lab

package config

import (
	"errors"
	"flag"
)

func registerLabConfigFlags(_ *flag.FlagSet, _ *labConfigFlags) {}

func applyLabConfigFlags(cfg *Config, flags labConfigFlags) error {
	if flags.localSTUNProvider != "" || cfg.LabSTUNProvider != "" {
		return errors.New("laboratory options are unavailable in the standard Pornaul build")
	}
	return nil
}
