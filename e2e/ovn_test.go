// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"net/netip"
	"strconv"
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

	// A VM in closedGroup gets nothing but the pings of the VMs in pingGroup, and what they send to its echo server.
	pingGroup, closedGroup = "e2e-ping", "e2e-closed"
	groupsYAML             = `apiVersion: ovn.ectobase.dev/v1alpha1
kind: SecurityGroup
metadata: {namespace: ` + ns + `, name: ` + pingGroup + `}
spec: {vpcRef: {name: ` + vpc + `}, ingress: [{from: {prefix: ` + subnetRange + `}}]}
---
apiVersion: ovn.ectobase.dev/v1alpha1
kind: SecurityGroup
metadata: {namespace: ` + ns + `, name: ` + closedGroup + `}
spec: {vpcRef: {name: ` + vpc + `}, ingress: [{from: {group: {name: ` + pingGroup + `}}, ports: [{protocol: ICMP}, {protocol: TCP, port: 8080}]}]}
`

	subnetRef = "{apiGroup: ovn.ectobase.dev, kind: Subnet, name: " + subnet + "}"

	// Two load balancers. The targets of each are the interfaces with the label balancerLabel=NAME.
	toL, toP      = "e2e-to-l", "e2e-to-p"
	balancerLabel = "e2e-balancer"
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
// that testLiveMigration names holds with OVN too. Before it, each VM opens a connection to
// the other one through a load balancer. Both go on: in one the target moves, in the other
// the client, whose new host has never seen it.
func testOVNLive(t *testing.T) {
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	fromP, fromL := balancers(t)
	undrain := func() {}
	withinCell = movesLive(t, m, otherCellAHost(t, m.Status.Host), "ovn-live-migration", func() { undrain = drainHost(t, m.Status.Host) })
	undrain()
	fromP.goesOn(t, guest(t, vmP))
	fromL.goesOn(t, guest(t, vmL))
	kubectl(t, "-n", ns, "wait", "--for=condition=Ready", "--timeout=1m", harness.ResLoadBalancer+"/"+toL, harness.ResLoadBalancer+"/"+toP)
}

// testOVNCleanup is cleanup, and of OVN: the interfaces that it made for the VMs go with
// them, and then the Subnet and the VPC can go.
func testOVNCleanup(t *testing.T) {
	cleanup(t, vmL, vmP)
	gone(t, central, harness.ResNetworkInterface, 5*time.Minute)
	kubectl(t, "-n", ns, "delete", harness.ResLoadBalancer+"/"+toL, harness.ResLoadBalancer+"/"+toP, "--timeout=2m")
	kubectl(t, "-n", ns, "delete", harness.ResSecurityGroup+"/"+pingGroup, harness.ResSecurityGroup+"/"+closedGroup, "--timeout=2m")
	kubectl(t, "-n", ns, "delete", harness.ResSubnet+"/"+subnet, harness.ResVPC+"/"+vpc, "--wait=false")
	gone(t, central, harness.ResSubnet, 5*time.Minute)
	gone(t, central, harness.ResVPC, 5*time.Minute)
}

// inGroup gives the interface of a VM that runs a security group, in place of those that it has.
func inGroup(t *testing.T, name, group string) {
	t.Helper()
	kubectl(t, "-n", ns, "patch", harness.ResNetworkInterface, interfaceOf(t, name), "--type", "merge", "-p", `{"spec":{"securityGroups":["`+group+`"]}}`)
}

// interfaceOf is the interface that a VM uses.
func interfaceOf(t *testing.T, name string) string {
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
	return nic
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

func balancerYAML(name string) string {
	return `apiVersion: ovn.ectobase.dev/v1alpha1
kind: LoadBalancer
metadata: {namespace: ` + ns + `, name: ` + name + `}
spec:
  vpcRef: {name: ` + vpc + `}
  subnetRef: {name: ` + subnet + `}
  ports: [{protocol: TCP, port: 80, targetPort: 8080}]
  targets: {matchLabels: {` + balancerLabel + `: ` + name + `}}
`
}

// connection is one that a VM has open through a load balancer. It sends a number every
// 0.2 s, and the target sends each back.
type connection struct{ balancer, address string }

// balancers makes a load balancer in front of an echo server on each of the two VMs, and
// opens a connection from each VM to the other one.
func balancers(t *testing.T) (fromP, fromL connection) {
	t.Helper()
	apply(t, balancerYAML(toL)+"---\n"+balancerYAML(toP))
	for vm, balancer := range map[string]string{vmL: toL, vmP: toP} {
		run(t, guest(t, vm), "tcpsvd 0.0.0.0 8080 cat >/dev/null 2>&1 & true", time.Minute)
		kubectl(t, "-n", ns, "label", harness.ResNetworkInterface, interfaceOf(t, vm), balancerLabel+"="+balancer)
	}
	kubectl(t, "-n", ns, "wait", "--for=condition=Ready", "--timeout=2m", harness.ResLoadBalancer+"/"+toL, harness.ResLoadBalancer+"/"+toP)
	return balanced(t, guest(t, vmP), toL), balanced(t, guest(t, vmL), toP)
}

// balanced opens a connection from g through a load balancer, and waits until numbers come back.
func balanced(t *testing.T, g harness.Guest, balancer string) connection {
	t.Helper()
	c := connection{balancer, strings.TrimSpace(kubectl(t, "-n", ns, "get", harness.ResLoadBalancer, balancer, "-o", "jsonpath={.status.addresses[0]}"))}
	run(t, g, "rm -f /tmp/lb.*; (i=0; while :; do i=$((i+1)); echo $i; sleep 0.2; done | nc "+c.address+" 80 >/tmp/lb.out; echo ended >/tmp/lb.end) >/dev/null 2>&1 & true", time.Minute)
	c.goesOn(t, g)
	return c
}

// goesOn waits until new numbers come back over the connection that balanced opened from g,
// and then opens another one.
func (c connection) goesOn(t *testing.T, g harness.Guest) {
	t.Helper()
	last := func() int {
		out := run(t, g, "cat /tmp/lb.end 2>/dev/null; echo last=$(tail -n 1 /tmp/lb.out)", time.Minute)
		if strings.Contains(out, "ended") {
			t.Fatalf("the connection of %s through %s has ended: %s", g.ID, c.balancer, out)
		}
		_, after, _ := strings.Cut(out, "last=")
		n, _ := strconv.Atoi(strings.TrimSpace(after)) // none came yet
		return n
	}
	before := last()
	eventually(t, 30*time.Second, "answers over the open connection of "+g.ID+" through "+c.balancer, func() (bool, string, error) {
		n := last()
		return n > before, fmt.Sprintf("the last number is %d, and was %d", n, before), nil
	})
	if out := run(t, g, "echo another | timeout 10 nc "+c.address+" 80", time.Minute); !strings.Contains(out, "another") {
		t.Errorf("a new connection of %s through %s brings back %q", g.ID, c.balancer, out)
	}
}
