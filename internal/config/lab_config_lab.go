//go:build pornaul_lab

package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"strconv"
)

func registerLabConfigFlags(flags *flag.FlagSet, values *labConfigFlags) {
	flags.StringVar(&values.localSTUNProvider, "lab-local-stun-provider", "",
		"pornaul-lab only: isolated IX observer IPv4:3478; requires a manual one-shot request")
}

func applyLabConfigFlags(cfg *Config, values labConfigFlags) error {
	if values.localSTUNProvider == "" {
		if cfg.ExternalSTUNMode != "disabled" || len(cfg.ExternalSTUNProviders) != 0 || cfg.ExternalSTUNOnlyProvider != "" {
			return errors.New("pornaul-lab blocks external STUN; configure an isolated local observer")
		}
		return nil
	}
	if cfg.ExternalSTUNMode != "manual" {
		return errors.New("laboratory STUN requires -external-stun-mode manual")
	}
	if len(cfg.ExternalSTUNProviders) != 0 || cfg.ExternalSTUNAllowRussian || cfg.ExternalSTUNDenyRussian || cfg.ExternalSTUNOnlyProvider != "" {
		return errors.New("pornaul-lab accepts only its isolated local STUN observer")
	}
	host, portText, err := net.SplitHostPort(values.localSTUNProvider)
	port, portErr := strconv.Atoi(portText)
	address, addressErr := netip.ParseAddr(host)
	if err != nil || portErr != nil || addressErr != nil || !address.Is4() || !netip.MustParsePrefix("8.8.8.0/24").Contains(address) || port != 3478 {
		return fmt.Errorf("laboratory STUN provider must be an IPv4 endpoint inside 8.8.8.0/24 on UDP 3478")
	}
	cfg.LabSTUNProvider = net.JoinHostPort(address.String(), strconv.Itoa(port))
	return nil
}
