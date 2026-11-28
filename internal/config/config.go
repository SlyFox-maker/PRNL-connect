// Package config parses command-line configuration for the Pornaul node.
package config

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strings"
)

// Config contains the settings needed to start one libp2p host.
type Config struct {
	ListenAddresses []string
	IdentityPath    string
	Bootstrap       bool
	BootstrapPeer   string
	Headless        bool
	Profile         string
}

// Parse reads command-line flags. Listen addresses are comma-separated libp2p multiaddresses.
func Parse(args []string) (Config, error) {
	flags := flag.NewFlagSet("pornaul", flag.ContinueOnError)
	flags.SetOutput(new(strings.Builder))
	listen := flags.String("listen", "/ip4/0.0.0.0/tcp/4001,/ip6/::/tcp/4001", "comma-separated libp2p listen multiaddresses")
	identity := flags.String("identity", "data/identity.key", "path to the node's private identity key")
	bootstrap := flags.Bool("bootstrap", false, "advertise the Bootstrap entry-point role")
	bootstrapPeer := flags.String("bootstrap-peer", "", "entry peer multiaddress ending in /p2p/<peer-id>")
	headless := flags.Bool("headless", false, "run without the interactive terminal dashboard")
	profile := flags.String("profile", "", "named local node profile (separate identity and settings)")
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	addresses := strings.Split(*listen, ",")
	for i := range addresses {
		addresses[i] = strings.TrimSpace(addresses[i])
		if addresses[i] == "" {
			return Config{}, errors.New("listen addresses must not contain empty entries")
		}
	}
	if strings.TrimSpace(*identity) == "" {
		return Config{}, errors.New("identity path must not be empty")
	}
	if *profile != "" {
		profileDir, err := ProfileDir(*profile)
		if err != nil {
			return Config{}, err
		}
		if *identity == "data/identity.key" {
			*identity = filepath.Join(profileDir, "identity.key")
		}
	}
	return Config{ListenAddresses: addresses, IdentityPath: *identity, Bootstrap: *bootstrap, BootstrapPeer: strings.TrimSpace(*bootstrapPeer), Headless: *headless, Profile: *profile}, nil
}
