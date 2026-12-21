// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testCellLoss (spec §4.5): vm-a migrates offline to cell-b (a move
// across cells: the same disk and address, a new epoch there). Then
// cell-b's broker stops (scaled to 0 in cell-b's namespace): after the
// cell grace central marks the ComputeCell cell-b Lost, a CellLost Fence
// with cell-b's host address is enforced, and vm-a recovers into
// cell-a, onto the host the host loss left in service (the lost one stays
// quarantined), with its IP and disk. With the broker back (restoreCellB
// waits for its rollout), cell-b's computelet removes the leftover.
func testCellLoss(t *testing.T) {
	if s.lostHost == "" {
		t.Fatal("the host loss recorded no lost host; the cell loss recovers onto the cell-a host it left in service")
	}
	a := machine(t, vmA)
	target := cellHosts(t, "cell-b")[0]
	requestMigration(t, vmA, a.Status.Epoch, "Offline", "", "cell-b")
	m := waitMigrated(t, vmA, a.Status.Epoch, target)
	old := guest(t, vmA)
	if ip, mac := address(t, old); ip != s.ipA || mac != s.macA {
		t.Errorf("on cell-b vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, old); got != s.dataHash {
		t.Errorf("on cell-b vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, guest(t, vmB), s.ipA)

	restored := false
	restore := func() {
		if !restored {
			restored = true
			restoreCellB(t)
		}
	}
	t.Cleanup(restore)
	kubectl(t, "-n", harness.CellB.Namespace, "scale", cellBBroker, "--replicas=0")
	eventually(t, 6*time.Minute, "the ComputeCell cell-b to be Lost", func() (bool, string, error) {
		var cc harness.ComputeCell
		if err := env.Get(ctx, &cc, harness.ResComputeCell, "cell-b"); err != nil {
			return false, "", err
		}
		return harness.IsTrue(cc.Status.Conditions, "Lost"), fmt.Sprintf("%+v", cc.Status.Conditions), nil
	})
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch), "CellLost", env.NodeIPs[target])
	waitRecovered(t, vmA, m.Status.Epoch, otherCellAHost(t, s.lostHost))
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the cell loss vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the cell loss vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, guest(t, vmB), s.ipA)

	restore()
	instanceGone(t, target, old.ID, 10*time.Minute)
	waitMappings(t, 2)
}

// cellBBroker is cell-b's broker, in its namespace, which renews its
// heartbeat Lease.
const cellBBroker = "deployment/ectobase-broker"

// restoreCellB scales cell-b's broker back up and waits for it, under a
// context of its own: it runs as a cleanup, also after the suite's
// context ended. It never stops the test.
func restoreCellB(t *testing.T) {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := env.Kubectl(c, "-n", harness.CellB.Namespace, "scale", cellBBroker, "--replicas=1"); err != nil {
		t.Errorf("scaling cell-b's broker back up: %v", err)
		return
	}
	if _, err := env.Kubectl(c, "-n", harness.CellB.Namespace, "rollout", "status", cellBBroker, "--timeout=5m"); err != nil {
		t.Errorf("waiting for cell-b's broker: %v", err)
		return
	}
	t.Logf("cell-b's broker is back")
}
