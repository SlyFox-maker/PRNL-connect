package config

import (
	"errors"
	"strings"

	ma "github.com/multiformats/go-multiaddr"
)

func validateWSSListenerConfig(listenAddresses []string, certificatePath, keyPath string) error {
	if (certificatePath == "") != (keyPath == "") {
		return errors.New("both -wss-tls-cert and -wss-tls-key are required")
	}
	secure, plaintext := false, false
	for _, raw := range listenAddresses {
		address, err := ma.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		_, wsErr := address.ValueForProtocol(ma.P_WS)
		_, wssErr := address.ValueForProtocol(ma.P_WSS)
		if wsErr != nil && wssErr != nil {
			continue
		}
		_, tlsErr := address.ValueForProtocol(ma.P_TLS)
		if wssErr == nil || wsErr == nil && tlsErr == nil {
			secure = true
			name, sniErr := address.ValueForProtocol(ma.P_SNI)
			if sniErr != nil || strings.TrimSpace(name) == "" {
				return errors.New("secure WebSocket listen addresses require /tls/sni/<hostname>/ws")
			}
		} else {
			plaintext = true
		}
	}
	if secure && certificatePath == "" {
		return errors.New("secure WebSocket listeners require -wss-tls-cert and -wss-tls-key")
	}
	if certificatePath != "" && !secure {
		return errors.New("WSS certificate files require a secure WebSocket listen address")
	}
	if secure && plaintext {
		return errors.New("WSS certificate configuration cannot include a plaintext WebSocket listener")
	}
	return nil
}
