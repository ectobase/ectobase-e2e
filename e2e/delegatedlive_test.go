// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// TestDelegatedLiveMigration is TestLiveMigration's move between cells, of a Machine
// that its cell runs by itself. It needs an environment of its own, with live migration
// and delegation on (make e2e-delegated-live-migration, harness.DelegationEnv).
func TestDelegatedLiveMigration(t *testing.T) {
	if !env.LiveMigration || !env.Delegation {
		t.Fatalf("this environment has live migration %v (%s) and delegation %v (%s); the scenario needs both (make e2e-delegated-live-migration)",
			env.LiveMigration, harness.LiveMigrationEnv, env.Delegation, harness.DelegationEnv)
	}
	runScenarios(t, []scenario{
		{"DelegatedLiveMigrationBetweenCells", testDelegatedLiveBetweenCells},
		{"Cleanup", func(t *testing.T) { cleanup(t, vmL, vmP) }},
	})
}

// testDelegatedLiveBetweenCells: vm-l is delegated to cell-a, and moves live to cell-b
// because its operator asks for it in central. The model is core's simulated scenario
// cells-live, with real guests, Ceph and evpn here.
//
// All that testLiveMigration names holds here too (movesLive): one running guest and one
// writer at any time, every acknowledged write on the disk, the guest's memory, the
// peer's pings, the times, and nothing left of the source. Besides:
//   - who has the Machine: cell-a before the move, by central's word and its own, nobody
//     while the guest is on its way, and cell-b after it (isDelegatedTo, checkHandover);
//   - the source gave the Machine up and the target took it over, each in its cell's own
//     record, and cell-b did not say so while the source's guest still ran;
//   - central holds the one assignment to cell-b, and cell-b that and its one run: the
//     old assignment, the old run and the place that central held are gone everywhere,
//     and no Fence was needed, neither central's nor a cell's.
//
// Everything seen is recorded in
// artifacts/record/delegated-live-migration-between-cells-<UTC time>.json.
func testDelegatedLiveBetweenCells(t *testing.T) {
	apply(t, networkYAML())
	apply(t, volumeYAML(vmL)+"---\n"+volumeYAML(vmP))
	waitVolume(t, vmL+"-root")
	waitVolume(t, vmP+"-root")
	apply(t, machineOfClass(harness.DelegatedClass, vmL, harness.CellA.Name, true, nic{harness.NetworkClass, evpnRef})+
		"---\n"+pinnedMachineYAML(vmP, harness.CellB.Name))
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	waitMachine(t, vmP, 10*time.Minute, vmP+" to run on cell-b", running(cellHosts(t, harness.CellB.Name)...))
	to := cellHosts(t, harness.CellB.Name)[0]
	peerToCellA(t, m.Status.Host, to)
	m = isDelegatedTo(t, vmL, harness.CellA)

	before := fmt.Sprintf("%s.e%d", vmL, m.Status.Epoch)
	oldGrants := grantsOfInstance(t, before)
	rec := movesLive(t, m, to, "delegated-live-migration-between-cells", func() { moveToCell(t, vmL, m.Status.Epoch, "Live", harness.CellB, "") })
	rec.checkHandover(t, harness.CellA, harness.CellB)
	isDelegatedTo(t, vmL, harness.CellB)
	isolatedMigratedGrants(t, before, oldGrants, fmt.Sprintf("%s.e%d", vmL, rec.TargetEpoch))
	nothingInCell(t, harness.CellA, m.Metadata.UID)
	onlyAtEvpn(t, m.Metadata.UID, rec.TargetRun)
	for _, c := range harness.Cells { // central's: checkAttempt
		gone(t, c, harness.ResFence, time.Minute)
	}
	t.Logf("downtime %.3f s, the peer's outage %.1f s, the whole move %.1f s", rec.DowntimeSeconds, rec.OutageSeconds, rec.DurationSeconds)
}

