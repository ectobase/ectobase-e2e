// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// vmD is the fresh workload pinned to cell-b: refused placement while
	// cell-b is Lost, placed and run there once it is readmitted.
	vmD = "vm-d"
	// staleLoss is a loss ID no loss of the run has: a confirmation that
	// names it confirms nothing.
	staleLoss = "00000000-0000-4000-8000-000000000000"
	// holdAfterLost is how long the scenario keeps cell-b partitioned and
	// Lost before it heals, watching that nothing fences or recovers.
	holdAfterLost = 30 * time.Second
)

// cellDisconnectRecord is artifacts/record/cell-disconnect.json:
// observations, never assertions. Durations are seconds from the
// partition; -1 means it did not happen.
type cellDisconnectRecord struct {
	LossID           string  `json:"lossID"`
	LostAt           string  `json:"lostAt"`
	LostSeconds      float64 `json:"lostSeconds"`
	VMDUnplaced      string  `json:"vmDUnplaced"`
	ConnectedSeconds float64 `json:"connectedSeconds"`
	FencedSeconds    float64 `json:"fencedSeconds"`
	RecoveredSeconds float64 `json:"recoveredSeconds"`
	// Fence is central's, and FenceWaitsFor what it says once cell-b let go.
	Fence         string `json:"fence"`
	FenceWaitsFor string `json:"fenceWaitsFor"`
	// Obligations are the storage provider's fence obligations of vm-a's old
	// attachment that are left once cell-b let go of it.
	Obligations       []harness.FenceObligation `json:"obligations"`
	ReadmittedSeconds float64                   `json:"readmittedSeconds"`
	VMDRunningSeconds float64                   `json:"vmDRunningSeconds"`
}

