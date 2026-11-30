package node

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNetworkChangeMonitorDebouncesAddressAndRouteChanges(t *testing.T) {
	current := testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24", "fd00::20/64"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	initial, err := monitor.Poll(context.Background(), base)
	if err != nil || initial == nil || !initial.initial || initial.status.Generation != 1 {
		t.Fatalf("initial snapshot = %+v, err=%v", initial, err)
	}

	// A changed IPv6 address needs two stable snapshots before invalidating data.
	current = testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24", "fd00::21/64"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	if change, err := monitor.Poll(context.Background(), base.Add(10*time.Second)); err != nil || change != nil {
		t.Fatalf("first changed sample should be pending: change=%+v err=%v", change, err)
	}
	change, err := monitor.Poll(context.Background(), base.Add(12*time.Second))
	if err != nil || change == nil || change.status.Generation != 2 || change.status.ChangeReason != "interface-address-changed" || !change.status.ChangeConfirmed {
		t.Fatalf("stable address change = %+v, err=%v", change, err)
	}
	if change, err := monitor.Poll(context.Background(), base.Add(22*time.Second)); err != nil || change != nil {
		t.Fatalf("unchanged snapshot emitted duplicate event: change=%+v err=%v", change, err)
	}

	current = testLocalNetworkSnapshot("route-selected", "ethernet", []string{"192.168.10.20/24", "fd00::21/64"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "ethernet"})
	if change, err := monitor.Poll(context.Background(), base.Add(32*time.Second)); err != nil || change != nil {
		t.Fatalf("first route sample should be pending: change=%+v err=%v", change, err)
	}
	change, err = monitor.Poll(context.Background(), base.Add(34*time.Second))
	if err != nil || change == nil || change.status.Generation != 3 || change.status.ChangeReason != "default-path-changed" {
		t.Fatalf("default path change = %+v, err=%v", change, err)
	}
}

func TestNetworkChangeMonitorReportsIPv4AndIPv6RoutesIndependently(t *testing.T) {
	current := testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24", "fd00::20/64"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	initial, err := monitor.Poll(context.Background(), base)
	if err != nil || initial == nil || initial.status.IPv4Route != "selected" || initial.status.IPv6Route != "not selected" {
		t.Fatalf("initial per-family route state = %+v, err=%v", initial, err)
	}

	current.routes = append(current.routes, networkRouteSnapshot{family: "ipv6", sourceIP: "fd00::20", interfaceID: "wifi"})
	if change, err := monitor.Poll(context.Background(), base.Add(10*time.Second)); err != nil || change != nil {
		t.Fatalf("first IPv6 route sample should be pending: change=%+v err=%v", change, err)
	}
	change, err := monitor.Poll(context.Background(), base.Add(12*time.Second))
	if err != nil || change == nil || change.status.IPv4Route != "selected" || change.status.IPv6Route != "selected" {
		t.Fatalf("IPv6 route appearance = %+v, err=%v", change, err)
	}

	current.routes = current.routes[:1]
	if change, err := monitor.Poll(context.Background(), base.Add(22*time.Second)); err != nil || change != nil {
		t.Fatalf("first IPv6 route-loss sample should be pending: change=%+v err=%v", change, err)
	}
	change, err = monitor.Poll(context.Background(), base.Add(24*time.Second))
	if err != nil || change == nil || change.status.IPv4Route != "selected" || change.status.IPv6Route != "not selected" {
		t.Fatalf("IPv6 route loss = %+v, err=%v", change, err)
	}
}

func TestNetworkMonitorExposesOnlyObservedLocalULAPrefixes(t *testing.T) {
	snapshot := testLocalNetworkSnapshot("route-selected", "wifi", []string{"fd12:3456:789a::20/64", "fe80::20/64", "2001:db8::20/64"}, nil)
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return snapshot, nil })
	if _, err := monitor.Poll(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	prefixes := monitor.LocalIPv6Prefixes()
	if len(prefixes) != 1 || prefixes[0].String() != "fd12:3456:789a::/64" {
		t.Fatalf("local ULA prefixes = %v, want only fd12:3456:789a::/64", prefixes)
	}
}

