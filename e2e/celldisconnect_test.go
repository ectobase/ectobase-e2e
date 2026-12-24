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
	LossID                string                 `json:"lossID"`
	LostAt                string                 `json:"lostAt"`
	LostSeconds           float64                `json:"lostSeconds"`
	AuthorityInPartition  *harness.CellAuthority `json:"authorityInPartition"`
	VMDUnplaced           string                 `json:"vmDUnplaced"`
	ConnectedSeconds      float64                `json:"connectedSeconds"`
	AuthorityAfterHeal    *harness.CellAuthority `json:"authorityAfterHeal"`
	PowerOnRefused        string                 `json:"powerOnRefused"`
	FencedSeconds         float64                `json:"fencedSeconds"`
	RecoveredSeconds      float64                `json:"recoveredSeconds"`
	ReleasedFence         string                 `json:"releasedFence"`
	AuthorityAfterReadmit *harness.CellAuthority `json:"authorityAfterReadmit"`
	ReadmittedSeconds     float64                `json:"readmittedSeconds"`
	VMDRunningSeconds     float64                `json:"vmDRunningSeconds"`
}

// testCellDisconnect (M2 plan §5): vm-a moves offline to cell-b (the same
// disk and address, a new epoch there, no Fence of the old one and nothing
// put on Ceph's blocklist). Then cell-b is partitioned from central
// (harness.PartitionCell: its egress policy loses central's endpoint) for
// longer than its Lease and the cell grace:
//   - vm-a keeps running there: its boot id and units, a disk write, pings
//     from vm-b;
//   - central marks the ComputeCell cell-b Lost with a loss ID, on the
//     condition and on the heartbeat Lease;
//   - nothing fences or recovers: no Fence appears, vm-a's epoch stays,
//     its Recovery is False/AwaitingExclusion;
//   - vm-d, a new Machine that selects cell-b only, is not placed: its
//     central instance is Scheduled=False and counts a lost cell;
//   - cell-b's authority runs out.
//
// The partition heals: cell-b is Connected again, its authority revoked
// for that loss and not restored. vm-a's power-off reaches it (ungated),
// its power-on is refused with Ready=False/AuthorityUnavailable. A
// confirmation that names another loss does nothing; one naming the
// current loss fences vm-a's epoch (CellLost, cell-b's host address) and
// recovers it into cell-a with its IP and data. cell-b's copy goes; the
// operator releases the host's storage blocklist (core
// docs/operations.md, "The cell failed", step 6) and readmits cell-b:
// Lost clears, its authority comes back, and vm-d is placed on cell-b and
// runs there.
func testCellDisconnect(t *testing.T) {
	if s.lostHost == "" {
		t.Fatal("the host loss recorded no lost host; the recovery goes onto the cell-a host it left in service")
	}
	rec := &cellDisconnectRecord{LostSeconds: -1, ConnectedSeconds: -1, FencedSeconds: -1, RecoveredSeconds: -1,
		ReadmittedSeconds: -1, VMDRunningSeconds: -1}
	t.Cleanup(func() { record(t, "cell-disconnect.json", rec) })

	a := machine(t, vmA)
	target := cellHosts(t, harness.CellB.Name)[0]
	before := fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch)
	oldGrants := grantsOfInstance(t, before)
	osdMap := osdMapNow(t)
	requestMigration(t, vmA, a.Status.Epoch, "Offline", "", harness.CellB.Name)
	m := waitMigrated(t, vmA, a.Status.Epoch, target)
	isolatedMigratedGrants(t, before, oldGrants, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch))
	nothingFenced(t, osdMap, vmA, a.Status.Epoch, "vm-a's offline move to cell-b")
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
	fences := fenceNames(t)
	waitAuthority(t, harness.CellB, time.Minute)
	// vm-d's boot volume, imported before the partition: central's alone.
	apply(t, volumeYAML(vmD))
	waitVolume(t, vmD+"-root")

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
	rec.AuthorityInPartition = authorityExpired(t, harness.CellB, 2*time.Minute)

	// A Machine that selects cell-b only is not placed.
	apply(t, pinnedMachineYAML(vmD, harness.CellB.Name))
	rec.VMDUnplaced = waitUnplaced(t, vmD, "1 lost")

	sleepUntil(t, lost.Add(holdAfterLost), "cell-b to stay Lost a while")
	nothingRecovered := func(when string) {
		t.Helper()
		if got := fenceNames(t); !slices.Equal(got, fences) {
			t.Errorf("the Fences went from %v to %v %s", fences, got, when)
		}
		if e := machine(t, vmA).Status.Epoch; e != m.Status.Epoch {
			t.Errorf("vm-a's epoch went from %d to %d %s", m.Status.Epoch, e, when)
		}
	}
	nothingRecovered("while cell-b is Lost, unconfirmed")
	stillRuns("while cell-b is Lost")

	// The partition heals: connectivity comes back, the authority does not.
	heal()
	eventually(t, 5*time.Minute, "cell-b to be Connected again", func() (bool, string, error) {
		cc := computeCell(t, harness.CellB)
		return harness.IsTrue(cc.Status.Conditions, "Connected"), fmt.Sprintf("%+v", cc.Status.Conditions), nil
	})
	rec.ConnectedSeconds = time.Since(partitioned).Seconds()
	rec.AuthorityAfterHeal = authorityRevoked(t, harness.CellB, loss, 3*time.Minute)
	if cc := computeCell(t, harness.CellB); harness.LossID(cc) != loss {
		t.Fatalf("after the heal cell-b's Lost is %+v, want loss %s", harness.ConditionOf(cc.Status.Conditions, "Lost"), loss)
	}
	stillRuns("after the heal")
	nothingRecovered("after the heal")

	// Power-off is no new execution: it reaches the Lost cell. Power-on is,
	// and waits for the operator.
	setPower(t, vmA, "Off")
	waitMachine(t, vmA, 5*time.Minute, "vm-a to stop in cell-b", func(m harness.Machine) (bool, error) {
		return m.Status.State == "Stopped", nil
	})
	setPower(t, vmA, "On")
	rec.PowerOnRefused = waitAuthorityRefusal(t, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch))
	if st := machine(t, vmA).Status.State; st != "Stopped" {
		t.Errorf("vm-a is %s after its refused power-on, want Stopped", st)
	}

	// The operator: a confirmation of another loss confirms nothing.
	annotateCell(t, harness.CellB, harness.ExclusionConfirmed, staleLoss)
	time.Sleep(20 * time.Second)
	nothingRecovered("after a confirmation of another loss")
	waitMachine(t, vmA, time.Minute, "vm-a to await the exclusion still", awaitingExclusion(m.Status.Epoch))

	// The current loss's confirmation fences and recovers vm-a into cell-a.
	annotateCell(t, harness.CellB, harness.ExclusionConfirmed, loss)
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, m.Status.Epoch), "CellLost", env.NodeIPs[target])
	rec.FencedSeconds = time.Since(partitioned).Seconds()
	waitRecovered(t, vmA, m.Status.Epoch, otherCellAHost(t, s.lostHost))
	rec.RecoveredSeconds = time.Since(partitioned).Seconds()
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the recovery vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the recovery vm-a's data area (written in the partition) hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)

	// cell-b deletes the copy central retired, while it is still Lost.
	copiesGone(t, harness.CellB, vmA)
	if cc := computeCell(t, harness.CellB); harness.LossID(cc) != loss {
		t.Fatalf("cell-b's Lost went before its readmission: %+v", cc.Status.Conditions)
	}
	if a := authority(t, harness.CellB); a.Valid(time.Now()) {
		t.Fatalf("cell-b holds an authority before its readmission: %s", a)
	}

	// The operator releases the host's storage fence, then readmits cell-b.
	waitMappingsOn(t, target, 0)
	rec.ReleasedFence = releaseCellFence(t, env.NodeIPs[target])
	if st := machine(t, vmD).Status.State; st == "Running" {
		t.Fatalf("vm-d runs before cell-b's readmission")
	}
	waitUnplaced(t, vmD, "1 lost")
	annotateCell(t, harness.CellB, harness.Readmit, loss)
	eventually(t, 3*time.Minute, "cell-b's readmission", func() (bool, string, error) {
		cc := computeCell(t, harness.CellB)
		l := cellHeartbeat(t, harness.CellB)
		return !harness.IsTrue(cc.Status.Conditions, "Lost") && l.Metadata.Annotations[harness.CellLostMarker] == "" &&
				l.Metadata.Annotations[harness.CellReadmitted] == loss,
			fmt.Sprintf("conditions %+v, Lease annotations %v", cc.Status.Conditions, l.Metadata.Annotations), nil
	})
	rec.AuthorityAfterReadmit = waitAuthority(t, harness.CellB, 3*time.Minute)
	rec.ReadmittedSeconds = time.Since(partitioned).Seconds()

	// Both address fences of the host are gone (evpn's ended with vm-a's
	// recovery, Ceph's with the release): its providers are ready for it.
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
	return machineManifest(name, cell, true, nic{harness.NetworkClass, evpnRef})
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

