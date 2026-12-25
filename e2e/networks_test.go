// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// lan is the tenant's second evpn Network.
	lan = "e2e-lan"
	// lanRef refers to it.
	lanRef = "{apiGroup: evpn.ectobase.dev, kind: Network, name: " + lan + "}"
)

// testTwoNetworks: a Machine may have interfaces on several Networks.
//   - net-dual has one on vm-a's Network and one on lan. Each gets the address
//     of its own NetworkLease, and it reaches vm-a over the one and net-one,
//     which is on lan alone, over the other;
//   - deleting the two takes their taps off the hosts.
func testTwoNetworks(t *testing.T) {
	const one, dual = "net-one", "net-dual"
	before := tapCounts(t)
	apply(t, networkYAMLOf(lan, "10.21.0.0/24")+"---\n"+volumeYAML(one)+"---\n"+volumeYAML(dual))
	waitVolume(t, one+"-root")
	waitVolume(t, dual+"-root")
	onLAN := nic{harness.NetworkClass, lanRef}
	apply(t, machineManifest(one, "", true, onLAN)+"---\n"+
		machineManifest(dual, "", true, nic{harness.NetworkClass, evpnRef}, onLAN))

	m := waitMachine(t, one, 10*time.Minute, one+" to run", running())
	ipOne, _ := address(t, guest(t, one))

	d := waitMachine(t, dual, 10*time.Minute, dual+" to run", running())
	g := guest(t, dual)
	address(t, g) // the guest configures eth0 by itself
	run(t, g, "ip link set eth1 up && udhcpc -i eth1 -s /e2e-dhcp -n -q -t 10 -T 2 >/tmp/udhcpc1.log 2>&1", 2*time.Minute)
	got := map[string]bool{} // whichever device the runtime made first
	for _, dev := range []string{"eth0", "eth1"} {
		ip, _, ok := harness.GuestAddress(run(t, g, fmt.Sprintf("ip -4 -o addr show dev %s; cat /sys/class/net/%[1]s/address", dev), time.Minute))
		if !ok {
			t.Fatalf("%s has no address on %s", dual, dev)
		}
		got[ip] = true
	}
	want := map[string]bool{leaseOfInterface(t, d.Metadata.UID, "net0").Spec.IP: true, leaseOfInterface(t, d.Metadata.UID, "net1").Spec.IP: true}
	if !maps.Equal(got, want) {
		t.Fatalf("%s has the addresses %v, its NetworkLeases hold %v", dual, got, want)
	}
	ping(t, g, s.ipA)
	ping(t, g, ipOne)

	taps := maps.Clone(before)
	taps[m.Status.Host]++
	taps[d.Status.Host] += 2
	if now := tapCounts(t); !maps.Equal(now, taps) {
		t.Errorf("the hosts have the taps %v, want %v", now, taps)
	}

	deleteMachines(t, one, dual)
	kubectl(t, "-n", ns, "delete", harness.ResVolume, one+"-root", dual+"-root", "--wait=false")
	kubectl(t, "-n", ns, "delete", harness.ResNetwork, lan, "--timeout=5m")
	volumeGone(t, one+"-root")
	volumeGone(t, dual+"-root")
	eventually(t, 2*time.Minute, "the taps of the two to go", func() (bool, string, error) {
		now := tapCounts(t)
		return maps.Equal(now, before), fmt.Sprintf("%v, before %v", now, before), nil
	})
	waitMappings(t, 2)
}

// tapCounts is how many taps of the evpn agent each host has.
func tapCounts(t *testing.T) map[string]int {
	t.Helper()
	n := map[string]int{}
	for _, h := range harness.AllHosts() {
		n[h] = len(taps(t, h))
	}
	return n
}