// isDelegatedTo waits until central and cell c both show that c has the Machine name
// and runs it, and that nothing else of it is there: in central one MachineInstance, the
// assignment, and in c that and the one run that c made of it.
func isDelegatedTo(t *testing.T, name string, c *harness.Cell) harness.Machine {
	t.Helper()
	var m harness.Machine
	eventually(t, 2*time.Minute, fmt.Sprintf("%s to have the Machine %s, and nothing else to be left of it", c.Name, name), func() (bool, string, error) {
		var err error
		if m, err = env.Machine(ctx, ns, name); err != nil {
			return false, "", err
		}
		s := m.Status
		state := []string{fmt.Sprintf("central: epoch %d up to %d, execution epoch %d, responsible %q since epoch %d", s.Epoch, s.DelegatedUpToEpoch, s.ExecutionEpoch, s.Responsible, sinceEpoch(s.Responsible))}
		ready := harness.ConditionOf(s.Conditions, "DelegationReady")
		ok := s.Delegated() && s.ExecutionEpoch > s.Epoch && s.ExecutionEpoch <= s.DelegatedUpToEpoch &&
			s.Responsible.String() == c.Name && sinceEpoch(s.Responsible) == s.Epoch+1 &&
			ready != nil && ready.Status == "True" && ready.Reason == "Delegated" && harness.IsTrue(s.Conditions, "LocalEpochsAvailable")
		assignment, run := fmt.Sprintf("%s.e%d", name, s.Epoch), fmt.Sprintf("%s.e%d", name, s.ExecutionEpoch)
		for _, in := range []struct {
			cell *harness.Cell
			want []string
		}{
			{central, []string{assignment + " Assignment " + c.Name}},
			{c, []string{assignment + " Assignment " + c.Name, run + " Execution "}},
		} {
			var l harness.List[harness.Instance]
			if err := env.RuntimeGet(ctx, in.cell, &l, "-n", ns, harness.ResMachineInstance, "-l", machineUIDLabel+"="+m.Metadata.UID); err != nil {
				return false, "", err
			}
			var got []string
			for _, i := range l.Items {
				got = append(got, fmt.Sprintf("%s %s %s", i.Metadata.Name, i.Spec.Role, i.Status.Responsible))
			}
			slices.Sort(got)
			slices.Sort(in.want)
			ok = ok && slices.Equal(got, in.want)
			state = append(state, fmt.Sprintf("%s: %q, want %q", in.cell, got, in.want))
		}
		return ok, strings.Join(state, "; ") + fmt.Sprintf("; conditions %+v", s.Conditions), nil
	})
	return m
}

func sinceEpoch(r *harness.Responsible) int64 {
	if r == nil {
		return 0
	}
	return r.SinceEpoch
}

// checkHandover fails unless what was seen of who has the Machine, in central and in each
// cell, is one handover from the cell from to the cell to.
//
// The watches of two APIs do not show which of two things came first (seenAtOnce), but a
// state was never seen before it was there. So what is compared here is only that: cell to
// said that it has the Machine after the source's guest ran last.
func (r *moveRecord) checkHandover(t *testing.T, from, to *harness.Cell) {
	t.Helper()
	// said are the distinct values of what, one after the other, that scope showed.
	said := func(scope *harness.Cell, what func(moveEvent) string) []string {
		var out []string
		for _, e := range r.Events {
			if e.Scope != scope.String() || (e.Kind != "Machine" && e.Role != "Assignment") || (scope == central) != (e.Kind == "Machine") {
				continue
			}
			if v := what(e); v != "" && (len(out) == 0 || out[len(out)-1] != v) {
				out = append(out, v)
			}
		}
		return out
	}
	responsible := func(e moveEvent) string { return e.Responsible.String() }
	part := func(e moveEvent) string {
		if e.CellHandover == nil {
			return ""
		}
		if e.CellHandover.AttemptID != r.AttemptID {
			return "another attempt's " + e.CellHandover.State
		}
		return e.CellHandover.State
	}
	onItsWay := "->" + to.Name
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"central said that the Machine's cell is", said(central, responsible), []string{from.Name, onItsWay, to.Name}},
		{from.Name + " said that the Machine's cell is", said(from, responsible), []string{from.Name, onItsWay}},
		{to.Name + " said that the Machine's cell is", said(to, responsible), []string{to.Name}},
		{from.Name + "'s part in the move was", said(from, part), []string{"Sending", "Left"}},
		{to.Name + "'s part in the move was", said(to, part), []string{"Receiving", "TookOver"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s %q, want %q", c.what, c.got, c.want)
		}
	}
	for _, e := range r.Events {
		if e.Scope == to.Name && e.Responsible.String() == to.Name {
			if !e.At.After(r.SourceStoppedAt) {
				t.Errorf("%s said at %v that it has the Machine, and the source's guest ran until %v", to.Name, e.At, r.SourceStoppedAt)
			}
			break
		}
	}
}