func TestNetworkChangeMonitorDropsTransientChanges(t *testing.T) {
	current := testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := monitor.Poll(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	current = testLocalNetworkSnapshot("route-not-selected", "wifi", []string{"192.168.10.20/24"}, nil)
	if change, err := monitor.Poll(context.Background(), base.Add(10*time.Second)); err != nil || change != nil {
		t.Fatalf("transient sample should be pending: change=%+v err=%v", change, err)
	}
	current = testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	if change, err := monitor.Poll(context.Background(), base.Add(12*time.Second)); err != nil || change != nil {
		t.Fatalf("reverted transient sample changed generation: change=%+v err=%v", change, err)
	}
	if status := monitor.Snapshot(); status.Generation != 1 || !status.LastChange.IsZero() {
		t.Fatalf("transient change altered network generation: %+v", status)
	}
}

func TestNetworkChangeMonitorDetectsRouteLossAndLongPause(t *testing.T) {
	current := testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := monitor.Poll(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	current = testLocalNetworkSnapshot("route-not-selected", "wifi", []string{"192.168.10.20/24"}, nil)
	if _, err := monitor.Poll(context.Background(), base.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	change, err := monitor.Poll(context.Background(), base.Add(12*time.Second))
	if err != nil || change == nil || change.status.ChangeReason != "local-route-lost" || change.status.Generation != 2 {
		t.Fatalf("route loss = %+v, err=%v", change, err)
	}
	current = testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	if change, err := monitor.Poll(context.Background(), base.Add(22*time.Second)); err != nil || change != nil {
		t.Fatalf("first restored route sample should be pending: change=%+v err=%v", change, err)
	}
	change, err = monitor.Poll(context.Background(), base.Add(24*time.Second))
	if err != nil || change == nil || change.status.ChangeReason != "local-route-restored" || change.status.Generation != 3 {
		t.Fatalf("route restoration = %+v, err=%v", change, err)
	}
	change, err = monitor.Poll(context.Background(), base.Add(3*time.Minute))
	if err != nil || change == nil || change.status.ChangeConfirmed || change.status.Generation != 4 || change.status.ChangeReason != "long-pause-recheck (possible suspend/resume or clock adjustment)" {
		t.Fatalf("long pause recheck = %+v, err=%v", change, err)
	}
}

func TestNetworkChangeAfterLongPauseRetainsResumeContextAcrossDebounce(t *testing.T) {
	current := testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.20/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.20", interfaceID: "wifi"})
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := monitor.Poll(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	current = testLocalNetworkSnapshot("route-selected", "wifi", []string{"192.168.10.21/24"}, &networkRouteSnapshot{family: "ipv4", sourceIP: "192.168.10.21", interfaceID: "wifi"})
	if change, err := monitor.Poll(context.Background(), base.Add(2*time.Minute)); err != nil || change != nil {
		t.Fatalf("changed sample after a long pause should be pending: change=%+v err=%v", change, err)
	}
	change, err := monitor.Poll(context.Background(), base.Add(2*time.Minute+10*time.Second))
	if err != nil || change == nil || !change.status.ChangeConfirmed || !strings.HasSuffix(change.status.ChangeReason, "(after long pause)") {
		t.Fatalf("change after long pause lost its context: change=%+v err=%v", change, err)
	}
}

func TestNetworkChangeMonitorReportsInterfaceChanges(t *testing.T) {
	current := testLocalNetworkSnapshot("route-not-selected", "wifi", []string{"192.168.10.20/24"}, nil)
	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) { return current, nil })
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := monitor.Poll(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	current.interfaces = append(current.interfaces, networkInterfaceSnapshot{id: "ethernet", up: true, addresses: []string{"10.0.0.12/24"}})
	if change, err := monitor.Poll(context.Background(), base.Add(10*time.Second)); err != nil || change != nil {
		t.Fatalf("new interface sample should be pending: change=%+v err=%v", change, err)
	}
	change, err := monitor.Poll(context.Background(), base.Add(12*time.Second))
	if err != nil || change == nil || change.status.ChangeReason != "interface-added" {
		t.Fatalf("interface addition = %+v, err=%v", change, err)
	}
	current.interfaces = current.interfaces[:1]
	if change, err := monitor.Poll(context.Background(), base.Add(22*time.Second)); err != nil || change != nil {
		t.Fatalf("removed interface sample should be pending: change=%+v err=%v", change, err)
	}
	change, err = monitor.Poll(context.Background(), base.Add(24*time.Second))
	if err != nil || change == nil || change.status.ChangeReason != "interface-removed" {
		t.Fatalf("interface removal = %+v, err=%v", change, err)
	}
}

func TestVirtualInterfaceNamesAreExcludedUnlessTheySupplyTheSelectedRoute(t *testing.T) {
	for _, name := range []string{"docker0", "br-1234", "veth7", "wlan0", "enp4s0"} {
		wantVirtual := name != "wlan0" && name != "enp4s0"
		if got := isVirtualNetworkInterface(name); got != wantVirtual {
			t.Errorf("isVirtualNetworkInterface(%q) = %t, want %t", name, got, wantVirtual)
		}
	}
}

func testLocalNetworkSnapshot(state, ifaceID string, addresses []string, route *networkRouteSnapshot) localNetworkSnapshot {
	snapshot := localNetworkSnapshot{state: state}
	if ifaceID != "" {
		snapshot.interfaces = []networkInterfaceSnapshot{{id: ifaceID, up: true, addresses: addresses}}
		for _, address := range addresses {
			if i := strings.IndexByte(address, '/'); i >= 0 {
				snapshot.localIPs = append(snapshot.localIPs, address[:i])
			}
		}
	}
	if route != nil {
		snapshot.routes = []networkRouteSnapshot{*route}
	}
	return snapshot
}
