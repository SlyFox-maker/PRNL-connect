package portmapping

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/huin/goupnp"
	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/huin/goupnp/soap"
	natpmp "github.com/jackpal/go-nat-pmp"
	netroute "github.com/libp2p/go-netroute"
)

const upnpDescription = "PRNL Connect"

// DiscoverDefaultGateway detects the OS-selected default IPv4 gateway, then
// probes PCP, NAT-PMP, and UPnP concurrently under the caller's deadline. PCP
// capability detection uses only the non-state-changing ANNOUNCE opcode;
// mapping requests remain scoped to active PRNL listeners.
func DiscoverDefaultGateway(ctx context.Context) (Gateway, error) {
	router, err := netroute.New()
	if err != nil {
		return nil, newGatewayDiscoveryError("route provider initialization", describeDiscoveryFailure(err), nil)
	}
	_, gatewayIP, sourceIP, err := router.Route(net.IPv4(1, 1, 1, 1))
	if err != nil {
		return nil, newGatewayDiscoveryError("default route lookup", describeDiscoveryFailure(err), nil)
	}
	if gatewayIP == nil || sourceIP == nil {
		missing := make([]string, 0, 2)
		if gatewayIP == nil {
			missing = append(missing, "gateway address")
		}
		if sourceIP == nil {
			missing = append(missing, "source address")
		}
		return nil, newGatewayDiscoveryError("default route validation", "route did not return a "+strings.Join(missing, " or "), nil)
	}
	internalIP, gatewayAddr, err := normalizeRouteAddresses(sourceIP, gatewayIP)
	if err != nil {
		return nil, newGatewayDiscoveryError("default route validation", err.Error(), nil)
	}
	// Keep protocol clients on the normalized IPv4 gateway returned by the
	// route lookup. Windows go-netroute represents IPv4 Sockaddrs as mapped IPs.
	gatewayIP = net.IP(gatewayAddr.AsSlice())
	gateways, capabilities := runGatewayProtocolProbes(ctx,
		func(ctx context.Context) gatewayProtocolProbeResult {
			probeCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
			defer cancel()
			pcp, probeErr := newPCPGateway(probeCtx, gatewayAddr, internalIP)
			if probeErr != nil {
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolPCP), Status: "unavailable", Reason: pcpProbeReason(probeErr)}}
			}
			return gatewayProtocolProbeResult{
				gateways:   []Gateway{pcp},
				capability: ProtocolCapability{Protocol: string(ProtocolPCP), Status: "available", Reason: "PCP v2 ANNOUNCE succeeded"},
			}
		},
		func(ctx context.Context) gatewayProtocolProbeResult {
			client := natpmp.NewClientWithTimeout(gatewayIP, 2*time.Second)
			if ctx.Err() != nil {
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolNATPMP), Status: "not-checked", Reason: "external-address probe not started because discovery was cancelled"}}
			}
			result, probeErr := client.GetExternalAddress()
			switch {
			case probeErr != nil:
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolNATPMP), Status: "unavailable", Reason: natPMPProbeFailureReason(probeErr)}}
			case result == nil:
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolNATPMP), Status: "unavailable", Reason: "external-address probe returned an empty response"}}
			default:
				ip := netip.AddrFrom4(result.ExternalIPAddress)
				if ip.IsValid() {
					return gatewayProtocolProbeResult{
						gateways:   []Gateway{&natPMPGateway{client: client, internalIP: internalIP, owned: make(map[string]struct{})}},
						capability: ProtocolCapability{Protocol: string(ProtocolNATPMP), Status: "available", Reason: "NAT-PMP external-address response received"},
					}
				}
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolNATPMP), Status: "unavailable", Reason: "external-address probe returned an invalid IPv4 address"}}
			}
		},
		func(ctx context.Context) gatewayProtocolProbeResult {
			if ctx.Err() != nil {
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolUPnP), Status: "not-checked", Reason: "gateway discovery deadline reached"}}
			}
			upnpGateways, upnpReason := discoverUPnPGateways(ctx, internalIP, gatewayIP)
			if len(upnpGateways) > 0 {
				return gatewayProtocolProbeResult{
					gateways:   upnpGateways,
					capability: ProtocolCapability{Protocol: string(ProtocolUPnP), Status: "available", Reason: "compatible gateway service discovered"},
				}
			}
			return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolUPnP), Status: "unavailable", Reason: upnpReason}}
		},
	)
	if len(gateways) == 0 {
		return nil, newGatewayDiscoveryError("protocol discovery", "", capabilities)
	}
	return &automaticGateway{gateways: gateways, internalIP: internalIP, capabilities: capabilities}, nil
}

