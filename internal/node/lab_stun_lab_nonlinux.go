//go:build pornaul_lab && !linux

package node

import "errors"

func validateRuntimeSTUNConfig(provider string, policy ExternalSTUNPolicy) (string, error) {
	if provider != "" || policy.Mode != "disabled" || len(policy.CustomServers) != 0 || policy.AllowRussian || policy.DenyRussian {
		return "", errors.New("pornaul-lab STUN requires the Linux isolated namespace backend")
	}
	return "", nil
}

func runtimeExternalSTUNProviders(string, ExternalSTUNPolicy, bool) []externalSTUNProvider {
	return nil
}
