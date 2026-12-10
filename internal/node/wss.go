package node

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	libp2pquic "github.com/libp2p/go-libp2p/p2p/transport/quic"
	libp2ptcp "github.com/libp2p/go-libp2p/p2p/transport/tcp"
	libp2pwebrtc "github.com/libp2p/go-libp2p/p2p/transport/webrtc"
	libp2pwebsocket "github.com/libp2p/go-libp2p/p2p/transport/websocket"
	libp2pwebtransport "github.com/libp2p/go-libp2p/p2p/transport/webtransport"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	maxWSSCertificateBytes = 1 << 20
	maxWSSKeyBytes         = 256 << 10
)

func isSecureWebsocketAddress(address ma.Multiaddr) bool {
	if address == nil {
		return false
	}
	if _, err := address.ValueForProtocol(ma.P_WSS); err == nil {
		return true
	}
	_, wsErr := address.ValueForProtocol(ma.P_WS)
	_, tlsErr := address.ValueForProtocol(ma.P_TLS)
	return wsErr == nil && tlsErr == nil
}

func wssListenerNames(addresses []ma.Multiaddr) ([]string, bool, bool, error) {
	var names []string
	secure, plaintext := false, false
	for _, address := range addresses {
		_, wsErr := address.ValueForProtocol(ma.P_WS)
		_, wssErr := address.ValueForProtocol(ma.P_WSS)
		if wsErr != nil && wssErr != nil {
			continue
		}
		if !isSecureWebsocketAddress(address) {
			plaintext = true
			continue
		}
		secure = true
		name, err := address.ValueForProtocol(ma.P_SNI)
		if err != nil || strings.TrimSpace(name) == "" {
			return nil, false, false, errors.New("secure WebSocket listen addresses require an explicit TLS SNI hostname")
		}
		names = append(names, name)
	}
	return names, secure, plaintext, nil
}

func wssTransportOptions(addresses []ma.Multiaddr, certificatePath, keyPath string) ([]libp2p.Option, error) {
	names, hasSecureWSS, hasPlainWS, err := wssListenerNames(addresses)
	if err != nil {
		return nil, err
	}
	if (certificatePath == "") != (keyPath == "") {
		return nil, errors.New("both WSS certificate and private key files are required")
	}
	if !hasSecureWSS && certificatePath == "" {
		return nil, nil
	}
	if !hasSecureWSS {
		return nil, errors.New("WSS certificate files require at least one secure WebSocket listen address")
	}
	if certificatePath == "" {
		return nil, errors.New("secure WebSocket listeners require WSS certificate and private key files")
	}
	if hasPlainWS {
		return nil, errors.New("WSS certificate configuration cannot include a plaintext WebSocket listener")
	}
	certificate, err := loadWSSCertificate(certificatePath, keyPath, names)
	if err != nil {
		return nil, err
	}
	serverTLS := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}
	return []libp2p.Option{
		// Supplying a transport constructor suppresses libp2p's default transport
		// set. Re-register the pinned defaults and replace only its WebSocket
		// constructor so QUIC, TCP, WebTransport, and WebRTC remain available.
		libp2p.NoTransports,
		libp2p.Transport(libp2ptcp.NewTCPTransport),
		libp2p.Transport(libp2pquic.NewTransport),
		libp2p.Transport(libp2pwebsocket.New, libp2pwebsocket.WithTLSConfig(serverTLS)),
		libp2p.Transport(libp2pwebtransport.New),
		libp2p.Transport(libp2pwebrtc.New),
	}, nil
}

func loadWSSCertificate(certificatePath, keyPath string, names []string) (tls.Certificate, error) {
	certificateInfo, err := os.Stat(certificatePath)
	if err != nil || !certificateInfo.Mode().IsRegular() || certificateInfo.Size() <= 0 || certificateInfo.Size() > maxWSSCertificateBytes {
		return tls.Certificate{}, errors.New("WSS certificate file is unavailable or outside supported size limits")
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil || !keyInfo.Mode().IsRegular() || keyInfo.Size() <= 0 || keyInfo.Size() > maxWSSKeyBytes {
		return tls.Certificate{}, errors.New("WSS private key file is unavailable or outside supported size limits")
	}
	if runtime.GOOS != "windows" && keyInfo.Mode().Perm()&0o077 != 0 {
		return tls.Certificate{}, errors.New("WSS private key must not be group- or world-accessible")
	}
	pair, err := tls.LoadX509KeyPair(certificatePath, keyPath)
	if err != nil {
		return tls.Certificate{}, errors.New("WSS certificate and private key do not form a valid key pair")
	}
	if len(pair.Certificate) == 0 {
		return tls.Certificate{}, errors.New("WSS certificate chain is empty")
	}
	leaf := pair.Leaf
	if leaf == nil {
		leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return tls.Certificate{}, errors.New("WSS leaf certificate is invalid")
		}
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return tls.Certificate{}, errors.New("WSS leaf certificate is not currently valid")
	}
	for _, name := range names {
		if err := leaf.VerifyHostname(name); err != nil {
			return tls.Certificate{}, errors.New("WSS leaf certificate does not cover a configured SNI hostname")
		}
	}
	pair.Leaf = leaf
	return pair, nil
}
