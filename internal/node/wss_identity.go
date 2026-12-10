package node

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"errors"
	"math/big"
	"strings"
	"sync"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	wssPeerSNISuffix       = ".p2p.invalid"
	wssCertificateLife     = 30 * 24 * time.Hour
	wssCertificateRenew    = 24 * time.Hour
	wssCertificateBackdate = 48 * time.Hour
)

type wssCertificateManager struct {
	identity   libcrypto.PrivKey
	peerID     peer.ID
	serverName string
	now        func() time.Time

	mu           sync.Mutex
	certificate  *tls.Certificate
	serverConfig *tls.Config
	createdAt    time.Time
	ticketKey    [32]byte
}

func wssPeerSNI(id peer.ID) string {
	// Use the canonical printable Peer ID so portable harnesses can derive the
	// same opaque SNI without implementing libp2p's binary multihash encoding.
	hash := sha256.Sum256([]byte(id.String()))
	label := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:]))
	return "p" + label + wssPeerSNISuffix
}

func isAutomaticWSSPeerSNI(serverName string) bool {
	if !strings.HasSuffix(serverName, wssPeerSNISuffix) {
		return false
	}
	label := strings.TrimSuffix(serverName, wssPeerSNISuffix)
	if len(label) != 53 || label[0] != 'p' {
		return false
	}
	_, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(label[1:]))
	return err == nil
}

func newWSSCertificateManager(identity libcrypto.PrivKey, id peer.ID, serverName string, now func() time.Time) (*wssCertificateManager, error) {
	if identity == nil || id == "" || !isAutomaticWSSPeerSNI(serverName) || serverName != wssPeerSNI(id) {
		return nil, errors.New("invalid automatic WSS identity configuration")
	}
	actualID, err := peer.IDFromPrivateKey(identity)
	if err != nil || actualID != id {
		return nil, errors.New("automatic WSS signer does not match the local Peer ID")
	}
	if now == nil {
		now = time.Now
	}
	m := &wssCertificateManager{identity: identity, peerID: id, serverName: serverName, now: now}
	m.mu.Lock()
	err = m.rotateLocked(now())
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (m *wssCertificateManager) serverTLSConfig() *tls.Config {
	config := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: m.getCertificate,
	}
	m.serverConfig = config
	config.GetConfigForClient = m.configForClient
	return config
}

func (m *wssCertificateManager) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello == nil || hello.ServerName != m.serverName {
		return nil, errors.New("WSS SNI does not match the listener Peer ID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.rotateIfNeededLocked(m.now()); err != nil {
		return nil, errors.New("could not rotate automatic WSS certificate")
	}
	return m.certificate, nil
}

