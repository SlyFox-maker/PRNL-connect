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
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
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
			return nil, false, false, errors.New("secure WebSocket listener is missing its normalized TLS identity name")
		}
		names = append(names, name)
	}
	return names, secure, plaintext, nil
}

// normalizeWSSListenerAddresses supplies a DNS-independent SNI for automatic
// Peer-ID-bound TLS. Explicit WebPKI certificate mode keeps the operator's SNI.
func normalizeWSSListenerAddresses(addresses []ma.Multiaddr, localID peer.ID, webPKI bool) ([]ma.Multiaddr, error) {
	if localID == "" {
		return nil, errors.New("local Peer ID is required for WSS listener identity")
	}
	normalized := make([]ma.Multiaddr, len(addresses))
	copy(normalized, addresses)
	for i, address := range addresses {
		if !isSecureWebsocketAddress(address) {
			continue
		}
		if webPKI {
			if name, err := address.ValueForProtocol(ma.P_SNI); err != nil || strings.TrimSpace(name) == "" {
				return nil, errors.New("WebPKI WSS listener requires /tls/sni/<hostname>/ws")
			}
			continue
		}
		base := websocketAddressBase(address)
		suffix, err := ma.NewMultiaddr("/tls/sni/" + wssPeerSNI(localID) + "/ws")
		if err != nil {
			return nil, errors.New("could not construct automatic WSS identity address")
		}
		normalized[i] = base.Encapsulate(suffix)
	}
	return normalized, nil
}

func websocketAddressBase(address ma.Multiaddr) ma.Multiaddr {
	var parts []ma.Multiaddrer
	for _, part := range ma.Split(address) {
		component := part
		protocol := component.Protocol()
		switch protocol.Code {
		case ma.P_TLS, ma.P_SNI, ma.P_WS, ma.P_WSS:
			return ma.Join(parts...)
		default:
			parts = append(parts, &component)
		}
	}
	return ma.Join(parts...)
}

func wssTransportOptions(addresses []ma.Multiaddr, identity crypto.PrivKey, certificatePath, keyPath string) ([]libp2p.Option, error) {
	names, hasSecureWSS, hasPlainWS, err := wssListenerNames(addresses)
	if err != nil {
		return nil, err
	}
	if (certificatePath == "") != (keyPath == "") {
		return nil, errors.New("both WSS certificate and private key files are required")
	}
	if certificatePath != "" && !hasSecureWSS {
		return nil, errors.New("WSS certificate files require at least one secure WebSocket listen address")
	}
	if hasSecureWSS && hasPlainWS {
		return nil, errors.New("secure and plaintext WebSocket listeners cannot be combined")
	}
	localID, err := peer.IDFromPrivateKey(identity)
	if err != nil {
		return nil, errors.New("could not derive WSS identity from local Peer ID")
	}
	var serverTLS *tls.Config
	if hasSecureWSS {
		if certificatePath != "" {
			certificate, err := loadWSSCertificate(certificatePath, keyPath, names)
			if err != nil {
				return nil, err
			}
			serverTLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}
		} else {
			for _, name := range names {
				if name != wssPeerSNI(localID) {
					return nil, errors.New("automatic WSS listener identity does not match the local Peer ID")
				}
			}
			manager, err := newWSSCertificateManager(identity, localID, names[0], time.Now)
			if err != nil {
				return nil, errors.New("could not create automatic Peer-ID-bound WSS certificate")
			}
			serverTLS = manager.serverTLSConfig()
		}
	}
	clientTLS, err := newWSSClientTLSConfig(nil)
	if err != nil {
		return nil, err
	}
	options := []libp2p.Option{
		// Supplying a transport constructor suppresses libp2p's default transport
		// set. Re-register the pinned defaults and replace only its WebSocket
		// constructor so automatic Peer-ID trust is available to WSS dials even
		// when this node is not itself listening on WSS.
		libp2p.NoTransports,
		libp2p.Transport(libp2ptcp.NewTCPTransport),
		libp2p.Transport(libp2pquic.NewTransport),
		libp2p.Transport(libp2pwebsocket.New,
			libp2pwebsocket.WithTLSClientConfig(clientTLS),
			libp2pwebsocket.WithTLSConfig(serverTLS)),
		libp2p.Transport(libp2pwebtransport.New),
		libp2p.Transport(libp2pwebrtc.New),
	}
	if hasSecureWSS || hasPlainWS {
		// The default TCP and WebSocket listeners intentionally share one TCP
		// port. Enable libp2p's protocol demultiplexer so both addresses remain
		// available instead of silently exposing only one of them.
		options = append(options, libp2p.ShareTCPListener())
	}
	return options, nil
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