type gatewayProtocolProbeResult struct {
	gateways   []Gateway
	capability ProtocolCapability
}

type gatewayProtocolProbe func(context.Context) gatewayProtocolProbeResult

func runGatewayProtocolProbes(ctx context.Context, probes ...gatewayProtocolProbe) ([]Gateway, []ProtocolCapability) {
	results := make([]gatewayProtocolProbeResult, len(probes))
	var wg sync.WaitGroup
	for index, probe := range probes {
		wg.Add(1)
		go func(index int, probe gatewayProtocolProbe) {
			defer wg.Done()
			results[index] = probe(ctx)
		}(index, probe)
	}
	wg.Wait()

	var gateways []Gateway
	capabilities := make([]ProtocolCapability, 0, len(results))
	for _, result := range results {
		gateways = append(gateways, result.gateways...)
		capabilities = append(capabilities, result.capability)
	}
	return gateways, capabilities
}

type automaticGateway struct {
	gateways     []Gateway
	internalIP   netip.Addr
	mu           sync.RWMutex
	capabilities []ProtocolCapability
}

func (g *automaticGateway) Protocol() Protocol {
	if len(g.gateways) == 1 {
		return g.gateways[0].Protocol()
	}
	protocols := make([]string, 0, len(g.gateways))
	for _, gateway := range g.gateways {
		protocols = append(protocols, string(gateway.Protocol()))
	}
	return Protocol(strings.Join(protocols, " / "))
}

func (g *automaticGateway) InternalAddress() netip.Addr { return g.internalIP }

func (g *automaticGateway) ProtocolCapabilities() []ProtocolCapability {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]ProtocolCapability(nil), g.capabilities...)
}

func (g *automaticGateway) setCapability(protocol Protocol, status, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.capabilities {
		if g.capabilities[i].Protocol == string(protocol) {
			g.capabilities[i].Status = status
			g.capabilities[i].Reason = reason
			return
		}
	}
	g.capabilities = append(g.capabilities, ProtocolCapability{Protocol: string(protocol), Status: status, Reason: reason})
}

func (g *automaticGateway) Map(ctx context.Context, listener Listener, lifetime time.Duration) (Lease, error) {
	var lastErr error
	for _, gateway := range g.gateways {
		if ctx.Err() != nil {
			return Lease{}, ctx.Err()
		}
		lease, err := gateway.Map(ctx, listener, lifetime)
		if err == nil {
			lease.Protocol = gateway.Protocol()
			g.setCapability(gateway.Protocol(), "mapping-active", "finite PRNL listener mapping is active · unverified")
			return lease, nil
		}
		g.setCapability(gateway.Protocol(), "mapping-rejected", safeReason(err))
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrGatewayUnavailable
	}
	return Lease{}, lastErr
}

type gatewayDiscoveryError struct {
	stage        string
	reason       string
	capabilities []ProtocolCapability
}

func (e *gatewayDiscoveryError) Error() string {
	if e == nil {
		return ErrGatewayUnavailable.Error()
	}
	details := e.reason
	if details == "" && len(e.capabilities) > 0 {
		parts := make([]string, 0, len(e.capabilities))
		for _, capability := range e.capabilities {
			if capability.Reason == "" {
				parts = append(parts, capability.Protocol+"="+capability.Status)
				continue
			}
			parts = append(parts, capability.Protocol+"="+capability.Status+": "+capability.Reason)
		}
		details = strings.Join(parts, "; ")
	}
	if details == "" {
		return ErrGatewayUnavailable.Error()
	}
	if e.stage != "" {
		details = e.stage + ": " + details
	}
	const maxDiagnosticLength = 512
	if len(details) > maxDiagnosticLength {
		details = details[:maxDiagnosticLength-3] + "..."
	}
	return ErrGatewayUnavailable.Error() + ": " + details
}
func (e *gatewayDiscoveryError) Unwrap() error { return ErrGatewayUnavailable }
func (e *gatewayDiscoveryError) ProtocolCapabilities() []ProtocolCapability {
	return append([]ProtocolCapability(nil), e.capabilities...)
}

