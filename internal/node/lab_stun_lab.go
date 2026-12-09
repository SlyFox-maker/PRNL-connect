//go:build pornaul_lab && linux

package node

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
)

func validateRuntimeSTUNConfig(provider string, policy ExternalSTUNPolicy) (string, error) {
	if provider == "" {
		if policy.Mode != "disabled" || len(policy.CustomServers) != 0 || policy.AllowRussian || policy.DenyRussian || policy.ProviderOnly != "" {
			return "", errors.New("pornaul-lab blocks catalog and custom External STUN providers")
		}
		return "", nil
	}
	if policy.Mode != "manual" || len(policy.CustomServers) != 0 || policy.AllowRussian || policy.DenyRussian || policy.ProviderOnly != "" {
		return "", errors.New("pornaul-lab permits only an explicit manual request to its isolated observer")
	}
	host, portText, err := net.SplitHostPort(provider)
	port, portErr := strconv.Atoi(portText)
	address, addressErr := netip.ParseAddr(host)
	if err != nil || portErr != nil || addressErr != nil || !address.Is4() || !netip.MustParsePrefix("8.8.8.0/24").Contains(address) || port != 3478 {
		return "", errors.New("pornaul-lab observer must be an IPv4 endpoint inside 8.8.8.0/24 on UDP 3478")
	}
	return net.JoinHostPort(address.String(), strconv.Itoa(port)), nil
}

func runtimeExternalSTUNProviders(provider string, policy ExternalSTUNPolicy, manual bool) []externalSTUNProvider {
	if provider == "" || policy.Mode != "manual" || !manual || policy.ProviderOnly != "" {
		return nil
	}
	return []externalSTUNProvider{{address: provider, group: ExternalSTUNGroupOptional}}
}