// waitAuthorityRefusal waits until central's instance name reports
// Ready=False/AuthorityUnavailable (the broker reflects the cell copy's
// refusal), and returns its message.
func waitAuthorityRefusal(t *testing.T, name string) string {
	t.Helper()
	var msg string
	eventually(t, 3*time.Minute, name+"'s activation to be refused for want of authority", func() (bool, string, error) {
		var i instance
		if err := env.Get(ctx, &i, "-n", ns, harness.ResMachineInstance, name); err != nil {
			return false, "", err
		}
		c := harness.ConditionOf(i.Status.Conditions, "Ready")
		if c != nil && c.Status == "False" && c.Reason == harness.ReasonAuthorityUnavailable {
			msg = c.Message
			return true, "", nil
		}
		return false, fmt.Sprintf("%+v", i.Status.Conditions), nil
	})
	return msg
}

// annotateCell sets the operator's annotation key to value on central's
// ComputeCell c.
func annotateCell(t *testing.T, c *harness.Cell, key, value string) {
	t.Helper()
	kubectl(t, "annotate", "--overwrite", harness.ResComputeCell, c.Name, key+"="+value)
}

// copiesGone waits until cell c holds no live copy of Machine name's
// instances.
func copiesGone(t *testing.T, c *harness.Cell, name string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("%s's copies of %s's instances to be gone", c.Name, name), func() (bool, string, error) {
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

// releaseCellFence releases, as the operator does once nothing of the
// cell's old work runs (provider-ceph docs/operations.md, "Releasing a
// fence"), the Ceph provider's obligations on the address range of the
// host at ip that the CellLost Fence blocklisted, and returns what the
// provider printed. The suite verified the evidence: the partitioned
// cell's copy stopped, was deleted, and its host maps nothing any more.
// The provider has no evidence for that (unmapped is an attachment's
// only), so the release names physically-fenced, the host cut off
// behind a controlled return, which the partition and readmission are.
func releaseCellFence(t *testing.T, ip string) string {
	t.Helper()
	out, err := env.FenceCLI(ctx, "list")
	if err != nil {
		t.Fatalf("listing the fence obligations: %v\n%s", err, out)
	}
	seq, all, err := harness.ParseFenceList(out)
	if err != nil {
		t.Fatal(err)
	}
	host := harness.HostObligations(all, ip, "CellLost")
	if len(host) == 0 {
		t.Fatalf("no CellLost obligation of host/%s:\n%s", ip, out)
	}
	args := []string{"--as-of=" + seq, "--evidence=physically-fenced",
		"--note=e2e CellDisconnect: the partitioned cell's leftover copy stopped and deleted, its host maps nothing; verified by the suite"}
	for _, o := range host {
		args = append(args, "--obligation="+o.ID)
	}
	rel, err := env.FenceCLI(ctx, "release", args...)
	if err != nil {
		t.Fatalf("releasing %v: %v\n%s", host, err, rel)
	}
	if out, err := env.FenceCLI(ctx, "incidents"); err != nil {
		t.Errorf("the provider reports fence incidents after the release: %v\n%s", err, out)
	}
	return strings.TrimSpace(rel)
}