func (g *automaticGateway) Remove(ctx context.Context, lease Lease) error {
	for _, gateway := range g.gateways {
		if gateway.Protocol() == lease.Protocol {
			return gateway.Remove(ctx, lease)
		}
	}
	return ErrGatewayUnavailable
}

type natPMPGateway struct {
	client     natPMPClient
	internalIP netip.Addr
	mu         sync.Mutex
	owned      map[string]struct{}
}

type natPMPClient interface {
	GetExternalAddress() (*natpmp.GetExternalAddressResult, error)
	AddPortMapping(string, int, int, int) (*natpmp.AddPortMappingResult, error)
}

func (g *natPMPGateway) Protocol() Protocol          { return ProtocolNATPMP }
func (g *natPMPGateway) InternalAddress() netip.Addr { return g.internalIP }

func (g *natPMPGateway) Map(ctx context.Context, listener Listener, lifetime time.Duration) (Lease, error) {
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}
	seconds := int(lifetime / time.Second)
	if seconds < 1 || seconds > int(DefaultLease/time.Second) {
		return Lease{}, ErrInvalidLease
	}
	result, err := g.client.AddPortMapping(listener.Protocol, int(listener.InternalPort), int(listener.PreferredExternalPort), seconds)
	if err != nil {
		return Lease{}, ErrMappingRejected
	}
	if result.InternalPort != listener.InternalPort || result.PortMappingLifetimeInSeconds == 0 || time.Duration(result.PortMappingLifetimeInSeconds)*time.Second > DefaultLease || result.MappedExternalPort == 0 {
		if result.PortMappingLifetimeInSeconds > 0 && result.MappedExternalPort > 0 {
			_, _ = g.client.AddPortMapping(listener.Protocol, int(listener.InternalPort), 0, 0)
		}
		return Lease{}, ErrInvalidLease
	}
	key := natPMPKey(listener.Protocol, result.MappedExternalPort, listener.InternalPort)
	g.mu.Lock()
	g.owned[key] = struct{}{}
	g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		_, _ = g.client.AddPortMapping(listener.Protocol, int(listener.InternalPort), 0, 0)
		g.mu.Lock()
		delete(g.owned, key)
		g.mu.Unlock()
		return Lease{}, err
	}
	external, err := g.client.GetExternalAddress()
	if err != nil {
		_, _ = g.client.AddPortMapping(listener.Protocol, int(listener.InternalPort), 0, 0)
		g.mu.Lock()
		delete(g.owned, key)
		g.mu.Unlock()
		return Lease{}, ErrMappingRejected
	}
	ip := netip.AddrFrom4(external.ExternalIPAddress)
	return Lease{Protocol: ProtocolNATPMP, Listener: listener, ExternalIP: ip, ExternalPort: result.MappedExternalPort, Lifetime: time.Duration(result.PortMappingLifetimeInSeconds) * time.Second}, nil
}

