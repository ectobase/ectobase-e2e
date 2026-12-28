// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"net/netip"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// The VPC of the scenarios here, and its Subnet with the range of vm-l and vm-p.
const (
	vpc         = "e2e-vpc"
	subnet      = "e2e-subnet"
	subnetRange = "10.30.0.0/24"

	ovnYAML = `apiVersion: ovn.ectobase.dev/v1alpha1
kind: VPC
metadata: {namespace: ` + ns + `, name: ` + vpc + `}
---
apiVersion: ovn.ectobase.dev/v1alpha1
kind: Subnet
metadata: {namespace: ` + ns + `, name: ` + subnet + `}
spec: {vpcRef: {name: ` + vpc + `}, ipv4: ` + subnetRange + `}
`
	subnetRef = "{apiGroup: ovn.ectobase.dev, kind: Subnet, name: " + subnet + "}"
)

// TestOVN is the network provider OVN with real guests and disks of Ceph: two VMs of a
// tenant in one VPC, on two hosts, and the moves of one of them. It is not part of the
// default suite, whose network is evpn's, and needs an environment made with OVN and live
// migration (make e2e-ovn, harness.OVNEnv).
func TestOVN(t *testing.T) {
	if !env.OVN || !env.LiveMigration {
		t.Fatalf("OVN is %v and live migration %v in this environment; %s=1 %s=1 make one with both (make e2e-ovn)", env.OVN, env.LiveMigration, harness.OVNEnv, harness.LiveMigrationEnv)
	}
	runScenarios(t, []scenario{
		{"OVN", testOVN},
		{"OVNLiveMigration", testOVNLive},
		{"OVNLiveMigrationBetweenCells", func(t *testing.T) { liveBetweenCells(t, "ovn-live-migration-between-cells") }},
		{"Cleanup", testOVNCleanup},
	})
}

// testOVN: vm-l on cell-a and vm-p on cell-b, on one Subnet, reach each other. Then vm-l
// moves offline to cell-a's other host, and:
//   - it keeps its address and its MAC;
//   - the two reach each other again;
//   - its device on the old host goes.
func testOVN(t *testing.T) {
	apply(t, ovnYAML)
	kubectl(t, "-n", ns, "wait", "--for=condition=Ready", "--timeout=2m", harness.ResVPC+"/"+vpc, harness.ResSubnet+"/"+subnet)
	apply(t, volumeYAML(vmL)+"---\n"+volumeYAML(vmP))
	waitVolume(t, vmL+"-root")
	waitVolume(t, vmP+"-root")
	onSubnet := nic{harness.OVNClass, subnetRef}
	apply(t, machineManifest(vmL, harness.CellA.Name, onSubnet)+"---\n"+machineManifest(vmP, harness.CellB.Name, onSubnet))
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	waitMachine(t, vmP, 10*time.Minute, vmP+" to run on cell-b", running(cellHosts(t, harness.CellB.Name)...))

	l, p := guest(t, vmL), guest(t, vmP)
	ip, mac := address(t, l)
	peer, _ := address(t, p)
	for _, a := range []string{ip, peer} {
		if addr, err := netip.ParseAddr(a); err != nil || !netip.MustParsePrefix(subnetRange).Contains(addr) {
			t.Errorf("a VM has the address %q, which is not of %s", a, subnetRange)
		}
	}
	ping(t, l, peer)
	ping(t, p, ip)

	moveWithin(t, vmL)
	moved := guest(t, vmL)
	if gotIP, gotMAC := address(t, moved); gotIP != ip || gotMAC != mac {
		t.Errorf("after the move %s has %s and %s, want %s and %s", vmL, gotIP, gotMAC, ip, mac)
	}
	ping(t, moved, peer)
	ping(t, p, ip)
	instanceGone(t, m.Status.Host, l.ID, 5*time.Minute)
	hostIsEmpty(t, m.Status.Host)
}

// testOVNLive: the host of vm-l is drained, and it moves live to cell-a's other host. All
// that testLiveMigration names holds with OVN too.
func testOVNLive(t *testing.T) {
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	undrain := func() {}
	withinCell = movesLive(t, m, otherCellAHost(t, m.Status.Host), "ovn-live-migration", func() { undrain = drainHost(t, m.Status.Host) })
	undrain()
}

// testOVNCleanup is cleanup, and of OVN: the interfaces that it made for the VMs go with
// them, and then the Subnet and the VPC can go.
func testOVNCleanup(t *testing.T) {
	cleanup(t, vmL, vmP)
	gone(t, central, harness.ResNetworkInterface, 5*time.Minute)
	kubectl(t, "-n", ns, "delete", harness.ResSubnet+"/"+subnet, harness.ResVPC+"/"+vpc, "--wait=false")
	gone(t, central, harness.ResSubnet, 5*time.Minute)
	gone(t, central, harness.ResVPC, 5*time.Minute)
}
