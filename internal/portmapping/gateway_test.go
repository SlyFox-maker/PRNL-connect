package portmapping

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/huin/goupnp"
	"github.com/huin/goupnp/soap"
	natpmp "github.com/jackpal/go-nat-pmp"
)

type fakeNATPMPClient struct {
	assignedPort uint16
	lifetime     uint32
	requests     []natPMPRequest
}

type natPMPRequest struct {
	internalPort int
	externalPort int
	lifetime     int
}

func (c *fakeNATPMPClient) GetExternalAddress() (*natpmp.GetExternalAddressResult, error) {
	return &natpmp.GetExternalAddressResult{ExternalIPAddress: [4]byte{8, 8, 8, 8}}, nil
}

func (c *fakeNATPMPClient) AddPortMapping(_ string, internalPort, externalPort, lifetime int) (*natpmp.AddPortMappingResult, error) {
	c.requests = append(c.requests, natPMPRequest{internalPort: internalPort, externalPort: externalPort, lifetime: lifetime})
	if lifetime == 0 {
		return &natpmp.AddPortMappingResult{InternalPort: uint16(internalPort)}, nil
	}
	return &natpmp.AddPortMappingResult{
		InternalPort:                 uint16(internalPort),
		MappedExternalPort:           c.assignedPort,
		PortMappingLifetimeInSeconds: c.lifetime,
	}, nil
}

func TestNormalizeRouteAddressesAcceptsNativeAndMappedIPv4(t *testing.T) {
	nativeSource := net.IP{192, 168, 100, 60}
	nativeGateway := net.IP{192, 168, 100, 1}
	mappedSource := net.IPv4(192, 168, 100, 60)
	mappedGateway := net.IPv4(192, 168, 100, 1)

	for _, test := range []struct {
		name    string
		source  net.IP
		gateway net.IP
	}{
		{name: "native IPv4", source: nativeSource, gateway: nativeGateway},
		{name: "mapped source and gateway", source: mappedSource, gateway: mappedGateway},
		{name: "mapped source", source: mappedSource, gateway: nativeGateway},
		{name: "mapped gateway", source: nativeSource, gateway: mappedGateway},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, gateway, err := normalizeRouteAddresses(test.source, test.gateway)
			if err != nil {
				t.Fatalf("normalizeRouteAddresses() error = %v", err)
			}
			if source != netip.MustParseAddr("192.168.100.60") {
				t.Fatalf("normalized source = %s, want 192.168.100.60", source)
			}
			if gateway != netip.MustParseAddr("192.168.100.1") {
				t.Fatalf("normalized gateway = %s, want 192.168.100.1", gateway)
			}
			if !source.Is4() || !gateway.Is4() {
				t.Fatalf("normalized addresses are not IPv4: source=%s gateway=%s", source, gateway)
			}
		})
	}
}

