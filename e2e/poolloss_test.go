// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testPoolLoss (spec §4.5): vm-a live-migrates to pool-b (the class allows
// Live; both pools' hosts share a migration group and a migration CA).
// Then pool-b's broker stops (scaled to 0): after the pool grace central
// marks pool-b Lost, a PoolLost Fence with pool-b's host address is
// enforced, and vm-a recovers into pool-a (onto the host the host-loss
// scenario did not quarantine) with its IP and disk. With the broker back,
// pool-b's poollet removes the leftover.
func testPoolLoss(t *testing.T) {
	a := machine(t, vmA)
	target := poolHosts(t, "pool-b")[0]
	requestMigration(t, vmA, a.Status.Epoch, "Live", "", "pool-b")
	m := waitMigrated(t, vmA, a.Status.Epoch, target)
	old := guest(t, vmA)
	if ip, mac := address(t, old); ip != s.ipA || mac != s.macA {
		t.Errorf("on pool-b vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, old); got != s.dataHash {
		t.Errorf("on pool-b vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, guest(t, vmB), s.ipA)

	scale := func(n int) {
		kubectl(t, harness.PoolBCluster, "-n", harness.SystemNamespace, "scale", "deployment/ectobase-broker-pool-b", "--replicas="+strconv.Itoa(n))
	}
	scale(0)
	restored := false
	restore := func() {
		if !restored {
			restored = true
			scale(1)
		}
	}
	t.Cleanup(restore)
	eventually(t, 6*time.Minute, "the MachinePool pool-b to be Lost", func() (bool, string, error) {
		var p harness.MachinePool
		if err := env.Get(ctx, central, &p, harness.ResMachinePool, "pool-b"); err != nil {
			return false, "", err
		}
		return harness.IsTrue(p.Status.Conditions, "Lost"), fmt.Sprintf("%+v", p.Status.Conditions), nil
	})
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch), "PoolLost", env.NodeIPs[target])
	waitRecovered(t, vmA, m.Status.Epoch, poolHosts(t, "pool-a")...)
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the pool loss vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the pool loss vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, guest(t, vmB), s.ipA)

	restore()
	instanceGone(t, target, old.ID, 10*time.Minute)
	waitMappings(t, 2)
}