func (g *natPMPGateway) Remove(ctx context.Context, lease Lease) error {
	key := natPMPKey(lease.Listener.Protocol, lease.ExternalPort, lease.Listener.InternalPort)
	g.mu.Lock()
	_, owned := g.owned[key]
	if owned {
		delete(g.owned, key)
	}
	g.mu.Unlock()
	if !owned {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := g.client.AddPortMapping(lease.Listener.Protocol, int(lease.Listener.InternalPort), 0, 0)
	return err
}

func natPMPKey(protocol string, external, internal uint16) string {
	return protocol + "/" + strconv.Itoa(int(external)) + "/" + strconv.Itoa(int(internal))
}

type upnpMappingClient interface {
	AddPortMappingCtx(context.Context, string, uint16, string, uint16, string, bool, string, uint32) error
	GetSpecificPortMappingEntryCtx(context.Context, string, uint16, string) (uint16, string, bool, string, uint32, error)
	DeletePortMappingCtx(context.Context, string, uint16, string) error
	GetExternalIPAddressCtx(context.Context) (string, error)
}

type upnpGateway struct {
	client     upnpMappingClient
	location   *url.URL
	internalIP netip.Addr
}

func (g *upnpGateway) Protocol() Protocol          { return ProtocolUPnP }
func (g *upnpGateway) InternalAddress() netip.Addr { return g.internalIP }

func (g *upnpGateway) Map(ctx context.Context, listener Listener, lifetime time.Duration) (Lease, error) {
	seconds := uint32(lifetime / time.Second)
	if seconds == 0 || time.Duration(seconds)*time.Second > DefaultLease {
		return Lease{}, ErrInvalidLease
	}
	protocol := strings.ToUpper(listener.Protocol)
	externalPort := listener.PreferredExternalPort
	if externalPort == 0 {
		externalPort = listener.InternalPort
	}
	internalClient := listener.InternalIP.String()

	// Never replace a pre-existing foreign mapping. A previous PRNL mapping may
	// be renewed only when its endpoint and exact service description match.
	oldPort, oldClient, _, oldDescription, _, queryErr := g.client.GetSpecificPortMappingEntryCtx(ctx, "", externalPort, protocol)
	if queryErr == nil {
		if oldPort != listener.InternalPort || oldClient != internalClient || oldDescription != upnpDescription {
			return Lease{}, ErrMappingRejected
		}
	} else if !isNoSuchMapping(queryErr) {
		return Lease{}, ErrMappingRejected
	}
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}
	if err := g.client.AddPortMappingCtx(ctx, "", externalPort, protocol, listener.InternalPort, internalClient, true, upnpDescription, seconds); err != nil {
		return Lease{}, ErrMappingRejected
	}
	actualPort, actualClient, _, description, actualSeconds, err := g.client.GetSpecificPortMappingEntryCtx(ctx, "", externalPort, protocol)
	if err != nil {
		return Lease{}, ErrMappingRejected
	}
	owned := actualPort == listener.InternalPort && actualClient == internalClient && description == upnpDescription
	if !owned {
		return Lease{}, ErrMappingRejected
	}
	if actualSeconds == 0 || actualSeconds > seconds {
		// We can safely remove this record only after verifying its exact PRNL
		// description and internal endpoint above.
		g.deleteOwned(context.Background(), externalPort, protocol, listener.InternalPort, internalClient)
		return Lease{}, ErrInvalidLease
	}
	externalRaw, err := g.client.GetExternalIPAddressCtx(ctx)
	if err != nil {
		g.deleteOwned(context.Background(), externalPort, protocol, listener.InternalPort, internalClient)
		return Lease{}, ErrMappingRejected
	}
	externalIP, err := netip.ParseAddr(externalRaw)
	if err != nil || !externalIP.Is4() {
		g.deleteOwned(context.Background(), externalPort, protocol, listener.InternalPort, internalClient)
		return Lease{}, ErrMappingRejected
	}
	return Lease{Protocol: ProtocolUPnP, Listener: listener, ExternalIP: externalIP, ExternalPort: externalPort, Lifetime: time.Duration(actualSeconds) * time.Second}, nil
}

func (g *upnpGateway) deleteOwned(parent context.Context, externalPort uint16, protocol string, internalPort uint16, internalClient string) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	port, client, _, description, _, err := g.client.GetSpecificPortMappingEntryCtx(ctx, "", externalPort, protocol)
	if err == nil && port == internalPort && client == internalClient && description == upnpDescription {
		_ = g.client.DeletePortMappingCtx(ctx, "", externalPort, protocol)
	}
}

func isNoSuchMapping(err error) bool {
	var fault *soap.SOAPFaultError
	return errors.As(err, &fault) && fault.Detail.UPnPError.Errorcode == 714
}

