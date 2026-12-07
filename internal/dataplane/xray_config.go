package dataplane

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"time"
)

const RequiredXrayVersion = "26.11.9"

// LocalPairOptions selects the pinned executable and bounded local lifecycle
// deadlines for the synthetic loopback PoC.
type LocalPairOptions struct {
	ExecutablePath       string
	LocalDestinationPort int
	ValidateTimeout      time.Duration
	StartupTimeout       time.Duration
	ShutdownTimeout      time.Duration
}

// LocalPair builds two loopback-only Xray runtimes. The client has an HTTP
// proxy inbound and VLESS outbound; the server has a VLESS inbound and
// freedom outbound. Its credential and generated configs are private fields.
type LocalPair struct {
	client       *XrayAdapter
	server       *XrayAdapter
	proxyAddress string
	serverAddr   string
}

func (p *LocalPair) String() string {
	if p == nil {
		return "LocalPair{nil}"
	}
	return "LocalPair{credentials:redacted}"
}

func (p *LocalPair) ClientAdapter() *XrayAdapter {
	if p == nil {
		return nil
	}
	return p.client
}

func (p *LocalPair) ServerAdapter() *XrayAdapter {
	if p == nil {
		return nil
	}
	return p.server
}

func (p *LocalPair) ProxyAddress() string {
	if p == nil {
		return ""
	}
	return p.proxyAddress
}

func (p *LocalPair) ServerAddress() string {
	if p == nil {
		return ""
	}
	return p.serverAddr
}

type xrayConfig struct {
	Log       xrayLog        `json:"log"`
	Inbounds  []xrayInbound  `json:"inbounds"`
	Outbounds []xrayOutbound `json:"outbounds"`
	Routing   *xrayRouting   `json:"routing,omitempty"`
}

type xrayLog struct {
	LogLevel string `json:"loglevel"`
}

type xrayInbound struct {
	Tag            string      `json:"tag,omitempty"`
	Listen         string      `json:"listen"`
	Port           int         `json:"port"`
	Protocol       string      `json:"protocol"`
	Settings       any         `json:"settings"`
	StreamSettings *xrayStream `json:"streamSettings,omitempty"`
}

type xrayRouting struct {
	Rules []xrayRoutingRule `json:"rules"`
}

type xrayRoutingRule struct {
	Type        string   `json:"type"`
	InboundTag  []string `json:"inboundTag,omitempty"`
	IP          []string `json:"ip,omitempty"`
	Port        string   `json:"port,omitempty"`
	OutboundTag string   `json:"outboundTag"`
}

type xrayStream struct {
	Method   string `json:"method"`
	Security string `json:"security"`
}

type xrayOutbound struct {
	Tag            string      `json:"tag,omitempty"`
	Protocol       string      `json:"protocol"`
	Settings       any         `json:"settings,omitempty"`
	StreamSettings *xrayStream `json:"streamSettings,omitempty"`
}

type xrayVNext struct {
	Address string      `json:"address"`
	Port    int         `json:"port"`
	Users   []xrayVUser `json:"users"`
}

type xrayVUser struct {
	ID         string `json:"id"`
	Encryption string `json:"encryption"`
}

type xrayInboundUser struct {
	ID string `json:"id"`
}

type xrayVLESSOutboundSettings struct {
	VNext []xrayVNext `json:"vnext"`
}

type xrayVLESSInboundSettings struct {
	Users      []xrayInboundUser `json:"users"`
	Decryption string            `json:"decryption"`
}

type xrayFreedomSettings struct {
	FinalRules []xrayFreedomRule `json:"finalRules"`
}

type xrayFreedomRule struct {
	Action  string   `json:"action"`
	Network string   `json:"network"`
	Port    int      `json:"port"`
	IP      []string `json:"ip"`
}