func TestNormalizeRouteAddressesPreservesSourceRestrictions(t *testing.T) {
	validGateway := net.IPv4(192, 168, 100, 1)
	for _, test := range []struct {
		name   string
		source net.IP
		want   string
	}{
		{name: "public IPv4", source: net.IPv4(8, 8, 8, 8), want: "route source is not private"},
		{name: "mapped public IPv4", source: net.IP{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255, 8, 8, 8, 8}, want: "route source is not private"},
		{name: "loopback", source: net.IPv4(127, 0, 0, 1), want: "route source is not private"},
		{name: "link-local", source: net.IPv4(169, 254, 1, 1), want: "route source is not private"},
		{name: "unspecified", source: net.IPv4(0, 0, 0, 0), want: "route source is not private"},
		{name: "multicast", source: net.IPv4(224, 0, 0, 1), want: "route source is not private"},
		{name: "IPv6", source: net.ParseIP("fd00::1"), want: "route source is not IPv4"},
		{name: "missing", source: nil, want: "route source is not a valid IP address"},
		{name: "invalid byte length", source: net.IP{192, 168, 100}, want: "route source is not a valid IP address"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := normalizeRouteAddresses(test.source, validGateway)
			if err == nil || err.Error() != test.want {
				t.Fatalf("normalizeRouteAddresses() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestNormalizeRouteAddressesRequiresIPv4Gateway(t *testing.T) {
	validSource := net.IPv4(192, 168, 100, 60)
	for _, test := range []struct {
		name    string
		gateway net.IP
		want    string
	}{
		{name: "mapped IPv4 gateway", gateway: net.IPv4(192, 168, 100, 1)},
		{name: "IPv6 gateway", gateway: net.ParseIP("fd00::1"), want: "default gateway is not IPv4"},
		{name: "missing gateway", gateway: nil, want: "default gateway is not a valid IP address"},
		{name: "invalid gateway byte length", gateway: net.IP{192, 168, 100}, want: "default gateway is not a valid IP address"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, gateway, err := normalizeRouteAddresses(validSource, test.gateway)
			if test.want != "" {
				if err == nil || err.Error() != test.want {
					t.Fatalf("normalizeRouteAddresses() error = %v, want %q", err, test.want)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeRouteAddresses() error = %v", err)
			}
			if gateway != netip.MustParseAddr("192.168.100.1") {
				t.Fatalf("normalized gateway = %s, want 192.168.100.1", gateway)
			}
		})
	}
}

func TestGatewayDiscoveryDiagnosticsPreserveStageAndProtocolCauses(t *testing.T) {
	routeErr := newGatewayDiscoveryError("default route validation", "route source is not private", nil)
	if !errors.Is(routeErr, ErrGatewayUnavailable) {
		t.Fatalf("route error does not preserve ErrGatewayUnavailable: %v", routeErr)
	}
	if got := safeReason(routeErr); !strings.Contains(got, "default route validation") || !strings.Contains(got, "route source is not private") {
		t.Fatalf("route diagnostic lost its cause: %q", got)
	}

	protocolErr := newGatewayDiscoveryError("protocol discovery", "", []ProtocolCapability{
		{Protocol: string(ProtocolPCP), Status: "unavailable", Reason: "PCP ANNOUNCE: network is unreachable"},
		{Protocol: string(ProtocolNATPMP), Status: "unavailable", Reason: "external-address probe failed: connection refused"},
		{Protocol: string(ProtocolUPnP), Status: "unavailable", Reason: "WANIPConnection v2 service not found"},
	})
	got := safeReason(protocolErr)
	for _, want := range []string{"PCP ANNOUNCE", "connection refused", "WANIPConnection v2 service not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("protocol diagnostic %q does not contain %q", got, want)
		}
	}
	if len(got) > 512+len(ErrGatewayUnavailable.Error())+2 {
		t.Fatalf("protocol diagnostic is not bounded: %d bytes", len(got))
	}
}

func TestGatewayProtocolProbesRunConcurrentlyWithinSharedDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan string, 2)
	type probeOutput struct {
		gateways     []Gateway
		capabilities []ProtocolCapability
	}
	done := make(chan probeOutput, 1)
	go func() {
		gateways, capabilities := runGatewayProtocolProbes(ctx,
			func(ctx context.Context) gatewayProtocolProbeResult {
				started <- string(ProtocolPCP)
				<-ctx.Done()
				return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolPCP), Status: "unavailable", Reason: "probe timed out"}}
			},
			func(ctx context.Context) gatewayProtocolProbeResult {
				started <- string(ProtocolUPnP)
				if ctx.Err() != nil {
					return gatewayProtocolProbeResult{capability: ProtocolCapability{Protocol: string(ProtocolUPnP), Status: "not-checked"}}
				}
				gateway := &testGateway{protocol: ProtocolUPnP, address: netip.MustParseAddr("192.168.100.60")}
				return gatewayProtocolProbeResult{
					gateways:   []Gateway{gateway},
					capability: ProtocolCapability{Protocol: string(ProtocolUPnP), Status: "available"},
				}
			},
		)
		done <- probeOutput{gateways: gateways, capabilities: capabilities}
	}()

	startedNames := make(map[string]bool, 2)
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for len(startedNames) < 2 {
		select {
		case name := <-started:
			startedNames[name] = true
		case <-deadline.C:
			t.Fatal("a protocol probe was starved by another pending probe")
		}
	}
	cancel()

	var result probeOutput
	select {
	case result = <-done:
	case <-time.After(time.Second):
		t.Fatal("protocol probes did not finish after shared context cancellation")
	}
	if len(result.gateways) != 1 || result.gateways[0].Protocol() != ProtocolUPnP {
		t.Fatalf("concurrent UPnP gateway result = %v, want one UPnP gateway", result.gateways)
	}
	if len(result.capabilities) != 2 || result.capabilities[0].Status != "unavailable" || result.capabilities[1].Status != "available" {
		t.Fatalf("protocol capabilities = %+v, want stable PCP/UPnP results", result.capabilities)
	}
}

