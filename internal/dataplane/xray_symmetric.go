package dataplane

import (
	"context"
	"net"
	"strconv"
)

// SymmetricXrayAdapter manages one Xray process with both local client and
// server inbounds. The optional destination port is restricted to loopback;
// zero leaves the server outbound fail-closed.
type SymmetricXrayAdapter struct {
	runtime  *XrayAdapter
	lifetime context.Context
	proxy    string
	server   string
}

// NewLocalSymmetric builds a synthetic, loopback-only client/server runtime.
// lifetime owns the Xray process after Start returns. A nonzero destination
// port is intended only for an explicitly supplied local test endpoint.
func NewLocalSymmetric(options LocalPairOptions, lifetime context.Context) (*SymmetricXrayAdapter, error) {
	if lifetime == nil {
		return nil, runtimeError(ErrorCanceled, "create runtime")
	}
	if options.LocalDestinationPort < 0 || options.LocalDestinationPort > 65535 {
		return nil, runtimeError(ErrorConfiguration, "create local runtime")
	}
	if err := applyTimeoutDefaults(&options); err != nil {
		return nil, runtimeError(ErrorConfiguration, "set runtime timeouts")
	}
	ports, err := reserveLoopbackPorts(2)
	if err != nil {
		return nil, runtimeError(ErrorConfiguration, "allocate local endpoints")
	}
	credential, err := randomUUID()
	if err != nil {
		return nil, runtimeError(ErrorConfiguration, "generate synthetic credential")
	}
	clientPort, serverPort := ports[0], ports[1]
	if clientPort == serverPort {
		return nil, runtimeError(ErrorConfiguration, "allocate distinct local endpoints")
	}

	clientTag, serverTag := "local-client", "local-server"
	clientOutbound, serverOutbound, blockOutbound := "synthetic-vless", "loopback-test-destination", "deny"
	config := xrayConfig{
		Log: xrayLog{LogLevel: "none"},
		Inbounds: []xrayInbound{
			{Tag: clientTag, Listen: "127.0.0.1", Port: clientPort, Protocol: "http", Settings: map[string]any{}},
			{Tag: serverTag, Listen: "127.0.0.1", Port: serverPort, Protocol: "vless", Settings: xrayVLESSInboundSettings{
				Users: []xrayInboundUser{{ID: credential}}, Decryption: "none",
			}, StreamSettings: &xrayStream{Method: "raw", Security: "none"}},
		},
		Outbounds: []xrayOutbound{
			{Tag: blockOutbound, Protocol: "blackhole", Settings: map[string]any{}},
			{Tag: clientOutbound, Protocol: "vless", Settings: xrayVLESSOutboundSettings{VNext: []xrayVNext{{
				Address: "127.0.0.1", Port: serverPort,
				Users: []xrayVUser{{ID: credential, Encryption: "none"}},
			}}}, StreamSettings: &xrayStream{Method: "raw", Security: "none"}},
			{Tag: serverOutbound, Protocol: "freedom", Settings: xrayFreedomSettings{}},
		},
	}
	config.Routing = &xrayRouting{Rules: []xrayRoutingRule{
		{Type: "field", InboundTag: []string{clientTag}, OutboundTag: clientOutbound},
	}}
	if options.LocalDestinationPort != 0 {
		config.Outbounds[2].Settings = xrayFreedomSettings{FinalRules: []xrayFreedomRule{{
			Action: "allow", Network: "tcp", Port: options.LocalDestinationPort, IP: []string{"127.0.0.1/32"},
		}}}
		config.Routing.Rules = append(config.Routing.Rules, xrayRoutingRule{
			Type: "field", InboundTag: []string{serverTag}, OutboundTag: serverOutbound,
		})
	}
	adapter := newXrayAdapter(options, config, net.JoinHostPort("127.0.0.1", strconv.Itoa(clientPort)))
	adapter.additionalReadyAddresses = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(serverPort))}
	return &SymmetricXrayAdapter{
		runtime: adapter, lifetime: lifetime,
		proxy:  net.JoinHostPort("127.0.0.1", strconv.Itoa(clientPort)),
		server: net.JoinHostPort("127.0.0.1", strconv.Itoa(serverPort)),
	}, nil
}

func (a *SymmetricXrayAdapter) Name() string { return "xray" }

func (a *SymmetricXrayAdapter) Capabilities() Capabilities {
	if a == nil || a.runtime == nil {
		return Capabilities{}
	}
	return a.runtime.Capabilities()
}

func (a *SymmetricXrayAdapter) Validate(ctx context.Context) error {
	if a == nil || a.runtime == nil {
		return runtimeError(ErrorConfiguration, "validate runtime")
	}
	return a.runtime.Validate(ctx)
}

func (a *SymmetricXrayAdapter) Start(ctx context.Context) error {
	if a == nil || a.runtime == nil || a.lifetime == nil {
		return runtimeError(ErrorCanceled, "start runtime")
	}
	return a.runtime.StartWithLifetime(ctx, a.lifetime)
}

func (a *SymmetricXrayAdapter) Stop(ctx context.Context) error {
	if a == nil || a.runtime == nil {
		return nil
	}
	return a.runtime.Stop(ctx)
}

func (a *SymmetricXrayAdapter) Snapshot() Snapshot {
	if a == nil || a.runtime == nil {
		return Snapshot{Adapter: "xray", State: StateStopped, Health: HealthUnknown}
	}
	return a.runtime.Snapshot()
}

// ProxyAddress is exposed for local synthetic integration checks only.
func (a *SymmetricXrayAdapter) ProxyAddress() string {
	if a == nil {
		return ""
	}
	return a.proxy
}

// ServerAddress is exposed for local synthetic integration checks only.
func (a *SymmetricXrayAdapter) ServerAddress() string {
	if a == nil {
		return ""
	}
	return a.server
}

// RuntimeInstances reports only whether this adapter still owns a child.
func (a *SymmetricXrayAdapter) RuntimeInstances() int {
	if a == nil || a.runtime == nil || !a.runtime.active() {
		return 0
	}
	return 1
}

var _ Adapter = (*SymmetricXrayAdapter)(nil)
