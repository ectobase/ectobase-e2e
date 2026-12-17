// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testHostLoss (spec §4.4, revised by D13): vm-a's host loses its pool's
// control plane while its VM, krbd and VXLAN traffic go on. The hostwatch
// marks the Host Lost; a HostLost Fence with the host's address is
// enforced by evpn and ceph; vm-a recovers on vm-b's host at a new epoch
// with its IP and disk. The leftover VM on the lost host still runs, but
// cannot reach vm-b (address fence) and cannot write the disk (krbd
// blocklist: its write never shows on the recovered side). Once the
// partition heals, the poollet removes the leftover.
func testHostLoss(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	lost, peer := a.Status.Host, b.Status.Host
	if lost == peer {
		t.Fatalf("vm-a and vm-b share %s; the offline migration keeps them apart", lost)
	}
	old := guest(t, vmA)
	gB := guest(t, vmB)
	s.dataHash = writeData(t, old)

	heal := partition(t, lost)
	eventually(t, 5*time.Minute, "the Host "+lost+" to be Lost", func() (bool, string, error) {
		var h harness.Host
		if err := env.Get(ctx, harness.PoolACluster, &h, harness.ResHost, lost); err != nil {
			return false, "", err
		}
		return harness.IsTrue(h.Status.Conditions, "Lost"), fmt.Sprintf("%+v", h.Status.Conditions), nil
	})
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch), "HostLost", env.NodeIPs[lost])
	waitRecovered(t, vmA, a.Status.Epoch, peer)
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the recovery vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the recovery vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)

	// The leftover: alive, cut off the fabric, unable to write the disk.
	run(t, old, "echo alive", time.Minute)
	if out, rc := runRC(t, old, "ping -c 5 -w 10 "+s.ipB, time.Minute); rc == 0 {
		t.Errorf("the fenced leftover on %s still reaches vm-b:\n%s", lost, out)
	}
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	run(t, old, fmt.Sprintf(`(printf '%%-511s\n' LEFTOVER-%s | timeout -s KILL 60 dd of=/dev/vda bs=512 seek=196608 count=1 oflag=direct conv=notrunc; echo "dd rc=$?") >/tmp/leftover.out 2>&1 &`, nonce), time.Minute)
	time.Sleep(30 * time.Second)
	if got := run(t, g, "dd if=/dev/vda bs=512 skip=196608 count=1 iflag=direct 2>/dev/null | head -c 64; echo", time.Minute); strings.Contains(got, "LEFTOVER-"+nonce) {
		t.Fatalf("the fenced leftover on %s wrote vm-a's disk: %q", lost, got)
	}
	leftover, _ := runRC(t, old, "cat /tmp/leftover.out", time.Minute)
	t.Logf("the fenced leftover's write: %q", leftover)

	heal()
	instanceGone(t, lost, old.ID, 10*time.Minute)
	waitMappings(t, 2)
}

// partition cuts node off its cluster's control plane: iptables in the
// node's network namespace drops what goes to and comes from the control
// plane's address. Its kubelet and poollet lose the API; its VMs, krbd
// and VXLAN traffic go on. heal undoes it; it also runs when the test
// ends. The rules are tagged with harness.SuiteRuleTag, so that Down
// deletes them when the process dies before heal.
func partition(t *testing.T, node string) (heal func()) {
	t.Helper()
	cp := env.NodeIPs[harness.ControlPlane(harness.ClusterOf(node))]
	rules := [][]string{{"OUTPUT", "-d", cp}, {"INPUT", "-s", cp}}
	iptables := func(op string, r []string) error {
		_, err := harness.Run(ctx, "docker", "exec", node, "iptables", op, r[0], r[1], r[2],
			"-m", "comment", "--comment", harness.SuiteRuleTag+"-partition", "-j", "DROP")
		return err
	}
	for _, r := range rules {
		if err := iptables("-I", r); err != nil {
			t.Fatal(err)
		}
	}
	healed := false
	heal = func() {
		if healed {
			return
		}
		healed = true
		for _, r := range rules {
			if err := iptables("-D", r); err != nil {
				t.Errorf("healing the partition of %s: %v", node, err)
			}
		}
	}
	t.Cleanup(heal)
	return heal
}

// waitFence waits until the Fence name has reason and ip among its host
// addresses, names both providers as enforcers (evpn and the VolumePool's
// volumepoollet), and is Complete with both Enforced.
func waitFence(t *testing.T, name, reason, ip string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("the Fence %s (%s, %s) to be enforced", name, reason, ip), func() (bool, string, error) {
		var f harness.Fence
		if err := env.Get(ctx, central, &f, "-n", ns, harness.ResFence, name); err != nil {
			return false, "", err
		}
		ok := f.Spec.Reason == reason && slices.Contains(f.Spec.HostAddresses, ip) &&
			slices.Contains(f.Spec.Enforcers, "evpn") && slices.Contains(f.Spec.Enforcers, "volumepool/"+harness.VolumePool) &&
			f.Enforced() && harness.IsTrue(f.Status.Conditions, "Complete")
		return ok, fmt.Sprintf("spec %+v status %+v", f.Spec, f.Status), nil
	})
}