func TestDescribeDiscoveryFailureClassifiesNetworkErrors(t *testing.T) {
	if got := describeDiscoveryFailure(context.DeadlineExceeded); got != "deadline exceeded" {
		t.Fatalf("deadline diagnostic = %q", got)
	}
	err := &net.OpError{Op: "dial", Net: "udp", Err: syscall.ECONNREFUSED}
	if got := describeDiscoveryFailure(err); !strings.Contains(strings.ToLower(got), "refus") {
		t.Fatalf("connection-refused diagnostic = %q", got)
	}
}

func TestUPnPContextDeadlineIsNotMisclassifiedFromXMLLocationURL(t *testing.T) {
	err := goupnp.ContextError{
		Context: `error requesting root device details from "http://192.0.2.1/device.xml"`,
		Err:     context.DeadlineExceeded,
	}
	if got := classifyUPnPDiscoveryError(err); got != "device description request timed out" {
		t.Fatalf("UPnP timeout classification = %q", got)
	}
	if got := describeDiscoveryFailure(err); got != "deadline exceeded" {
		t.Fatalf("UPnP timeout detail = %q", got)
	}
}

func TestUPnPSyntaxErrorRemainsClassifiedAsXMLParseFailure(t *testing.T) {
	err := &xml.SyntaxError{Msg: "unexpected EOF", Line: 1}
	if got := classifyUPnPDiscoveryError(err); got != "device description could not be parsed" {
		t.Fatalf("UPnP XML syntax classification = %q", got)
	}
}

func TestNATPMPProbeFailureReasonNamesTimeout(t *testing.T) {
	if got := natPMPProbeFailureReason(errors.New("Timed out trying to contact gateway")); got != "external-address probe timed out waiting for a NAT-PMP gateway response" {
		t.Fatalf("NAT-PMP timeout diagnostic = %q", got)
	}
	if got := natPMPProbeFailureReason(syscall.ECONNREFUSED); !strings.Contains(strings.ToLower(got), "refus") {
		t.Fatalf("NAT-PMP network error diagnostic = %q", got)
	}
}

func TestUPnPDiscoveryErrorsAreSummarizedWithoutDeviceIdentifiers(t *testing.T) {
	diagnostic := summarizeUPnPDiscoveryErrors("WANIPConnection v1", []error{
		errors.New(`goupnp: service "WANIPConnection" not found within device "home-router" (UDN="uuid:private-id")`),
		context.DeadlineExceeded,
	})
	for _, want := range []string{
		"WANIPConnection v1 returned 2 device error(s)",
		"service absent from device description",
		"device description request timed out",
	} {
		if !strings.Contains(diagnostic, want) {
			t.Errorf("UPnP diagnostic %q does not contain %q", diagnostic, want)
		}
	}
	for _, private := range []string{"home-router", "uuid:private-id", "WANIPConnection\""} {
		if strings.Contains(diagnostic, private) {
			t.Errorf("UPnP diagnostic leaked device detail %q: %s", private, diagnostic)
		}
	}
}

