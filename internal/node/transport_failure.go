package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"syscall"

	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/sec"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
	multistream "github.com/multiformats/go-multistream"
	quic "github.com/quic-go/quic-go"
)

// TransportFailureCategory classifies only error types and causes that remain
// available through the supported libp2p and Go APIs. It deliberately returns
// "unknown" when an upstream transport has converted a typed cause to text.
func TransportFailureCategory(err error) string {
	if err == nil {
		return "unknown"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "dial-timeout"
	}
	var mismatch *sec.ErrPeerIDMismatch
	if errors.As(err, &mismatch) {
		return "peer-id-mismatch"
	}
	var certificateError x509.CertificateInvalidError
	if errors.As(err, &certificateError) {
		if certificateError.Reason == x509.Expired {
			return "certificate-validity-failure"
		}
		return "certificate-validation-failure"
	}
	var alert tls.AlertError
	if errors.As(err, &alert) {
		// The stock TLS error type does not establish whether the alert was
		// received or generated locally, so do not label it as remote.
		return "tls-alert"
	}
	var quicHandshakeTimeout *quic.HandshakeTimeoutError
	if errors.As(err, &quicHandshakeTimeout) {
		return "quic-handshake-failure"
	}
	var quicTransportError *quic.TransportError
	if errors.As(err, &quicTransportError) {
		if quicTransportError.Remote && quicTransportError.ErrorCode >= 0x100 && quicTransportError.ErrorCode <= 0x1ff {
			return "remote-tls-alert"
		}
		return "quic-transport-failure"
	}
	if errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
		return "network-unreachable"
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "dial-timeout"
	}
	var unsupported multistream.ErrNotSupported[protocol.ID]
	if errors.As(err, &unsupported) {
		if len(unsupported.Protos) > 0 && onlySecurityProtocols(unsupported.Protos) {
			return "unsupported-security-protocol"
		}
		return "transport-negotiation-failure"
	}
	return "unknown"
}

func onlySecurityProtocols(protocols []protocol.ID) bool {
	for _, id := range protocols {
		if id != noise.ID && id != libp2ptls.ID {
			return false
		}
	}
	return true
}
