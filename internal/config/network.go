package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

const (
	NetworkSchemaVersion  = 1
	NetworkID             = "pornaul-main"
	DHTProtocolPrefix     = "/pornaul"
	DiscoveryNamespace    = "pornaul-v0.2"
	ControlProtocol       = "/pornaul/control/1.0.0"
	maxNetworkConfigSize  = 64 << 10
	maxNetworkEntryPoints = 32
)

// NetworkConfig is a portable invitation. It intentionally has no identity,
// secrets, machine paths, or local diagnostic options.
type NetworkConfig struct {
	SchemaVersion      int      `json:"schema_version"`
	NetworkID          string   `json:"network_id"`
	DHTProtocolPrefix  string   `json:"dht_protocol_prefix"`
	DiscoveryNamespace string   `json:"discovery_namespace"`
	ControlProtocols   []string `json:"control_protocols"`
	EntryPoints        []string `json:"entry_points"`
}

func DefaultNetworkConfig(entryPoints []string) NetworkConfig {
	return NetworkConfig{
		SchemaVersion: NetworkSchemaVersion, NetworkID: NetworkID,
		DHTProtocolPrefix: DHTProtocolPrefix, DiscoveryNamespace: DiscoveryNamespace,
		ControlProtocols: []string{ControlProtocol}, EntryPoints: slices.Clone(entryPoints),
	}
}

// FilterPortableEntryPoints removes local-only endpoints and invalid hints.
// Private LAN addresses are retained for intentionally shared LAN invitations.
func FilterPortableEntryPoints(points []string) []string {
	result := make([]string, 0, len(points))
	for _, raw := range points {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || len(info.Addrs) == 0 {
			continue
		}
		usable := false
		for _, base := range info.Addrs {
			if validPortableAddress(base) {
				usable = true
				break
			}
		}
		if !usable {
			continue
		}
		if !slices.Contains(result, raw) && len(result) < maxNetworkEntryPoints {
			result = append(result, raw)
		}
	}
	return result
}

// Validate rejects unsupported network namespaces and malformed entry points.
func (c NetworkConfig) Validate() error {
	if c.SchemaVersion != NetworkSchemaVersion {
		return fmt.Errorf("unsupported network configuration schema %d", c.SchemaVersion)
	}
	if c.NetworkID != NetworkID || c.DHTProtocolPrefix != DHTProtocolPrefix || c.DiscoveryNamespace != DiscoveryNamespace {
		return errors.New("network configuration belongs to an incompatible Pornaul network")
	}
	if len(c.ControlProtocols) != 1 || c.ControlProtocols[0] != ControlProtocol {
		return errors.New("network configuration uses an unsupported Control Protocol")
	}
	if len(c.EntryPoints) == 0 {
		return errors.New("network configuration must contain at least one entry point")
	}
	if len(c.EntryPoints) > maxNetworkEntryPoints {
		return fmt.Errorf("network configuration has more than %d entry points", maxNetworkEntryPoints)
	}
	seen := make(map[string]struct{}, len(c.EntryPoints))
	for _, raw := range c.EntryPoints {
		if len(raw) > 1024 || strings.TrimSpace(raw) != raw {
			return errors.New("network configuration contains an invalid entry point")
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return fmt.Errorf("parse entry point: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || len(info.Addrs) == 0 {
			return errors.New("each entry point must be a full multiaddress ending in /p2p/<peer-id>")
		}
		usable := false
		for _, base := range info.Addrs {
			if validPortableAddress(base) {
				usable = true
				break
			}
		}
		if !usable {
			return errors.New("entry point must contain a non-local IP address and a nonzero TCP or UDP port")
		}
		if _, ok := seen[raw]; ok {
			return errors.New("network configuration contains a duplicate entry point")
		}
		seen[raw] = struct{}{}
	}
	return nil
}

func validPortableAddress(address multiaddr.Multiaddr) bool {
	var rawIP string
	if value, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		rawIP = value
	} else if value, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		rawIP = value
	} else {
		return false
	}
	ip, err := netip.ParseAddr(rawIP)
	if err != nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false
	}
	port, err := address.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		port, err = address.ValueForProtocol(multiaddr.P_UDP)
	}
	if err != nil {
		return false
	}
	// Pornaul currently supports TCP and QUIC v1. A plain UDP endpoint is not
	// a libp2p transport address and would otherwise be accepted as an entry
	// point that can never be dialed by this application.
	if _, tcpErr := address.ValueForProtocol(multiaddr.P_TCP); tcpErr != nil {
		if _, quicErr := address.ValueForProtocol(multiaddr.P_QUIC_V1); quicErr != nil {
			return false
		}
	}
	number, err := strconv.Atoi(port)
	return err == nil && number > 0 && number <= 65535
}

func ReadNetworkConfig(path string) (NetworkConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return NetworkConfig{}, fmt.Errorf("open network configuration: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxNetworkConfigSize+1))
	if err != nil {
		return NetworkConfig{}, fmt.Errorf("read network configuration: %w", err)
	}
	if len(data) > maxNetworkConfigSize {
		return NetworkConfig{}, errors.New("network configuration exceeds 64 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var config NetworkConfig
	if err := decoder.Decode(&config); err != nil {
		return NetworkConfig{}, fmt.Errorf("decode network configuration: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return NetworkConfig{}, errors.New("network configuration must contain one JSON object")
	}
	if err := config.Validate(); err != nil {
		return NetworkConfig{}, err
	}
	return config, nil
}

// WriteNetworkConfig creates a portable invitation without replacing an
// existing file, so an accidental export cannot overwrite another invitation.
func WriteNetworkConfig(path string, config NetworkConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode network configuration: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create network configuration directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create network configuration: %w", err)
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write network configuration: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("sync network configuration: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close network configuration: %w", err)
	}
	return nil
}

func NetworkConfigPath() (string, error) { return NetworkConfigPathFor("") }

func NetworkConfigPathFor(profile string) (string, error) {
	var dir string
	if profile == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate user configuration directory: %w", err)
		}
		dir = filepath.Join(base, "pornaul")
	} else {
		var err error
		dir, err = ProfileDir(profile)
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "network.json"), nil
}

// DiscoverNetworkConfig searches only documented application locations.
func DiscoverNetworkConfig(executable, workingDirectory, profile string) (string, bool, error) {
	paths := make([]string, 0, 4)
	if profile != "" {
		path, err := NetworkConfigPathFor(profile)
		if err != nil {
			return "", false, err
		}
		paths = append(paths, path)
	}
	path, err := NetworkConfigPath()
	if err != nil {
		return "", false, err
	}
	paths = append(paths, path)
	if executable != "" {
		paths = append(paths, filepath.Join(filepath.Dir(executable), "network.json"))
	}
	if workingDirectory != "" {
		paths = append(paths, filepath.Join(workingDirectory, "network.json"))
	}
	seen := make(map[string]struct{}, len(paths))
	for _, candidate := range paths {
		clean := filepath.Clean(candidate)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		if _, err := os.Stat(clean); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", false, fmt.Errorf("inspect network configuration %q: %w", clean, err)
		}
		if _, err := ReadNetworkConfig(clean); err != nil {
			return clean, true, err
		}
		return clean, true, nil
	}
	return "", false, nil
}
