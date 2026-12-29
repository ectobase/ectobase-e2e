// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"net/netip"
	"strings"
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

	// A VM in closedGroup gets nothing but pings of the VMs in pingGroup.
	pingGroup, closedGroup = "e2e-ping", "e2e-closed"
	groupsYAML             = `apiVersion: ovn.ectobase.dev/v1alpha1
kind: SecurityGroup
metadata: {namespace: ` + ns + `, name: ` + pingGroup + `}
spec: {vpcRef: {name: ` + vpc + `}, ingress: [{from: {prefix: ` + subnetRange + `}}]}
---
apiVersion: ovn.ectobase.dev/v1alpha1
kind: SecurityGroup
metadata: {namespace: ` + ns + `, name: ` + closedGroup + `}
spec: {vpcRef: {name: ` + vpc + `}, ingress: [{from: {group: {name: ` + pingGroup + `}}, ports: [{protocol: ICMP}]}]}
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
//
// Before the move vm-l gets a security group that lets only the pings of vm-p in, which it
// keeps over all moves here and below.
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

	apply(t, groupsYAML)
	kubectl(t, "-n", ns, "wait", "--for=condition=Ready", "--timeout=2m", harness.ResSecurityGroup+"/"+pingGroup, harness.ResSecurityGroup+"/"+closedGroup)
	inGroup(t, vmL, closedGroup)
	noPing(t, p, ip)
	inGroup(t, vmP, pingGroup)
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
	kubectl(t, "-n", ns, "delete", harness.ResSecurityGroup+"/"+pingGroup, harness.ResSecurityGroup+"/"+closedGroup, "--timeout=2m")
	kubectl(t, "-n", ns, "delete", harness.ResSubnet+"/"+subnet, harness.ResVPC+"/"+vpc, "--wait=false")
	gone(t, central, harness.ResSubnet, 5*time.Minute)
	gone(t, central, harness.ResVPC, 5*time.Minute)
}

// inGroup gives the interface of a VM that runs a security group, in place of those that it has.
func inGroup(t *testing.T, name, group string) {
	t.Helper()
	nic := ""
	for l := range strings.Lines(kubectl(t, "-n", ns, "get", harness.ResNetworkInterface, "-o", `jsonpath={range .items[*]}{.metadata.name}{" "}{.status.usedBy.name}{"\n"}{end}`)) {
		if n, vm, _ := strings.Cut(strings.TrimSpace(l), " "); vm == name {
			nic = n
		}
	}
	if nic == "" {
		t.Fatalf("no interface says that %s uses it", name)
	}
	kubectl(t, "-n", ns, "patch", harness.ResNetworkInterface, nic, "--type", "merge", "-p", `{"spec":{"securityGroups":["`+group+`"]}}`)
}

// noPing waits until no ping from g gets an answer from ip any more.
func noPing(t *testing.T, from harness.Guest, ip string) {
	t.Helper()
	eventually(t, time.Minute, "no ping from "+from.ID+" to "+ip+" to be answered", func() (bool, string, error) {
		// It fails if none is answered.
		out, _, err := env.Console(ctx, from, "ping -c 3 -w 5 "+ip, time.Minute)
		if err != nil {
			return false, "", err
		}
		tx, rx, ok := harness.PingCount(out)
		return ok && tx > 0 && rx == 0, out, nil
	})
}
