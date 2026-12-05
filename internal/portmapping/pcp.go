package portmapping

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pcpVersion        = 2
	pcpOpcodeAnnounce = 0
	pcpOpcodeMap      = 1
	pcpResponseBit    = 0x80
	pcpPort           = 5351
	pcpHeaderSize     = 24
	pcpMapDataSize    = 36
	pcpMaxMessageSize = 1100
)

var ErrPCPUnavailable = errors.New("PCP gateway unavailable")

type pcpResultError struct {
	code       byte
	retryAfter time.Duration
}

type pcpLegacyNATPMPError struct{ code uint16 }

func (e *pcpLegacyNATPMPError) Error() string {
	if e.code == 1 {
		return "gateway returned a NAT-PMP v0 unsupported-version response to PCP v2"
	}
	return "gateway returned a NAT-PMP v0 response to PCP v2"
}

func (e *pcpResultError) Error() string {
	return "PCP gateway rejected the request: " + pcpResultName(e.code)
}

func pcpResultName(code byte) string {
	switch code {
	case 1:
		return "unsupported version"
	case 2:
		return "not authorized"
	case 3:
		return "malformed request"
	case 4:
		return "unsupported opcode"
	case 5:
		return "unsupported option"
	case 6:
		return "malformed option"
	case 7:
		return "network failure"
	case 8:
		return "no mapping resources"
	case 9:
		return "unsupported transport protocol"
	case 10:
		return "user quota exceeded"
	case 11:
		return "cannot provide external address"
	case 12:
		return "address mismatch"
	case 13:
		return "peer filter limit exceeded"
	case 14:
		return "unsupported transport"
	default:
		return "gateway error"
	}
}

type pcpExchangeFunc func(context.Context, []byte) ([]byte, error)

type pcpMapping struct {
	nonce        [12]byte
	externalIP   netip.Addr
	externalPort uint16
}

// pcpGateway implements only PCP v2 ANNOUNCE and MAP for PRNL's active IPv4
// TCP and UDP listeners. It deliberately has no THIRD_PARTY or FILTER support.
type pcpGateway struct {
	internalIP netip.Addr
	exchange   pcpExchangeFunc
	mu         sync.Mutex
	mappings   map[string]pcpMapping
	retryAfter map[string]time.Time
	retryError map[string]error
}

func newPCPGateway(ctx context.Context, gatewayIP, internalIP netip.Addr) (*pcpGateway, error) {
	gatewayIP = gatewayIP.Unmap()
	internalIP = internalIP.Unmap()
	if !gatewayIP.Is4() || !usableInternalIP(internalIP) || !internalIP.Is4() {
		return nil, ErrPCPUnavailable
	}
	g := &pcpGateway{
		internalIP: internalIP,
		mappings:   make(map[string]pcpMapping),
		retryAfter: make(map[string]time.Time),
	}
	g.exchange = func(ctx context.Context, request []byte) ([]byte, error) {
		return pcpUDPExchange(ctx, gatewayIP, internalIP, request)
	}
	request := buildPCPCommonRequest(pcpOpcodeAnnounce, 0, internalIP)
	response, err := g.exchange(ctx, request)
	if err != nil {
		return nil, err
	}
	if err := validatePCPResponse(response, pcpOpcodeAnnounce); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *pcpGateway) Protocol() Protocol          { return ProtocolPCP }
func (g *pcpGateway) InternalAddress() netip.Addr { return g.internalIP }

