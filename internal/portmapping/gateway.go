package portmapping

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/huin/goupnp/soap"
	natpmp "github.com/jackpal/go-nat-pmp"
	netroute "github.com/libp2p/go-netroute"
)

const upnpDescription = "PRNL Connect"

// DiscoverDefaultGateway detects the default IPv4 gateway, then probes the
// already-supported NAT-PMP and UPnP protocols. NAT-PMP is preferred, UPnP is
// retained as a fallback. PCP is not implemented by the current dependency
// set and is intentionally not attempted.
func DiscoverDefaultGateway(ctx context.Context) (Gateway, error) {
	router, err := netroute.New()
	if err != nil {
		return nil, ErrGatewayUnavailable
	}
	_, gatewayIP, sourceIP, err := router.Route(net.IPv4(1, 1, 1, 1))
	if err != nil || gatewayIP == nil || sourceIP == nil {
		return nil, ErrGatewayUnavailable
	}
	internalIP, ok := netip.AddrFromSlice(sourceIP)
	if !ok || !usableInternalIP(internalIP) {
		return nil, ErrGatewayUnavailable
	}
	var gateways []Gateway

	client := natpmp.NewClientWithTimeout(gatewayIP, 2*time.Second)
	if ctx.Err() == nil {
		if result, probeErr := client.GetExternalAddress(); probeErr == nil {
			ip := netip.AddrFrom4(result.ExternalIPAddress)
			if ip.IsValid() {
				gateways = append(gateways, &natPMPGateway{client: client, internalIP: internalIP, owned: make(map[string]struct{})})
			}
		}
	}

	if ctx.Err() == nil {
		if upnpGateways := discoverUPnPGateways(ctx, internalIP, gatewayIP); len(upnpGateways) > 0 {
			gateways = append(gateways, upnpGateways...)
		}
	}
	if len(gateways) == 0 {
		return nil, ErrGatewayUnavailable
	}
	return &automaticGateway{gateways: gateways, internalIP: internalIP}, nil
}

type automaticGateway struct {
	gateways   []Gateway
	internalIP netip.Addr
}

func (g *automaticGateway) Protocol() Protocol {
	if len(g.gateways) == 1 {
		return g.gateways[0].Protocol()
	}
	return "NAT-PMP / UPnP"
}

func (g *automaticGateway) InternalAddress() netip.Addr { return g.internalIP }

func (g *automaticGateway) Map(ctx context.Context, listener Listener, lifetime time.Duration) (Lease, error) {
	var lastErr error
	for _, gateway := range g.gateways {
		if ctx.Err() != nil {
			return Lease{}, ctx.Err()
		}
		lease, err := gateway.Map(ctx, listener, lifetime)
		if err == nil {
			lease.Protocol = gateway.Protocol()
			return lease, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrGatewayUnavailable
	}
	return Lease{}, lastErr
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

func discoverUPnPGateways(ctx context.Context, internalIP netip.Addr, defaultGateway net.IP) []Gateway {
	var result []Gateway
	if clients, _, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx); err == nil {
		for _, client := range clients {
			result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
		}
	}
	if len(result) == 0 && ctx.Err() == nil {
		if clients, _, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx); err == nil {
			for _, client := range clients {
				result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
			}
		}
	}
	if len(result) == 0 && ctx.Err() == nil {
		if clients, _, err := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
			for _, client := range clients {
				result = appendIfLocal(result, &upnpGateway{client: client, location: client.Location, internalIP: internalIP}, defaultGateway)
			}
		}
	}
	return result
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
