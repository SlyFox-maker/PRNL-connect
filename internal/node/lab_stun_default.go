//go:build !pornaul_lab

package node

import "errors"

func validateRuntimeSTUNConfig(provider string, _ ExternalSTUNPolicy) (string, error) {
	if provider != "" {
		return "", errors.New("laboratory STUN is unavailable in the standard Pornaul build")
	}
	return "", nil
}

func runtimeExternalSTUNProviders(_ string, policy ExternalSTUNPolicy, manual bool) []externalSTUNProvider {
	if manual {
		return externalSTUNProviders(policy)
	}
	return externalSTUNAutomaticProviders(policy)
}