func (g *pcpGateway) Map(ctx context.Context, listener Listener, lifetime time.Duration) (Lease, error) {
	protocolNumber, err := pcpProtocolNumber(listener.Protocol)
	if err != nil || listener.InternalPort == 0 || listener.InternalIP.Unmap() != g.internalIP {
		return Lease{}, ErrMappingRejected
	}
	seconds := uint32(lifetime / time.Second)
	if seconds == 0 || time.Duration(seconds)*time.Second > DefaultLease {
		return Lease{}, ErrInvalidLease
	}
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.mappings == nil {
		g.mappings = make(map[string]pcpMapping)
	}
	if g.retryAfter == nil {
		g.retryAfter = make(map[string]time.Time)
	}
	if g.retryError == nil {
		g.retryError = make(map[string]error)
	}
	key := listener.key()
	if retryAt := g.retryAfter[key]; time.Now().Before(retryAt) {
		if retryErr := g.retryError[key]; retryErr != nil {
			return Lease{}, retryErr
		}
		return Lease{}, ErrPCPRetrySuppressed
	}
	state, exists := g.mappings[key]
	if !exists {
		if len(g.mappings) >= maxMappings {
			return Lease{}, ErrMappingRejected
		}
		if _, err := rand.Read(state.nonce[:]); err != nil {
			return Lease{}, ErrMappingRejected
		}
	}
	request := buildPCPMapRequest(g.internalIP, seconds, state.nonce, protocolNumber, listener.InternalPort, state.externalIP, state.externalPort)
	response, err := g.exchange(ctx, request)
	if err != nil {
		// Keep the nonce across a retry. The gateway may have applied a request
		// whose response was lost, and PCP requires the same nonce to renew it.
		g.mappings[key] = state
		g.bestEffortDeleteLocked(listener, protocolNumber, state.nonce)
		return Lease{}, err
	}
	result, err := parsePCPMapResponse(response, state.nonce, protocolNumber, listener.InternalPort)
	if err != nil {
		g.mappings[key] = state
		var pcpError *pcpResultError
		if errors.As(err, &pcpError) {
			if pcpError.retryAfter > 0 {
				g.retryAfter[key] = time.Now().Add(pcpError.retryAfter)
				g.retryError[key] = pcpError
			}
		} else {
			g.bestEffortDeleteLocked(listener, protocolNumber, state.nonce)
		}
		return Lease{}, err
	}
	if result.lifetime == 0 || time.Duration(result.lifetime)*time.Second > DefaultLease || result.externalPort == 0 || !result.externalIP.Is4() {
		// A server must not leave a lease longer than PRNL's policy behind.
		if result.lifetime > 0 {
			if err := g.deleteLocked(context.Background(), listener, protocolNumber, state.nonce); err != nil {
				g.mappings[key] = state
				return Lease{}, ErrInvalidLease
			}
		}
		delete(g.mappings, key)
		delete(g.retryAfter, key)
		delete(g.retryError, key)
		return Lease{}, ErrInvalidLease
	}
	state.externalIP = result.externalIP
	state.externalPort = result.externalPort
	g.mappings[key] = state
	delete(g.retryAfter, key)
	delete(g.retryError, key)
	return Lease{
		Protocol:     ProtocolPCP,
		Listener:     listener,
		ExternalIP:   result.externalIP,
		ExternalPort: result.externalPort,
		Lifetime:     time.Duration(result.lifetime) * time.Second,
	}, nil
}

func (g *pcpGateway) Remove(ctx context.Context, lease Lease) error {
	protocolNumber, err := pcpProtocolNumber(lease.Listener.Protocol)
	if err != nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.mappings[lease.Listener.key()]
	if !ok {
		return nil
	}
	if err := g.deleteLocked(ctx, lease.Listener, protocolNumber, state.nonce); err != nil {
		var pcpError *pcpResultError
		if errors.As(err, &pcpError) && pcpError.retryAfter > 0 {
			g.retryAfter[lease.Listener.key()] = time.Now().Add(pcpError.retryAfter)
			g.retryError[lease.Listener.key()] = pcpError
		}
		return err
	}
	delete(g.mappings, lease.Listener.key())
	delete(g.retryAfter, lease.Listener.key())
	delete(g.retryError, lease.Listener.key())
	return nil
}

