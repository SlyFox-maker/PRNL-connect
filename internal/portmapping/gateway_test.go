package portmapping

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"testing"
	"time"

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