func (m *wssCertificateManager) configForClient(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	if hello == nil || hello.ServerName != m.serverName {
		return nil, errors.New("WSS SNI does not match the listener Peer ID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.rotateIfNeededLocked(m.now()); err != nil {
		return nil, errors.New("could not rotate automatic WSS certificate")
	}
	if m.serverConfig == nil {
		return nil, errors.New("automatic WSS TLS configuration is unavailable")
	}
	config := m.serverConfig.Clone()
	config.GetConfigForClient = nil
	config.GetCertificate = nil
	config.Certificates = []tls.Certificate{*m.certificate}
	config.SetSessionTicketKeys([][32]byte{m.ticketKey})
	return config, nil
}

func (m *wssCertificateManager) rotateIfNeededLocked(now time.Time) error {
	if m.certificate == nil || now.Before(m.certificate.Leaf.NotBefore) || !now.Before(m.certificate.Leaf.NotAfter) || now.Sub(m.createdAt) >= wssCertificateRenew {
		return m.rotateLocked(now)
	}
	return nil
}

func (m *wssCertificateManager) rotateLocked(now time.Time) error {
	certificate, ticketKey, err := generateAutomaticWSSCertificate(m.identity, m.serverName, now)
	if err != nil {
		return err
	}
	m.certificate = certificate
	m.createdAt = now
	m.ticketKey = ticketKey
	return nil
}

func generateAutomaticWSSCertificate(identity libcrypto.PrivKey, serverName string, now time.Time) (*tls.Certificate, [32]byte, error) {
	if identity == nil || !isAutomaticWSSPeerSNI(serverName) {
		return nil, [32]byte{}, errors.New("invalid automatic WSS certificate identity")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, [32]byte{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, [32]byte{}, err
	}
	extension, err := libp2ptls.GenerateSignedExtension(identity, key.Public())
	if err != nil {
		return nil, [32]byte{}, err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: serverName},
		DNSNames:              []string{serverName},
		NotBefore:             now.Add(-wssCertificateBackdate),
		NotAfter:              now.Add(wssCertificateLife - wssCertificateBackdate),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		ExtraExtensions:       []pkix.Extension{extension},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, [32]byte{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, [32]byte{}, err
	}
	var ticketKey [32]byte
	if _, err := rand.Read(ticketKey[:]); err != nil {
		return nil, [32]byte{}, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, ticketKey, nil
}

func newWSSClientTLSConfig(roots *x509.CertPool) (*tls.Config, error) {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // Every handshake is verified by the strict peer-ID or WebPKI verifier below.
		ClientSessionCache: tls.NewLRUClientSessionCache(32),
		VerifyConnection: func(state tls.ConnectionState) error {
			if isAutomaticWSSPeerSNI(state.ServerName) {
				return verifyPeerIDBoundWSS(state.PeerCertificates, state.ServerName, time.Now())
			}
			return verifyWSSWebPKI(state.PeerCertificates, state.ServerName, roots, time.Now())
		},
	}, nil
}

func verifyPeerIDBoundWSS(chain []*x509.Certificate, serverName string, now time.Time) error {
	if !isAutomaticWSSPeerSNI(serverName) || len(chain) != 1 {
		return errors.New("automatic WSS certificate is missing its expected Peer ID binding")
	}
	leaf := chain[0]
	if err := validateWSSCertificateTime(leaf, now); err != nil {
		return err
	}
	if err := leaf.VerifyHostname(serverName); err != nil {
		return errors.New("automatic WSS certificate does not match its identity SNI")
	}
	publicKey, err := libp2ptls.PubKeyFromCertChain(chain)
	if err != nil {
		return errors.New("automatic WSS certificate has an invalid libp2p identity signature")
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil || wssPeerSNI(id) != serverName {
		return errors.New("automatic WSS certificate does not match the expected Peer ID")
	}
	return nil
}

func validateWSSCertificateTime(certificate *x509.Certificate, now time.Time) error {
	if certificate == nil || now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
		return errors.New("WSS certificate is outside its validity period")
	}
	if certificate.NotAfter.Sub(certificate.NotBefore) > wssCertificateLife+time.Minute {
		return errors.New("WSS certificate validity exceeds the supported rotation lifetime")
	}
	return nil
}

func verifyWSSWebPKI(chain []*x509.Certificate, serverName string, roots *x509.CertPool, now time.Time) error {
	if len(chain) == 0 || serverName == "" || isAutomaticWSSPeerSNI(serverName) {
		return errors.New("WebPKI WSS certificate is missing a valid hostname")
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates, DNSName: serverName,
		CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return errors.New("WSS certificate failed WebPKI chain or hostname validation")
	}
	return nil
}

func wssAddressMatchesExpectedPeer(address ma.Multiaddr, expected peer.ID) bool {
	if address == nil || expected == "" {
		return false
	}
	serverName, err := address.ValueForProtocol(ma.P_SNI)
	if err != nil || !isAutomaticWSSPeerSNI(serverName) {
		return true
	}
	endpointPeer := wssTransportEndpointPeer(address)
	if endpointPeer == "" {
		// libp2p strips the final /p2p component before calling the gater on a
		// direct address. In that case its dial target is the WSS endpoint.
		endpointPeer = expected
	}
	return serverName == wssPeerSNI(endpointPeer)
}

func wssTransportEndpointPeer(address ma.Multiaddr) peer.ID {
	websocketSeen := false
	for _, component := range ma.Split(address) {
		protocol := component.Protocol()
		if protocol.Code == ma.P_WS || protocol.Code == ma.P_WSS {
			websocketSeen = true
			continue
		}
		if !websocketSeen || protocol.Code != ma.P_P2P {
			continue
		}
		id, err := peer.Decode(component.Value())
		if err != nil {
			return ""
		}
		return id
	}
	return ""
}