func NewLocalPair(options LocalPairOptions) (*LocalPair, error) {
	if options.LocalDestinationPort < 1 || options.LocalDestinationPort > 65535 {
		return nil, fmt.Errorf("a valid local destination port is required")
	}
	if err := applyTimeoutDefaults(&options); err != nil {
		return nil, err
	}
	ports, err := reserveLoopbackPorts(2)
	if err != nil {
		return nil, err
	}
	credential, err := randomUUID()
	if err != nil {
		return nil, fmt.Errorf("generate temporary test credential")
	}
	clientPort, serverPort := ports[0], ports[1]
	if clientPort == serverPort {
		return nil, fmt.Errorf("automatic loopback port allocation returned a duplicate")
	}
	serverUser := xrayVUser{ID: credential, Encryption: "none"}
	clientConfig := xrayConfig{
		Log: xrayLog{LogLevel: "none"},
		Inbounds: []xrayInbound{{
			Listen:   "127.0.0.1",
			Port:     clientPort,
			Protocol: "http",
			Settings: map[string]any{},
		}},
		Outbounds: []xrayOutbound{{
			Tag:      "poc-vless",
			Protocol: "vless",
			Settings: xrayVLESSOutboundSettings{VNext: []xrayVNext{{
				Address: "127.0.0.1",
				Port:    serverPort,
				Users:   []xrayVUser{serverUser},
			}}},
			StreamSettings: &xrayStream{Method: "raw", Security: "none"},
		}},
	}
	serverConfig := xrayConfig{
		Log: xrayLog{LogLevel: "none"},
		Inbounds: []xrayInbound{{
			Listen:   "127.0.0.1",
			Port:     serverPort,
			Protocol: "vless",
			Settings: xrayVLESSInboundSettings{
				Users:      []xrayInboundUser{{ID: credential}},
				Decryption: "none",
			},
			StreamSettings: &xrayStream{Method: "raw", Security: "none"},
		}},
		Outbounds: []xrayOutbound{{
			Tag:      "poc-freedom",
			Protocol: "freedom",
			Settings: xrayFreedomSettings{FinalRules: []xrayFreedomRule{{
				Action:  "allow",
				Network: "tcp",
				Port:    options.LocalDestinationPort,
				IP:      []string{"127.0.0.1/32"},
			}}},
		}},
	}
	clientAdapter := newXrayAdapter(options, clientConfig, net.JoinHostPort("127.0.0.1", strconv.Itoa(clientPort)))
	serverAdapter := newXrayAdapter(options, serverConfig, net.JoinHostPort("127.0.0.1", strconv.Itoa(serverPort)))
	return &LocalPair{
		client:       clientAdapter,
		server:       serverAdapter,
		proxyAddress: net.JoinHostPort("127.0.0.1", strconv.Itoa(clientPort)),
		serverAddr:   net.JoinHostPort("127.0.0.1", strconv.Itoa(serverPort)),
	}, nil
}

func applyTimeoutDefaults(options *LocalPairOptions) error {
	if options.ValidateTimeout == 0 {
		options.ValidateTimeout = 5 * time.Second
	}
	if options.StartupTimeout == 0 {
		options.StartupTimeout = 5 * time.Second
	}
	if options.ShutdownTimeout == 0 {
		options.ShutdownTimeout = 2 * time.Second
	}
	if options.ValidateTimeout < 0 || options.StartupTimeout < 0 || options.ShutdownTimeout < 0 {
		return fmt.Errorf("Xray lifecycle timeouts must be positive")
	}
	if options.ValidateTimeout == 0 || options.StartupTimeout == 0 || options.ShutdownTimeout == 0 {
		return fmt.Errorf("Xray lifecycle timeouts must be positive")
	}
	return nil
}

func reserveLoopbackPorts(count int) ([]int, error) {
	listeners := make([]net.Listener, 0, count)
	ports := make([]int, 0, count)
	for i := 0; i < count; i++ {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("reserve automatic loopback port")
		}
		listeners = append(listeners, listener)
		ports = append(ports, listener.Addr().(*net.TCPAddr).Port)
	}
	var closeFailed bool
	for _, listener := range listeners {
		if err := listener.Close(); err != nil {
			closeFailed = true
		}
	}
	if closeFailed {
		return nil, fmt.Errorf("release temporary port reservation")
	}
	return ports, nil
}

func randomUUID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16]), nil
}

func marshalConfig(config xrayConfig) ([]byte, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode generated Xray config")
	}
	return data, nil
}