func (g *pcpGateway) bestEffortDeleteLocked(listener Listener, protocolNumber byte, nonce [12]byte) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	if err := g.deleteLocked(cleanupCtx, listener, protocolNumber, nonce); err == nil {
		delete(g.mappings, listener.key())
	}
}

func (g *pcpGateway) deleteLocked(ctx context.Context, listener Listener, protocolNumber byte, nonce [12]byte) error {
	request := buildPCPMapRequest(g.internalIP, 0, nonce, protocolNumber, listener.InternalPort, netip.Addr{}, 0)
	response, err := g.exchange(ctx, request)
	if err != nil {
		return err
	}
	result, err := parsePCPMapResponse(response, nonce, protocolNumber, listener.InternalPort)
	if err != nil {
		return err
	}
	if result.lifetime != 0 {
		return ErrInvalidLease
	}
	return nil
}

type pcpMapResult struct {
	lifetime     uint32
	externalIP   netip.Addr
	externalPort uint16
}

func buildPCPCommonRequest(opcode byte, lifetime uint32, clientIP netip.Addr) []byte {
	packet := make([]byte, pcpHeaderSize)
	packet[0] = pcpVersion
	packet[1] = opcode
	binary.BigEndian.PutUint32(packet[4:8], lifetime)
	copy(packet[8:24], pcpIPv4MappedAddress(clientIP))
	return packet
}

func buildPCPMapRequest(clientIP netip.Addr, lifetime uint32, nonce [12]byte, protocol byte, internalPort uint16, externalIP netip.Addr, externalPort uint16) []byte {
	packet := make([]byte, pcpHeaderSize+pcpMapDataSize)
	copy(packet, buildPCPCommonRequest(pcpOpcodeMap, lifetime, clientIP))
	copy(packet[24:36], nonce[:])
	packet[36] = protocol
	binary.BigEndian.PutUint16(packet[40:42], internalPort)
	binary.BigEndian.PutUint16(packet[42:44], externalPort)
	// PCP requires the address-family-specific IPv4 unspecified value for a
	// mapping with no external-address preference (not the IPv6 :: value).
	copy(packet[44:60], pcpIPv4MappedAddress(netip.IPv4Unspecified()))
	if externalIP.IsValid() && externalIP.Unmap().Is4() {
		copy(packet[44:60], pcpIPv4MappedAddress(externalIP))
	}
	return packet
}

func pcpIPv4MappedAddress(address netip.Addr) []byte {
	address = address.Unmap()
	result := make([]byte, 16)
	if address.Is4() {
		result[10], result[11] = 0xff, 0xff
		v4 := address.As4()
		copy(result[12:], v4[:])
	}
	return result
}

func pcpProtocolNumber(protocol string) (byte, error) {
	switch strings.ToLower(protocol) {
	case "tcp":
		return 6, nil
	case "udp":
		return 17, nil
	default:
		return 0, ErrMappingRejected
	}
}

func validatePCPResponse(response []byte, opcode byte) error {
	if len(response) == 8 && response[0] == 0 && response[1] == pcpResponseBit|opcode {
		return &pcpLegacyNATPMPError{code: binary.BigEndian.Uint16(response[2:4])}
	}
	if len(response) < pcpHeaderSize || len(response) > pcpMaxMessageSize || response[0] != pcpVersion || response[1] != pcpResponseBit|opcode {
		return ErrMappingRejected
	}
	if err := validatePCPOptions(response[pcpHeaderSize:]); err != nil {
		return err
	}
	if response[3] != 0 {
		return &pcpResultError{code: response[3], retryAfter: time.Duration(binary.BigEndian.Uint32(response[4:8])) * time.Second}
	}
	return nil
}

