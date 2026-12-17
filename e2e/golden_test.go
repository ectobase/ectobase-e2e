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

// testGoldenPath (spec §4.1): the tenant makes an evpn Network and two Ceph
// Volumes imported from the guest artifact (with its pull Secret), then
// vm-a, which runs on a pool-a host with the DHCP address its NetworkLease
// holds; vm-b runs on the other pool-a host and pings vm-a; data written
// to vm-a's disk survives a power-off and power-on (a new boot id proves
// that the guest rebooted).
func testGoldenPath(t *testing.T) {
	apply(t, networkYAML())
	eventually(t, 3*time.Minute, "the Network to be Ready", func() (bool, string, error) {
		var n harness.Network
		if err := env.Get(ctx, central, &n, "-n", ns, harness.ResNetwork, network); err != nil {
			return false, "", err
		}
		return harness.IsTrue(n.Status.Conditions, "Ready"), fmt.Sprintf("%+v", n.Status), nil
	})

	apply(t, volumeYAML(vmA)+"---\n"+volumeYAML(vmB))
	for _, v := range []string{vmA + "-root", vmB + "-root"} {
		eventually(t, 10*time.Minute, "the Volume "+v+" to be imported", func() (bool, string, error) {
			var vol harness.Volume
			if err := env.Get(ctx, central, &vol, "-n", ns, harness.ResVolume, v); err != nil {
				return false, "", err
			}
			if vol.Status.Phase == "Failed" {
				t.Fatalf("the Volume %s failed: %+v", v, vol.Status.Conditions)
			}
			return vol.Status.Phase == "Available", fmt.Sprintf("%+v", vol.Status), nil
		})
	}

	apply(t, machineYAML(vmA))
	a := waitMachine(t, vmA, 10*time.Minute, "vm-a to run on pool-a", running(poolHosts(t, "pool-a")...))
	gA := guest(t, vmA)
	s.ipA, s.macA = address(t, gA)
	lease := leaseOf(t, a.Metadata.UID)
	if lease.Spec.IP != s.ipA || !strings.EqualFold(lease.Spec.MAC, s.macA) {
		t.Fatalf("vm-a has %s and %s; its NetworkLease holds %s and %s", s.ipA, s.macA, lease.Spec.IP, lease.Spec.MAC)
	}
	t.Logf("vm-a runs on %s at epoch %d with %s (%s)", a.Status.Host, a.Status.Epoch, s.ipA, s.macA)

	apply(t, machineYAML(vmB))
	b := waitMachine(t, vmB, 10*time.Minute, "vm-b to run on pool-a", running(poolHosts(t, "pool-a")...))
	if b.Status.Host == a.Status.Host {
		to := otherPoolAHost(t, a.Status.Host)
		t.Logf("vm-b landed on vm-a's host %s; moving it to %s", b.Status.Host, to)
		requestMigration(t, vmB, b.Status.Epoch, "Live", to, "")
		b = waitMigrated(t, vmB, b.Status.Epoch, to)
	}
	gB := guest(t, vmB)
	s.ipB, _ = address(t, gB)
	if s.ipB == s.ipA {
		t.Fatalf("vm-a and vm-b share %s", s.ipA)
	}
	t.Logf("vm-b runs on %s with %s", b.Status.Host, s.ipB)
	ping(t, gB, s.ipA)

	boot := bootID(t, gA)
	s.dataHash = writeData(t, gA)
	setPower(t, vmA, "Off")
	waitMachine(t, vmA, 5*time.Minute, "vm-a to stop", func(m harness.Machine) (bool, error) {
		return m.Status.State == "Stopped", nil
	})
	setPower(t, vmA, "On")
	waitMachine(t, vmA, 5*time.Minute, "vm-a to run again", running(a.Status.Host))
	gA = guest(t, vmA)
	if id := bootID(t, gA); id == boot {
		t.Fatalf("vm-a kept its boot id %s across the power cycle: it never rebooted", boot)
	}
	if ip, mac := address(t, gA); ip != s.ipA || mac != s.macA {
		t.Fatalf("after the power cycle vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, gA); got != s.dataHash {
		t.Fatalf("after the power cycle vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
}
