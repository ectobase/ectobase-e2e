// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// cellAloneRecord is artifacts/record/cell-recovers-alone.json: observations, never
// assertions. Durations are seconds from the partition of the host.
type cellAloneRecord struct {
	Lost             string  `json:"lost"`
	Peer             string  `json:"peer"`
	Fence            string  `json:"fence"`
	HostLostSeconds  float64 `json:"hostLostSeconds"`
	FencedSeconds    float64 `json:"fencedSeconds"`
	RecoveredSeconds float64 `json:"recoveredSeconds"`
}

// testCellRecoversAlone: a cell recovers the VM of a lost host while central is away.
//
// What is away is the ectobase central (stopCentral): its apiserver, its controllers and
// its external endpoint, the cells' only way to it. The Kubernetes cluster under it is
// not. evpn's controller keeps its state there by default, and cuts off or announces
// nothing without it, so with that cluster gone too the cell would wait. A provider-evpn
// whose state is elsewhere (its --state-kubeconfig) needs an API server of its own, which
// this environment has not.
//
// vm-b's host loses its cell's API, as in HostLoss. The cell declares the host Lost,
// makes the Fence of vm-b's run, which both providers enforce in the cell, and runs vm-b
// on cell-a's other host at the next epoch, with its address and data; vm-a and vm-b
// reach each other. The lost host comes back and lets go of the old run, and then nobody
// has anything to do about the Fence, which stays for Ceph (fenceEndsByItself). All of
// that happens before central is back. Then central takes over what the cell says: the same
// assignment, one epoch further, the same guest, and it makes no Fence. Last, vm-b moves back
// to its host, so that vm-a and vm-b are apart again. That ends the assignment, and the
// Fence goes with it.
func testCellRecoversAlone(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	lost, peer := b.Status.Host, a.Status.Host
	if lost == peer {
		t.Fatalf("vm-a and vm-b share %s; the scenarios before keep them apart", lost)
	}
	gA, old := guest(t, vmA), guest(t, vmB)
	hash := writeData(t, old)
	oldMap := onlyMapping(t, volumeUID(t, vmB+"-root"))
	generation := hostGeneration(t, lost)
	before := fencedNow(t)
	rec := &cellAloneRecord{Lost: lost, Peer: peer, Fence: old.Fence(), HostLostSeconds: -1, FencedSeconds: -1, RecoveredSeconds: -1}
	t.Cleanup(func() { record(t, "cell-recovers-alone.json", rec) })

	restored := false
	t.Cleanup(func() {
		if !restored {
			restoreCentral(t)
		}
	})
	stopCentral(t)
	heal := partition(t, lost)
	start := time.Now()
	hostLost(t, lost)
	rec.HostLostSeconds = time.Since(start).Seconds()
	fenceEnforced(t, harness.CellA, old.Fence(), "HostLost", env.NodeIPs[lost])
	rec.FencedSeconds = time.Since(start).Seconds()
	onlyBlocked(t, before.osdMap, oldMap, "the cell's Fence of vm-b")

	// Central cannot say where vm-b runs: the cell does.
	var g harness.Guest
	eventually(t, 10*time.Minute, "cell-a to run vm-b on "+peer, func() (bool, string, error) {
		var err error
		g, err = env.RunOf(ctx, b)
		return err == nil && g.Epoch > old.Epoch && g.Node == peer, fmt.Sprintf("%+v", g), err
	})
	if g.Epoch != old.Epoch+1 {
		t.Errorf("vm-b went from epoch %d to %d; its next run takes one", old.Epoch, g.Epoch)
	}
	ip, _ := address(t, g)
	rec.RecoveredSeconds = time.Since(start).Seconds()
	if ip != s.ipB {
		t.Errorf("after the recovery vm-b has %s, want %s", ip, s.ipB)
	}
	if got := readData(t, g); got != hash {
		t.Errorf("after the recovery vm-b's data area hashes to %s, want %s", got, hash)
	}
	hash = writeData(t, g)
	ping(t, gA, s.ipB)
	ping(t, g, s.ipA)
	boot := bootID(t, g)
	fenceHostLost(t, harness.CellA, old.Fence())

	heal()
	hostReturns(t, lost, generation)
	instanceGone(t, lost, old.ID, 5*time.Minute)
	noMappingsOf(t, lost)
	fenceEndsByItself(t, harness.CellA, old.Fence())
	if out, err := env.Kubectl(ctx, "-n", ns, "get", harness.ResMachine, "-o", "name"); err == nil {
		t.Fatalf("central's ectobase API answers already: %s", out)
	}

	restoreCentral(t)
	restored = true
	waitNextRun(t, b, peer)
	if now := guest(t, vmB); now != g {
		t.Errorf("vm-b ran as %+v without central, and now as %+v", g, now)
	}
	if id := bootID(t, g); id != boot {
		t.Errorf("vm-b's boot id went from %s to %s when central came back", boot, id)
	}
	onlyNewFence(t, before.fences, harness.CellA, old.Fence()) // central has none to make

	moveWithin(t, vmB)
	fencesGoWithAssignment(t, harness.CellA, vmB)
	back := guest(t, vmB)
	if ip, _ := address(t, back); ip != s.ipB {
		t.Errorf("back on %s vm-b has %s, want %s", lost, ip, s.ipB)
	}
	if got := readData(t, back); got != hash {
		t.Errorf("back on %s vm-b's data area hashes to %s, want %s", lost, got, hash)
	}
	ping(t, back, s.ipA)
	waitMappings(t, 2)
}