func (g *upnpGateway) Remove(ctx context.Context, lease Lease) error {
	protocol := strings.ToUpper(lease.Listener.Protocol)
	port, internalClient, _, description, _, err := g.client.GetSpecificPortMappingEntryCtx(ctx, "", lease.ExternalPort, protocol)
	if err != nil {
		// The mapping may already have expired or the gateway may have restarted.
		return nil
	}
	if port != lease.Listener.InternalPort || internalClient != lease.Listener.InternalIP.String() || description != upnpDescription {
		return nil
	}
	return g.client.DeletePortMappingCtx(ctx, "", lease.ExternalPort, protocol)
}

type upnpDiscoveryAttempt struct {
	service string
	find    func(context.Context) (int, []error, error)
}

func discoverUPnPGateways(ctx context.Context, internalIP netip.Addr, defaultGateway net.IP) ([]Gateway, string) {
	var result []Gateway
	attempts := []upnpDiscoveryAttempt{
		{service: "WANIPConnection v2", find: func(ctx context.Context) (int, []error, error) {
			clients, discoveryErrors, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx)
			if err != nil {
				return 0, discoveryErrors, err
			}
			for _, client := range clients {
				result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
			}
			return len(clients), discoveryErrors, nil
		}},
		{service: "WANIPConnection v1", find: func(ctx context.Context) (int, []error, error) {
			clients, discoveryErrors, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx)
			if err != nil {
				return 0, discoveryErrors, err
			}
			for _, client := range clients {
				result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
			}
			return len(clients), discoveryErrors, nil
		}},
		{service: "WANPPPConnection v1", find: func(ctx context.Context) (int, []error, error) {
			clients, discoveryErrors, err := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx)
			if err != nil {
				return 0, discoveryErrors, err
			}
			for _, client := range clients {
				result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
			}
			return len(clients), discoveryErrors, nil
		}},
	}
	return runUPnPDiscoveryAttempts(ctx, &result, attempts)
}

func runUPnPDiscoveryAttempts(ctx context.Context, result *[]Gateway, attempts []upnpDiscoveryAttempt) ([]Gateway, string) {
	var failures []string
	for _, attempt := range attempts {
		if len(*result) > 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			failures = append(failures, "discovery cancelled or deadline reached")
			break
		}
		count, discoveryErrors, err := attempt.find(ctx)
		if err != nil {
			failures = append(failures, attempt.service+" discovery failed: "+describeDiscoveryFailure(err))
			continue
		}
		if len(discoveryErrors) > 0 {
			failures = append(failures, summarizeUPnPDiscoveryErrors(attempt.service, discoveryErrors))
		}
		if count == 0 && len(discoveryErrors) == 0 {
			failures = append(failures, attempt.service+" service not discovered")
		} else if count > 0 && len(*result) == 0 {
			failures = append(failures, attempt.service+" found, but not on the OS-selected gateway")
		}
	}
	if len(*result) > 0 {
		return *result, "compatible service found on the OS-selected gateway"
	}
	if len(failures) == 0 {
		return nil, "no compatible UPnP service found on the OS-selected gateway"
	}
	return nil, strings.Join(failures, "; ")
}

func normalizeRouteAddresses(sourceIP, gatewayIP net.IP) (netip.Addr, netip.Addr, error) {
	internalIP, ok := netip.AddrFromSlice(sourceIP)
	if !ok {
		return netip.Addr{}, netip.Addr{}, errors.New("route source is not a valid IP address")
	}
	internalIP = internalIP.Unmap()
	if reason := internalIPValidationReason(internalIP); reason != "" {
		return netip.Addr{}, netip.Addr{}, errors.New("route source " + reason)
	}

	defaultGateway, ok := netip.AddrFromSlice(gatewayIP)
	if !ok {
		return netip.Addr{}, netip.Addr{}, errors.New("default gateway is not a valid IP address")
	}
	defaultGateway = defaultGateway.Unmap()
	if !defaultGateway.Is4() {
		return netip.Addr{}, netip.Addr{}, errors.New("default gateway is not IPv4")
	}
	return internalIP, defaultGateway, nil
}