func parsePCPMapResponse(response []byte, nonce [12]byte, protocol byte, internalPort uint16) (pcpMapResult, error) {
	if len(response) < pcpHeaderSize || len(response) > pcpMaxMessageSize || response[0] != pcpVersion || response[1] != pcpResponseBit|pcpOpcodeMap {
		return pcpMapResult{}, ErrMappingRejected
	}
	if response[3] != 0 {
		return pcpMapResult{}, &pcpResultError{code: response[3], retryAfter: time.Duration(binary.BigEndian.Uint32(response[4:8])) * time.Second}
	}
	if len(response) < pcpHeaderSize+pcpMapDataSize {
		return pcpMapResult{}, ErrMappingRejected
	}
	if err := validatePCPOptions(response[pcpHeaderSize+pcpMapDataSize:]); err != nil {
		return pcpMapResult{}, err
	}
	data := response[pcpHeaderSize : pcpHeaderSize+pcpMapDataSize]
	if string(data[:12]) != string(nonce[:]) || data[12] != protocol || binary.BigEndian.Uint16(data[16:18]) != internalPort {
		return pcpMapResult{}, ErrMappingRejected
	}
	var addressBytes [16]byte
	copy(addressBytes[:], data[20:36])
	address := netip.AddrFrom16(addressBytes)
	if address.Is4In6() {
		address = address.Unmap()
	}
	return pcpMapResult{
		lifetime:     binary.BigEndian.Uint32(response[4:8]),
		externalIP:   address,
		externalPort: binary.BigEndian.Uint16(data[18:20]),
	}, nil
}

func validatePCPOptions(options []byte) error {
	for len(options) > 0 {
		if len(options) < 4 {
			return ErrMappingRejected
		}
		length := int(binary.BigEndian.Uint16(options[2:4]))
		paddedLength := (length + 3) &^ 3
		if paddedLength > len(options)-4 {
			return ErrMappingRejected
		}
		options = options[4+paddedLength:]
	}
	return nil
}

func pcpUDPExchange(ctx context.Context, gatewayIP, sourceIP netip.Addr, request []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gatewayIP, sourceIP = gatewayIP.Unmap(), sourceIP.Unmap()
	if !gatewayIP.Is4() || !sourceIP.Is4() || len(request) < pcpHeaderSize || !equalBytes(request[8:24], pcpIPv4MappedAddress(sourceIP)) {
		return nil, ErrMappingRejected
	}
	dialer := net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IP(sourceIP.AsSlice())}}
	connection, err := dialer.DialContext(ctx, "udp4", net.JoinHostPort(gatewayIP.String(), strconv.Itoa(pcpPort)))
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	local, ok := connection.LocalAddr().(*net.UDPAddr)
	if !ok || !local.IP.Equal(net.IP(sourceIP.AsSlice())) {
		return nil, ErrMappingRejected
	}
	deadline := time.Now().Add(1200 * time.Millisecond)
	if ctxDeadline, hasDeadline := ctx.Deadline(); hasDeadline && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := connection.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = connection.SetDeadline(time.Now()) })
	defer stopCancel()
	if _, err := connection.Write(request); err != nil {
		return nil, err
	}
	response := make([]byte, pcpMaxMessageSize+1)
	n, err := connection.Read(response)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if n > pcpMaxMessageSize {
		return nil, ErrMappingRejected
	}
	return response[:n], nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func pcpProbeReason(err error) string {
	if err == nil {
		return "PCP ANNOUNCE succeeded"
	}
	var result *pcpResultError
	if errors.As(err, &result) {
		return result.Error()
	}
	var natpmpResponse *pcpLegacyNATPMPError
	if errors.As(err, &natpmpResponse) {
		return natpmpResponse.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "PCP ANNOUNCE timed out or was cancelled"
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return "PCP ANNOUNCE timed out"
	}
	if errors.Is(err, ErrMappingRejected) {
		return "invalid PCP ANNOUNCE response"
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) {
		return "PCP ANNOUNCE failed: " + describeDiscoveryFailure(err)
	}
	return "no PCP ANNOUNCE response"
}