// testCellDisconnect (M2 plan §5): vm-a moves offline to cell-b (the same
// disk and address, a new assignment there, no new Fence and nothing put on Ceph's
// blocklist; the Fence that HostLoss left in cell-a goes). Then cell-b is partitioned from
// central (harness.PartitionCell: its egress policy loses central's endpoint) for
// longer than its Lease and the cell grace:
//   - vm-a keeps running there: its boot id and units, a disk write, pings
//     from vm-b;
//   - central marks the ComputeCell cell-b Lost with a loss ID, on the
//     condition and on the heartbeat Lease;
//   - nothing fences or recovers: no new Fence appears, vm-a's epochs stay,
//     its Recovery is False/AwaitingExclusion;
//   - vm-d, a new Machine that selects cell-b only, is not placed: its
//     central instance is Scheduled=False and counts a lost cell.
//
// The partition heals: cell-b is Connected again and still Lost. It has vm-a as before:
// what the tenant asks for reaches it, and a power cycle of vm-a completes there. Only
// central's own word ends that. A confirmation that names another loss does nothing; one
// naming the current loss fences every epoch that the cell had of vm-a (CellLost, one
// Fence in central; at Ceph its disk's clients, not the host) and recovers it into cell-a
// with its IP and data. cell-b's assignment and run go, which cell-b says on that Fence, so
// that nobody has anything to do about it any more. The operator readmits cell-b:
// Lost clears, and vm-d is placed on cell-b and runs there, with nothing released at
// Ceph.
func testCellDisconnect(t *testing.T) {
	rec := &cellDisconnectRecord{LostSeconds: -1, ConnectedSeconds: -1, FencedSeconds: -1, RecoveredSeconds: -1,
		ReadmittedSeconds: -1, VMDRunningSeconds: -1}
	t.Cleanup(func() { record(t, "cell-disconnect.json", rec) })

	a := machine(t, vmA)
	target := cellHosts(t, harness.CellB.Name)[0]
	before := fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch)
	oldGrants := grantsOfInstance(t, before)
	start := fencedNow(t)
	moveToCell(t, vmA, a.Status.Epoch, "Offline", harness.CellB)
	m := waitMigrated(t, vmA, a.Status.Epoch, target)
	selectCells(t, vmA, a.Spec.CellSelector) // it is to recover in cell-a below
	oneMove(t, a, m)
	isolatedMigratedGrants(t, before, oldGrants, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch))
	nothingFenced(t, start, vmA, "vm-a's offline move to cell-b")
	fencesGoWithAssignment(t, harness.CellA, vmA) // HostLoss left one
	old := guest(t, vmA)
	if ip, mac := address(t, old); ip != s.ipA || mac != s.macA {
		t.Errorf("on cell-b vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, old); got != s.dataHash {
		t.Errorf("on cell-b vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	gB := guest(t, vmB)
	ping(t, gB, s.ipA)
	boot := bootID(t, old)
	units := vmUnits(t, target, old.ID)
	if !slices.Contains(units, vmUnit(old.ID)) {
		t.Fatalf("vm-a's units on %s are %v, without its VM unit", target, units)
	}
	fences := allFences(t)
	// vm-d's boot volume, imported before the partition: central's alone.
	apply(t, volumeYAML(vmD))
	waitVolume(t, vmD+"-root")
	oldAtt := attachmentOf(t, vmA+"-root", old)
	osdMap := osdMapNow(t)

	// The partition.
	healed := false
	heal := func() {
		if healed {
			return
		}
		healed = true
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := env.HealCell(c, harness.CellB); err != nil {
			t.Errorf("healing cell-b: %v", err)
		}
	}
	t.Cleanup(heal)
	if err := env.PartitionCell(ctx, harness.CellB); err != nil {
		t.Fatal(err)
	}
	partitioned := time.Now()
	if err := env.CheckCellEgress(ctx, harness.CellB, true); err != nil {
		t.Fatalf("the partition of cell-b: %v", err)
	}
	if err := env.CheckCellEgress(ctx, harness.CellA, false); err != nil {
		t.Fatalf("the partition of cell-b cut cell-a too: %v", err)
	}
	t.Logf("cell-b is partitioned from central")

	eventually(t, 6*time.Minute, "the ComputeCell cell-b to be Lost", func() (bool, string, error) {
		var cc harness.ComputeCell
		if err := env.Get(ctx, &cc, harness.ResComputeCell, harness.CellB.Name); err != nil {
			return false, "", err
		}
		return harness.IsTrue(cc.Status.Conditions, "Lost"), fmt.Sprintf("%+v", cc.Status.Conditions), nil
	})
	lost := time.Now()
	rec.LostSeconds = lost.Sub(partitioned).Seconds()
	loss := harness.LossID(computeCell(t, harness.CellB))
	if loss == "" {
		t.Fatalf("cell-b's Lost names no loss ID: %+v", computeCell(t, harness.CellB).Status.Conditions)
	}
	rec.LossID = loss
	lease := cellHeartbeat(t, harness.CellB)
	if got := lease.Metadata.Annotations[harness.CellLostMarker]; got != loss {
		t.Errorf("cell-b's heartbeat Lease's loss marker is %q, its Lost names %q", got, loss)
	}
	rec.LostAt = lease.Metadata.Annotations["compute.ectobase.dev/lost-at"]
	t.Logf("cell-b is Lost: loss %s, %.0fs after the partition", loss, rec.LostSeconds)

	// During the partition: vm-a runs on, nothing fences or recovers.
	stillRuns := func(when string) {
		t.Helper()
		if id := bootID(t, old); id != boot {
			t.Errorf("vm-a's boot id went from %s to %s %s", boot, id, when)
		}
		if u := vmUnits(t, target, old.ID); !slices.Equal(u, units) {
			t.Errorf("vm-a's units on %s went from %v to %v %s", target, units, u, when)
		}
	}
	stillRuns("in the partition")
	s.dataHash = writeData(t, old)
	ping(t, gB, s.ipA)
	waitMachine(t, vmA, 2*time.Minute, "vm-a to await the exclusion of cell-b's loss", awaitingExclusion(m.Status.Epoch))

	// A Machine that selects cell-b only is not placed.
	apply(t, pinnedMachineYAML(vmD, harness.CellB.Name))
	rec.VMDUnplaced = waitUnplaced(t, vmD, "1 lost")

	sleepUntil(t, lost.Add(holdAfterLost), "cell-b to stay Lost a while")
	nothingRecovered := func(when string) {
		t.Helper()
		if got := newFences(t, fences); len(got) != 0 {
			t.Errorf("there are the new Fences %v %s", got, when)
		}
		if now := machine(t, vmA).Status; now.Epoch != m.Status.Epoch || now.ExecutionEpoch != m.Status.ExecutionEpoch {
			t.Errorf("vm-a went from epoch %d, running at %d, to %d and %d %s", m.Status.Epoch, m.Status.ExecutionEpoch, now.Epoch, now.ExecutionEpoch, when)
		}
	}
	nothingRecovered("while cell-b is Lost, unconfirmed")
	stillRuns("while cell-b is Lost")

	// The partition heals: connectivity comes back, and the loss stays.
	heal()
	eventually(t, 5*time.Minute, "cell-b to be Connected again", func() (bool, string, error) {
		cc := computeCell(t, harness.CellB)
		return harness.IsTrue(cc.Status.Conditions, "Connected"), fmt.Sprintf("%+v", cc.Status.Conditions), nil
	})
	rec.ConnectedSeconds = time.Since(partitioned).Seconds()
	if cc := computeCell(t, harness.CellB); harness.LossID(cc) != loss {
		t.Fatalf("after the heal cell-b's Lost is %+v, want loss %s", harness.ConditionOf(cc.Status.Conditions, "Lost"), loss)
	}
	stillRuns("after the heal")
	nothingRecovered("after the heal")

	// The Lost cell still has vm-a, and does what the tenant asks for.
	powerCycle(t, vmA, target)
	oldMap := onlyMapping(t, volumeUID(t, vmA+"-root"))

	// The operator: a confirmation of another loss confirms nothing.
	annotateCell(t, harness.CellB, harness.ExclusionConfirmed, staleLoss)
	time.Sleep(20 * time.Second)
	nothingRecovered("after a confirmation of another loss")
	waitMachine(t, vmA, time.Minute, "vm-a to await the exclusion still", awaitingExclusion(m.Status.Epoch))

	// The current loss's confirmation fences and recovers vm-a into cell-a.
	rec.Fence = harness.FenceName(fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch), m.Metadata.UID)
	annotateCell(t, harness.CellB, harness.ExclusionConfirmed, loss)
	fenceEnforced(t, central, rec.Fence, "CellLost", env.NodeIPs[target])
	rec.FencedSeconds = time.Since(partitioned).Seconds()
	onlyBlocked(t, osdMap, oldMap, "the Fence of the lost cell's vm-a")
	waitMachine(t, vmA, 15*time.Minute, "vm-a to recover in cell-a", func(now harness.Machine) (bool, error) {
		ok, _ := running(cellHosts(t, harness.CellA.Name)...)(now)
		return ok && now.Status.Epoch == m.Status.DelegatedUpToEpoch+1 && harness.IsTrue(now.Status.Conditions, "Recovery"), nil
	})
	rec.RecoveredSeconds = time.Since(partitioned).Seconds()
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the recovery vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the recovery vm-a's data area (written in the partition) hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)

	// cell-b lets go of what it had of vm-a while it is still Lost.
	copiesGone(t, harness.CellB, vmA)
	isDelegatedTo(t, vmA, harness.CellA)
	// It says so on central's Fence, which has nothing left to wait for but Ceph. cell-a has
	// no part in that Fence.
	rec.FenceWaitsFor = fenceEndsByItself(t, central, rec.Fence)
	onlyNewFence(t, fences, central, rec.Fence)
	if out, err := asCell(t, harness.CellB, "-n", ns, "get", harness.ResFence, rec.Fence); err != nil {
		t.Errorf("cell-b's principal reading the Fence of its own assignment: %v\n%s", err, out)
	}
	_, err := asCell(t, harness.CellA, "-n", ns, "get", harness.ResFence, rec.Fence)
	refused(t, err, "NotFound", "cell-a's principal reading the Fence of cell-b's assignment")
	if cc := computeCell(t, harness.CellB); harness.LossID(cc) != loss {
		t.Fatalf("cell-b's Lost went before its readmission: %+v", cc.Status.Conditions)
	}

	// The operator readmits cell-b.
	waitMappingsOn(t, target, 0)
	rec.Obligations = obligationsLeft(t, oldAtt)
	if st := machine(t, vmD).Status.State; st == "Running" {
		t.Fatalf("vm-d runs before cell-b's readmission")
	}
	waitUnplaced(t, vmD, "1 lost")
	annotateCell(t, harness.CellB, harness.Readmit, loss)
	eventually(t, 3*time.Minute, "cell-b's readmission", func() (bool, string, error) {
		cc := computeCell(t, harness.CellB)
		l := cellHeartbeat(t, harness.CellB)
		return !harness.IsTrue(cc.Status.Conditions, "Lost") && l.Metadata.Annotations[harness.CellLostMarker] == "",
			fmt.Sprintf("conditions %+v, Lease annotations %v", cc.Status.Conditions, l.Metadata.Annotations), nil
	})
	rec.ReadmittedSeconds = time.Since(partitioned).Seconds()

	// The Fence was of vm-a's disk and interface alone: every provider is ready
	// for the host.
	if err := env.WaitHostProviders(ctx, harness.CellB, 3*time.Minute); err != nil {
		t.Fatal(err)
	}

	// A fresh workload executes in the readmitted cell.
	waitMachine(t, vmD, 10*time.Minute, "vm-d to run on "+target, running(target))
	rec.VMDRunningSeconds = time.Since(partitioned).Seconds()
	gD := guest(t, vmD)
	run(t, gD, "echo alive", time.Minute)
	ping(t, gD, s.ipB)
	waitMappings(t, 3)
}

// awaitingExclusion is a waitMachine condition: the Machine is still at
// epoch, and its Recovery is False/AwaitingExclusion.
func awaitingExclusion(epoch int64) func(harness.Machine) (bool, error) {
	return func(m harness.Machine) (bool, error) {
		if m.Status.Epoch != epoch {
			return false, fmt.Errorf("the epoch moved from %d to %d", epoch, m.Status.Epoch)
		}
		c := harness.ConditionOf(m.Status.Conditions, "Recovery")
		return c != nil && c.Status == "False" && c.Reason == harness.ReasonAwaitingExclusion, nil
	}
}

// pinnedMachineYAML is machineYAML of Machine name, selecting cell only.
func pinnedMachineYAML(name, cell string) string {
	return machineManifest(name, cell, nic{harness.NetworkClass, evpnRef})
}

// instance is a MachineInstance, as far as the scenario reads it.
type instance struct {
	Metadata harness.Meta `json:"metadata"`
	Status   struct {
		Conditions []harness.Condition `json:"conditions"`
	} `json:"status"`
}

// waitUnplaced waits until Machine name's central instance is
// Scheduled=False/Unschedulable with a message that contains want, and
// returns the message.
func waitUnplaced(t *testing.T, name, want string) string {
	t.Helper()
	var msg string
	eventually(t, 2*time.Minute, name+"'s instance to be refused placement", func() (bool, string, error) {
		var l harness.List[instance]
		if err := env.Get(ctx, &l, "-n", ns, harness.ResMachineInstance); err != nil {
			return false, "", err
		}
		var seen []string
		for _, i := range l.Items {
			if !strings.HasPrefix(i.Metadata.Name, name+".e") {
				continue
			}
			c := harness.ConditionOf(i.Status.Conditions, "Scheduled")
			seen = append(seen, fmt.Sprintf("%s: %+v", i.Metadata.Name, c))
			if c != nil && c.Status == "False" && c.Reason == "Unschedulable" && strings.Contains(c.Message, want) {
				msg = c.Message
				return true, "", nil
			}
		}
		return false, fmt.Sprint(seen), nil
	})
	return msg
}

// annotateCell sets the operator's annotation key to value on central's
// ComputeCell c.
func annotateCell(t *testing.T, c *harness.Cell, key, value string) {
	t.Helper()
	kubectl(t, "annotate", "--overwrite", harness.ResComputeCell, c.Name, key+"="+value)
}

// copiesGone waits until cell c holds no instance of Machine name, no assignment and no
// run.
func copiesGone(t *testing.T, c *harness.Cell, name string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("%s's instances of %s to be gone", c.Name, name), func() (bool, string, error) {
		var l harness.List[harness.Object]
		if err := env.CellGet(ctx, c, &l, "-n", ns, harness.ResMachineInstance); err != nil {
			return false, "", err
		}
		var left []string
		for _, o := range l.Items {
			if strings.HasPrefix(o.Metadata.Name, name+".e") {
				left = append(left, o.Metadata.Name)
			}
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
}