func newGatewayDiscoveryError(stage, reason string, capabilities []ProtocolCapability) *gatewayDiscoveryError {
	return &gatewayDiscoveryError{stage: stage, reason: reason, capabilities: capabilities}
}

func describeDiscoveryFailure(err error) string {
	if err == nil {
		return "no error"
	}
	if cause := goupnpContextCause(err); cause != nil {
		return describeDiscoveryFailure(cause)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline exceeded"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return "network operation timed out"
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) && operationError.Err != nil {
		return describeDiscoveryFailure(operationError.Err)
	}
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Err != nil {
		return describeDiscoveryFailure(urlError.Err)
	}
	var syscallError *os.SyscallError
	if errors.As(err, &syscallError) && syscallError.Err != nil {
		return fmt.Sprintf("%s: %s", syscallError.Syscall, describeDiscoveryFailure(syscallError.Err))
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return fmt.Sprintf("operation failed (%T)", err)
}

func natPMPProbeFailureReason(err error) string {
	if err != nil && err.Error() == "Timed out trying to contact gateway" {
		return "external-address probe timed out waiting for a NAT-PMP gateway response"
	}
	return "external-address probe failed: " + describeDiscoveryFailure(err)
}

func summarizeUPnPDiscoveryErrors(service string, discoveryErrors []error) string {
	categories := make([]string, 0, len(discoveryErrors))
	seen := make(map[string]struct{}, len(discoveryErrors))
	for _, err := range discoveryErrors {
		category := classifyUPnPDiscoveryError(err)
		if _, ok := seen[category]; ok {
			continue
		}
		seen[category] = struct{}{}
		categories = append(categories, category)
	}
	sort.Strings(categories)
	return fmt.Sprintf("%s returned %d device error(s): %s", service, len(discoveryErrors), strings.Join(categories, ", "))
}

func classifyUPnPDiscoveryError(err error) string {
	if err == nil {
		return "unknown device error"
	}
	if cause := goupnpContextCause(err); cause != nil {
		return classifyUPnPDiscoveryError(cause)
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "service") && strings.Contains(message, "not found"):
		return "service absent from device description"
	case errors.Is(err, context.DeadlineExceeded):
		return "device description request timed out"
	case errors.Is(err, context.Canceled):
		return "device description request cancelled"
	case isXMLDescriptionError(err, message):
		return "device description could not be parsed"
	default:
		return "device response rejected (" + describeDiscoveryFailure(err) + ")"
	}
}

func goupnpContextCause(err error) error {
	var value goupnp.ContextError
	if errors.As(err, &value) {
		return value.Err
	}
	var pointer *goupnp.ContextError
	if errors.As(err, &pointer) && pointer != nil {
		return pointer.Err
	}
	return nil
}

func isXMLDescriptionError(err error, message string) bool {
	var syntax *xml.SyntaxError
	if errors.As(err, &syntax) {
		return true
	}
	var unmarshal xml.UnmarshalError
	if errors.As(err, &unmarshal) {
		return true
	}
	return strings.Contains(message, "xml: ") || strings.Contains(message, "unmarshal")
}

func appendIfLocal(gateways []Gateway, gateway *upnpGateway, defaultGateway net.IP) []Gateway {
	if gateway.client == nil || !usableInternalIP(gateway.internalIP) || !upnpLocationMatchesGateway(gateway.location, defaultGateway) {
		return gateways
	}
	return append(gateways, gateway)
}

func upnpLocationMatchesGateway(location *url.URL, defaultGateway net.IP) bool {
	if location == nil || defaultGateway == nil {
		return false
	}
	locationIP, err := netip.ParseAddr(location.Hostname())
	if err != nil {
		return false
	}
	defaultIP, ok := netip.AddrFromSlice(defaultGateway)
	return ok && locationIP.Unmap() == defaultIP.Unmap()
}

// ensureGeneratedClients exposes the exact interface implemented by the
// goupnp generated WAN service clients at compile time.
var _ upnpMappingClient = (*internetgateway2.WANIPConnection1)(nil)
var _ upnpMappingClient = (*internetgateway2.WANIPConnection2)(nil)
var _ upnpMappingClient = (*internetgateway2.WANPPPConnection1)(nil)