func TestNATPMPUsesAssignedPortForRenewalAndProtocolDeleteForm(t *testing.T) {
	listener := Listener{Protocol: "udp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	client := &fakeNATPMPClient{assignedPort: 52341, lifetime: uint32(DefaultLease.Seconds())}
	gateway := &natPMPGateway{client: client, internalIP: listener.InternalIP, owned: make(map[string]struct{})}

	first, err := gateway.Map(context.Background(), listener, DefaultLease)
	if err != nil {
		t.Fatal(err)
	}
	if client.requests[0].externalPort != 0 {
		t.Fatalf("initial NAT-PMP suggested external port = %d, want zero (router-selected)", client.requests[0].externalPort)
	}

	listener.PreferredExternalPort = first.ExternalPort
	second, err := gateway.Map(context.Background(), listener, DefaultLease)
	if err != nil {
		t.Fatal(err)
	}
	if client.requests[1].externalPort != int(first.ExternalPort) {
		t.Fatalf("renewal requested external port %d, want previously assigned %d", client.requests[1].externalPort, first.ExternalPort)
	}
	if second.ExternalPort != first.ExternalPort {
		t.Fatalf("renewal changed gateway-assigned port: first=%d second=%d", first.ExternalPort, second.ExternalPort)
	}
	if err := gateway.Remove(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	last := client.requests[len(client.requests)-1]
	if last.externalPort != 0 || last.lifetime != 0 {
		t.Fatalf("NAT-PMP delete request = %+v, want suggested port 0 and lifetime 0", last)
	}
}

type fakeUPnPClient struct {
	exists       bool
	internalPort uint16
	internalIP   string
	description  string
	lifetime     uint32
	externalIP   string
	addLifetime  uint32
	ignoreLease  bool
	addCalls     int
	deleteCalls  int
	addErr       error
}

func (c *fakeUPnPClient) AddPortMappingCtx(_ context.Context, _ string, externalPort uint16, _ string, internalPort uint16, internalIP string, _ bool, description string, lease uint32) error {
	c.addCalls++
	if c.addErr != nil {
		return c.addErr
	}
	c.exists = true
	c.internalPort = internalPort
	c.internalIP = internalIP
	c.description = description
	c.lifetime = lease
	if c.ignoreLease {
		c.lifetime = c.addLifetime
	} else if c.addLifetime != 0 || lease == 0 {
		c.lifetime = c.addLifetime
	}
	_ = externalPort
	return nil
}

func (c *fakeUPnPClient) GetSpecificPortMappingEntryCtx(_ context.Context, _ string, _ uint16, _ string) (uint16, string, bool, string, uint32, error) {
	if !c.exists {
		fault := &soap.SOAPFaultError{}
		fault.Detail.UPnPError.Errorcode = 714
		return 0, "", false, "", 0, fault
	}
	return c.internalPort, c.internalIP, true, c.description, c.lifetime, nil
}

func (c *fakeUPnPClient) DeletePortMappingCtx(_ context.Context, _ string, _ uint16, _ string) error {
	c.deleteCalls++
	c.exists = false
	return nil
}

func (c *fakeUPnPClient) GetExternalIPAddressCtx(context.Context) (string, error) {
	return c.externalIP, nil
}

func TestUPnPAdapterRequiresFiniteLeaseAndRemovesOnlyItsOwnMapping(t *testing.T) {
	listener := Listener{Protocol: "tcp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	client := &fakeUPnPClient{externalIP: "8.8.8.8"}
	gateway := &upnpGateway{client: client, internalIP: listener.InternalIP}
	lease, err := gateway.Map(context.Background(), listener, DefaultLease)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Lifetime != DefaultLease || lease.ExternalIP.String() != "8.8.8.8" {
		t.Fatalf("unexpected lease: %+v", lease)
	}
	if err := gateway.Remove(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if client.deleteCalls != 1 || client.exists {
		t.Fatalf("owned mapping was not removed: deletes=%d exists=%t", client.deleteCalls, client.exists)
	}
}

func TestUPnPAdapterRejectsPermanentLeaseAndDeletesVerifiedPRNLRecord(t *testing.T) {
	listener := Listener{Protocol: "udp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	client := &fakeUPnPClient{externalIP: "8.8.8.8", ignoreLease: true}
	gateway := &upnpGateway{client: client, internalIP: listener.InternalIP}
	_, err := gateway.Map(context.Background(), listener, DefaultLease)
	if !errors.Is(err, ErrInvalidLease) {
		t.Fatalf("permanent lease error = %v, want %v", err, ErrInvalidLease)
	}
	if client.deleteCalls != 1 || client.exists {
		t.Fatalf("permanent PRNL mapping was not cleaned: deletes=%d exists=%t", client.deleteCalls, client.exists)
	}
}

func TestUPnPAdapterDoesNotReplaceForeignMapping(t *testing.T) {
	listener := Listener{Protocol: "tcp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	client := &fakeUPnPClient{exists: true, internalPort: listener.InternalPort, internalIP: "192.168.1.21", description: "another application", lifetime: uint32(time.Hour.Seconds()), externalIP: "8.8.8.8"}
	gateway := &upnpGateway{client: client, internalIP: listener.InternalIP}
	if _, err := gateway.Map(context.Background(), listener, DefaultLease); !errors.Is(err, ErrMappingRejected) {
		t.Fatalf("foreign mapping error = %v, want %v", err, ErrMappingRejected)
	}
	if client.addCalls != 0 || client.deleteCalls != 0 {
		t.Fatalf("foreign mapping was modified: add=%d delete=%d", client.addCalls, client.deleteCalls)
	}
}

func TestUPnPDiscoveryAcceptsOnlyOSSelectedDefaultGateway(t *testing.T) {
	defaultGateway := net.IPv4(192, 168, 1, 1)
	for _, test := range []struct {
		location string
		want     bool
	}{
		{location: "http://192.168.1.1:1900/root.xml", want: true},
		{location: "http://192.168.1.1/root.xml", want: true},
		{location: "https://192.168.1.1:443/root.xml", want: true},
		{location: "http://[::ffff:192.168.1.1]:1900/root.xml", want: true},
		{location: "http://192.168.1.2:1900/root.xml", want: false},
		{location: "http://router.local:1900/root.xml", want: false},
	} {
		location, err := url.Parse(test.location)
		if err != nil {
			t.Fatal(err)
		}
		if got := upnpLocationMatchesGateway(location, defaultGateway); got != test.want {
			t.Errorf("location %q matched default gateway = %t, want %t", test.location, got, test.want)
		}
	}
}

func TestAutomaticGatewayFallsBackToAvailableProtocol(t *testing.T) {
	listener := Listener{Protocol: "udp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	natPMP := &testGateway{address: listener.InternalIP, protocol: ProtocolNATPMP, mapErr: ErrMappingRejected}
	upnpClient := &fakeUPnPClient{externalIP: "8.8.8.8"}
	upnp := &upnpGateway{client: upnpClient, internalIP: listener.InternalIP}
	automatic := &automaticGateway{gateways: []Gateway{natPMP, upnp}, internalIP: listener.InternalIP}
	lease, err := automatic.Map(context.Background(), listener, DefaultLease)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Protocol != ProtocolUPnP {
		t.Fatalf("selected protocol = %q, want %q", lease.Protocol, ProtocolUPnP)
	}
	if _, removes := natPMP.counts(); removes != 0 {
		t.Fatalf("failed NAT-PMP mapping unexpectedly removed anything: %d", removes)
	}
}

func TestAutomaticGatewayFallsBackFromPCPMapRejection(t *testing.T) {
	listener := Listener{Protocol: "udp", InternalIP: netip.MustParseAddr("192.168.1.20"), InternalPort: 4001}
	pcp := &testGateway{address: listener.InternalIP, protocol: ProtocolPCP, mapErr: &pcpResultError{code: 8, retryAfter: time.Minute}}
	natPMP := &testGateway{address: listener.InternalIP, protocol: ProtocolNATPMP, lifetime: time.Hour}
	automatic := &automaticGateway{
		gateways:   []Gateway{pcp, natPMP},
		internalIP: listener.InternalIP,
		capabilities: []ProtocolCapability{
			{Protocol: string(ProtocolPCP), Status: "available"},
			{Protocol: string(ProtocolNATPMP), Status: "available"},
		},
	}
	lease, err := automatic.Map(context.Background(), listener, DefaultLease)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Protocol != ProtocolNATPMP {
		t.Fatalf("fallback protocol = %q, want NAT-PMP", lease.Protocol)
	}
	capabilities := automatic.ProtocolCapabilities()
	if capabilities[0].Status != "mapping-rejected" || !strings.Contains(capabilities[0].Reason, "no mapping resources") {
		t.Fatalf("PCP rejection was not retained in diagnostics: %+v", capabilities)
	}
	if capabilities[1].Status != "mapping-active" {
		t.Fatalf("successful fallback was not reported: %+v", capabilities)
	}
}

func TestPCPMapRenewAndDeleteUseFiniteLeaseAndStableNonce(t *testing.T) {
	internalIP := netip.MustParseAddr("192.168.1.20")
	listener := Listener{Protocol: "udp", InternalIP: internalIP, InternalPort: 4001}
	var requests [][]byte
	gateway := &pcpGateway{internalIP: internalIP, mappings: make(map[string]pcpMapping)}
	gateway.exchange = func(_ context.Context, request []byte) ([]byte, error) {
		requests = append(requests, append([]byte(nil), request...))
		response := makePCPMapResponse(request, uint32(time.Hour.Seconds()), 52341, netip.MustParseAddr("203.0.113.45"))
		if binary.BigEndian.Uint32(request[4:8]) == 0 {
			binary.BigEndian.PutUint32(response[4:8], 0)
		}
		return response, nil
	}

	lease, err := gateway.Map(context.Background(), listener, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Protocol != ProtocolPCP || lease.ExternalPort != 52341 || lease.Lifetime != time.Hour {
		t.Fatalf("unexpected first PCP lease: %+v", lease)
	}
	if !lease.ExternalIP.Is4() || lease.ExternalIP.String() != "203.0.113.45" {
		t.Fatalf("unexpected mapped IPv4 address: %s", lease.ExternalIP)
	}

	listener.PreferredExternalPort = lease.ExternalPort
	second, err := gateway.Map(context.Background(), listener, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if second.ExternalPort != lease.ExternalPort {
		t.Fatalf("renewal changed external port from %d to %d", lease.ExternalPort, second.ExternalPort)
	}
	if err := gateway.Remove(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 {
		t.Fatalf("got %d PCP requests, want create, renew, delete", len(requests))
	}
	for i, request := range requests {
		if len(request) != pcpHeaderSize+pcpMapDataSize || request[0] != pcpVersion || request[1] != pcpOpcodeMap {
			t.Fatalf("request %d has invalid MAP header/size: %x", i, request)
		}
		if request[36] != 17 || binary.BigEndian.Uint16(request[40:42]) != listener.InternalPort {
			t.Fatalf("request %d escaped listener scope: protocol=%d internal port=%d", i, request[36], binary.BigEndian.Uint16(request[40:42]))
		}
		if !equalBytes(request[8:24], pcpIPv4MappedAddress(internalIP)) {
			t.Fatalf("request %d has wrong PCP client address: %x", i, request[8:24])
		}
	}
	if !equalBytes(requests[0][24:36], requests[1][24:36]) || !equalBytes(requests[1][24:36], requests[2][24:36]) {
		t.Fatal("nonce changed between create, renewal, and deletion")
	}
	if binary.BigEndian.Uint16(requests[1][42:44]) != lease.ExternalPort || !equalBytes(requests[1][44:60], pcpIPv4MappedAddress(lease.ExternalIP)) {
		t.Fatal("renewal did not suggest the previously assigned external endpoint")
	}
	if binary.BigEndian.Uint32(requests[2][4:8]) != 0 || binary.BigEndian.Uint16(requests[2][42:44]) != 0 || !equalBytes(requests[2][44:60], pcpIPv4MappedAddress(netip.IPv4Unspecified())) {
		t.Fatal("deletion was not scoped as a zero-lifetime MAP request")
	}
	if len(gateway.mappings) != 0 {
		t.Fatalf("mapping ownership remained after deletion: %d", len(gateway.mappings))
	}
}

func TestPCPRejectsInvalidResponsesAndUnboundedRequests(t *testing.T) {
	internalIP := netip.MustParseAddr("192.168.1.20")
	listener := Listener{Protocol: "tcp", InternalIP: internalIP, InternalPort: 5000}
	called := false
	gateway := &pcpGateway{internalIP: internalIP, mappings: make(map[string]pcpMapping), exchange: func(_ context.Context, request []byte) ([]byte, error) {
		called = true
		return makePCPMapResponse(request, uint32((DefaultLease + time.Second).Seconds()), 5000, netip.MustParseAddr("203.0.113.8")), nil
	}}
	if _, err := gateway.Map(context.Background(), listener, time.Hour); !errors.Is(err, ErrInvalidLease) {
		t.Fatalf("overlong granted lease error = %v, want %v", err, ErrInvalidLease)
	}
	if !called {
		t.Fatal("valid bounded request was not sent")
	}

	for _, test := range []struct {
		name   string
		mutate func([]byte)
	}{
		{name: "wrong version", mutate: func(response []byte) { response[0] = 1 }},
		{name: "wrong opcode", mutate: func(response []byte) { response[1] = pcpResponseBit | pcpOpcodeAnnounce }},
		{name: "wrong nonce", mutate: func(response []byte) { response[24] ^= 0xff }},
		{name: "truncated payload", mutate: func(response []byte) {}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := buildPCPMapRequest(internalIP, 60, [12]byte{1}, 6, 5000, netip.Addr{}, 0)
			response := makePCPMapResponse(request, 60, 5000, netip.MustParseAddr("203.0.113.8"))
			if test.name == "truncated payload" {
				response = response[:pcpHeaderSize+8]
			} else {
				test.mutate(response)
			}
			if _, err := parsePCPMapResponse(response, [12]byte{1}, 6, 5000); err == nil {
				t.Fatal("malformed or mismatched response was accepted")
			}
		})
	}

	resultResponse := make([]byte, pcpHeaderSize)
	resultResponse[0], resultResponse[1], resultResponse[3] = pcpVersion, pcpResponseBit|pcpOpcodeAnnounce, 1
	err := validatePCPResponse(resultResponse, pcpOpcodeAnnounce)
	if err == nil || pcpProbeReason(err) != "PCP gateway rejected the request: unsupported version" {
		t.Fatalf("unsupported-version diagnosis = %v (%q)", err, pcpProbeReason(err))
	}
	if got := pcpProbeReason(context.DeadlineExceeded); got != "PCP ANNOUNCE timed out or was cancelled" {
		t.Fatalf("timeout capability reason = %q", got)
	}
	legacyNATPMP := []byte{0, pcpResponseBit | pcpOpcodeAnnounce, 0, 1, 0, 0, 0, 0}
	err = validatePCPResponse(legacyNATPMP, pcpOpcodeAnnounce)
	if err == nil || pcpProbeReason(err) != "gateway returned a NAT-PMP v0 unsupported-version response to PCP v2" {
		t.Fatalf("legacy NAT-PMP response diagnosis = %v (%q)", err, pcpProbeReason(err))
	}
}

func TestPCPHonorsGatewayErrorLifetimeBeforeRetry(t *testing.T) {
	internalIP := netip.MustParseAddr("192.168.1.20")
	listener := Listener{Protocol: "tcp", InternalIP: internalIP, InternalPort: 5000}
	calls := 0
	gateway := &pcpGateway{internalIP: internalIP, exchange: func(_ context.Context, request []byte) ([]byte, error) {
		calls++
		response := make([]byte, pcpHeaderSize)
		response[0], response[1], response[3] = pcpVersion, pcpResponseBit|pcpOpcodeMap, 8
		binary.BigEndian.PutUint32(response[4:8], 60)
		_ = request
		return response, nil
	}}
	if _, err := gateway.Map(context.Background(), listener, time.Minute); err == nil {
		t.Fatal("PCP no-resources response was accepted")
	}
	if _, err := gateway.Map(context.Background(), listener, time.Minute); err == nil || pcpProbeReason(err) != "PCP gateway rejected the request: no mapping resources" {
		t.Fatalf("second PCP MAP error = %v, want same result without another request", err)
	}
	if calls != 1 {
		t.Fatalf("same PCP MAP was sent %d times before error lifetime elapsed", calls)
	}
}

func TestPCPRequestAndResponseValidation(t *testing.T) {
	clientIP := netip.MustParseAddr("10.0.0.9")
	announce := buildPCPCommonRequest(pcpOpcodeAnnounce, 0, clientIP)
	if len(announce) != pcpHeaderSize || announce[0] != pcpVersion || announce[1] != pcpOpcodeAnnounce || binary.BigEndian.Uint32(announce[4:8]) != 0 || !equalBytes(announce[8:24], pcpIPv4MappedAddress(clientIP)) {
		t.Fatalf("unexpected ANNOUNCE request: %x", announce)
	}
	response := make([]byte, pcpHeaderSize)
	response[0], response[1] = pcpVersion, pcpResponseBit|pcpOpcodeAnnounce
	if err := validatePCPResponse(response, pcpOpcodeAnnounce); err != nil {
		t.Fatalf("valid ANNOUNCE response rejected: %v", err)
	}
	if _, err := pcpProtocolNumber("icmp"); !errors.Is(err, ErrMappingRejected) {
		t.Fatalf("unsupported listener protocol error = %v", err)
	}
	if err := validatePCPOptions([]byte{1, 0, 0, 4, 1, 2, 3, 4}); err != nil {
		t.Fatalf("valid opaque PCP option rejected: %v", err)
	}
	if err := validatePCPOptions([]byte{1, 0, 0, 8, 1, 2, 3, 4}); err == nil {
		t.Fatal("truncated PCP option accepted")
	}
}

func makePCPMapResponse(request []byte, lifetime uint32, externalPort uint16, externalIP netip.Addr) []byte {
	response := make([]byte, pcpHeaderSize+pcpMapDataSize)
	response[0] = pcpVersion
	response[1] = pcpResponseBit | pcpOpcodeMap
	binary.BigEndian.PutUint32(response[4:8], lifetime)
	if len(request) >= pcpHeaderSize+pcpMapDataSize {
		copy(response[24:36], request[24:36])
		response[36] = request[36]
		copy(response[37:40], request[37:40])
		copy(response[40:42], request[40:42])
	}
	binary.BigEndian.PutUint16(response[42:44], externalPort)
	if externalIP.IsValid() {
		copy(response[44:60], pcpIPv4MappedAddress(externalIP))
	}
	return response
}

func TestUPnPVersionFallbackAndSharedCancellation(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelFirst), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var gateways []Gateway
			calls := 0
			result, reason := runUPnPDiscoveryAttempts(ctx, &gateways, []upnpDiscoveryAttempt{
				{service: "WANIPConnection v2", find: func(context.Context) (int, []error, error) {
					calls++
					if cancelFirst {
						cancel()
					}
					return 0, nil, nil
				}},
				{service: "WANIPConnection v1", find: func(context.Context) (int, []error, error) {
					calls++
					gateways = append(gateways, &testGateway{protocol: ProtocolUPnP})
					return 1, nil, nil
				}},
				{service: "WANPPPConnection v1", find: func(context.Context) (int, []error, error) { t.Fatal("unnecessary fallback"); return 0, nil, nil }},
			})
			if cancelFirst {
				if calls != 1 || len(result) != 0 || !strings.Contains(reason, "cancelled") {
					t.Fatalf("cancellation ignored: calls=%d reason=%s", calls, reason)
				}
			} else if calls != 2 || len(result) != 1 {
				t.Fatalf("IGD v1 fallback failed: %d %s", calls, reason)
			}
		})
	}
}
