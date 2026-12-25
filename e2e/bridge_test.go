// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// lan is the tenant's BridgeNetwork on the hosts' bridge.
	lan = "lan"
	// lanRef refers to it.
	lanRef = "{apiGroup: bridge.ectobase.dev, kind: BridgeNetwork, name: " + lan + "}"
)

func bridgeNetworkYAML() string {
	return fmt.Sprintf(`apiVersion: bridge.ectobase.dev/v1alpha1
kind: BridgeNetwork
metadata:
  namespace: %s
  name: %s
spec:
  bridge: %s
`, ns, lan, harness.Bridge)
}

// testBridgeNetwork (M4 plan §6), a second network provider beside evpn:
//   - a Machine whose one interface is on the host's bridge boots, gets
//     its address from the DHCP server on that bridge (harness.CreateBridges)
//     and pings the bridge;
//   - a Machine with an evpn and a bridge interface uses both: vm-a over
//     the overlay, the bridge on the other;
//   - deleting them takes their taps off the hosts.
//
// The class requires host fencing (the default), which this provider does not
// have. That keeps nothing from starting: only a Machine whose host is lost waits.
func testBridgeNetwork(t *testing.T) {
	const one, dual = "br-one", "br-dual"
	apply(t, bridgeNetworkYAML()+"---\n"+volumeYAML(one)+"---\n"+volumeYAML(dual))
	bridge := nic{harness.BridgeClass, lanRef}
	waitVolume(t, one+"-root")
	waitVolume(t, dual+"-root")
	apply(t, machineManifest(one, "", true, bridge)+"---\n"+
		machineManifest(dual, "", true, nic{harness.NetworkClass, evpnRef}, bridge))

	m := waitMachine(t, one, 10*time.Minute, one+" to run", running())
	host := m.Status.Host
	g := guest(t, one)
	if ip, _ := address(t, g); !strings.HasPrefix(ip, harness.BridgeSubnet(host)) {
		t.Errorf("%s has %s; %s's bridge gives addresses in %s0/24", one, ip, host, harness.BridgeSubnet(host))
	}
	ping(t, g, harness.BridgeGateway(host))

	d := waitMachine(t, dual, 10*time.Minute, dual+" to run", running())
	gd := guest(t, dual)
	address(t, gd) // the guest configures eth0 by itself
	run(t, gd, "ip link set eth1 up && udhcpc -i eth1 -s /e2e-dhcp -n -q -t 10 -T 2 >/tmp/udhcpc1.log 2>&1", 2*time.Minute)
	ips := map[string]string{} // by device, whichever the runtime made first
	for _, dev := range []string{"eth0", "eth1"} {
		ip, _, ok := harness.GuestAddress(run(t, gd, fmt.Sprintf("ip -4 -o addr show dev %s; cat /sys/class/net/%[1]s/address", dev), time.Minute))
		if !ok {
			t.Fatalf("%s has no address on %s", dual, dev)
		}
		switch {
		case strings.HasPrefix(ip, harness.BridgeSubnet(d.Status.Host)):
			ips["bridge"] = ip
		case ip == leaseOf(t, d.Metadata.UID).Spec.IP:
			ips["evpn"] = ip
		default:
			t.Errorf("%s's %s has %s: neither its NetworkLease's nor one of %s's bridge", dual, dev, ip, d.Status.Host)
		}
	}
	if len(ips) != 2 {
		t.Fatalf("%s has the addresses %v, want one of evpn and one of the bridge", dual, ips)
	}
	ping(t, gd, s.ipA)
	ping(t, gd, harness.BridgeGateway(d.Status.Host))

	bridgeTaps := func(host string) (n int) {
		for _, l := range taps(t, host) {
			if strings.HasPrefix(l, "ebt") {
				n++
			}
		}
		return n
	}
	want := map[string]int{host: 1}
	want[d.Status.Host]++
	for h, n := range want {
		if got := bridgeTaps(h); got != n {
			t.Errorf("%s has %d taps of the bridge provider, want %d", h, got, n)
		}
	}

	deleteMachines(t, one, dual)
	kubectl(t, "-n", ns, "delete", harness.ResVolume, one+"-root", dual+"-root", "--wait=false")
	kubectl(t, "-n", ns, "delete", harness.ResBridgeNetwork, lan, "--timeout=1m")
	volumeGone(t, one+"-root")
	volumeGone(t, dual+"-root")
	eventually(t, 2*time.Minute, "the bridge provider's taps to go", func() (bool, string, error) {
		left := map[string]int{}
		for _, h := range harness.AllHosts() {
			if n := bridgeTaps(h); n > 0 {
				left[h] = n
			}
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
	waitMappings(t, 2)
}
