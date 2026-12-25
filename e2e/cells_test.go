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

// cellHeartbeat is cell c's heartbeat Lease in central.
func cellHeartbeat(t *testing.T, c *harness.Cell) harness.Lease {
	t.Helper()
	var l harness.Lease
	if err := env.Get(ctx, &l, "-n", harness.CellNamespace, harness.ResLease, harness.CellLease(c.Name)); err != nil {
		t.Fatal(err)
	}
	return l
}

// computeCell is central's ComputeCell of cell c.
func computeCell(t *testing.T, c *harness.Cell) harness.ComputeCell {
	t.Helper()
	var cc harness.ComputeCell
	if err := env.Get(ctx, &cc, harness.ResComputeCell, c.Name); err != nil {
		t.Fatal(err)
	}
	return cc
}

// powerCycle powers Machine name off and on again; it must come back on
// host, rebooted (a new boot id), with its address.
func powerCycle(t *testing.T, name, host string) {
	t.Helper()
	g := guest(t, name)
	boot := bootID(t, g)
	ip, mac := address(t, g)
	setPower(t, name, "Off")
	waitMachine(t, name, 5*time.Minute, name+" to stop", func(m harness.Machine) (bool, error) {
		return m.Status.State == "Stopped", nil
	})
	setPower(t, name, "On")
	waitMachine(t, name, 5*time.Minute, name+" to run again on "+host, running(host))
	g = guest(t, name)
	if id := bootID(t, g); id == boot {
		t.Fatalf("%s kept its boot id %s across the power cycle: it never rebooted", name, boot)
	}
	if i, m := address(t, g); i != ip || m != mac {
		t.Errorf("after the power cycle %s has %s and %s, want %s and %s", name, i, m, ip, mac)
	}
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
		ok := s.ExecutionEpoch > s.Epoch && s.ExecutionEpoch <= s.DelegatedUpToEpoch &&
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
