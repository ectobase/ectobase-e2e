// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCellOfPool(t *testing.T) {
	for pool, want := range map[string]string{"pool-a": "cell-a", "pool-b": "cell-b"} {
		if got := Cell(pool); got != want {
			t.Errorf("Cell(%q) = %q, want %q", pool, got, want)
		}
	}
	// "default" is a reserved cell name (the cells' namespace's default
	// ServiceAccount is no cell's principal).
	for _, c := range PoolClusters {
		if Cell(Pool(c)) == "default" {
			t.Errorf("the cell of %s is the reserved name default", c)
		}
	}
}

func TestCellManifest(t *testing.T) {
	m := string(cellManifest("cell-a", "pool-a"))
	for _, want := range []string{"kind: ComputeCell", "apiVersion: compute.ectobase.dev/v1alpha1", "name: cell-a", "pool: pool-a"} {
		if !strings.Contains(m, want) {
			t.Errorf("the ComputeCell lacks %q:\n%s", want, m)
		}
	}
}

func TestPoolManifest(t *testing.T) {
	m := string(poolManifest("pool-a", "cell-a", "0b9a7c1e-uid"))
	for _, want := range []string{
		"kind: MachinePool", "apiVersion: compute.ectobase.dev/v1alpha1", "name: pool-a",
		// The evpn fabric's label (provider-evpn docs/operations.md).
		"evpn.ectobase.dev/fabric: default",
		"cellRef:", "name: cell-a", "uid: 0b9a7c1e-uid",
	} {
		if !strings.Contains(m, want) {
			t.Errorf("the MachinePool lacks %q:\n%s", want, m)
		}
	}
}

func TestCellNotReady(t *testing.T) {
	cell := func(conds ...Condition) ComputeCell {
		var c ComputeCell
		c.Metadata.Name = "cell-a"
		c.Status.Conditions = conds
		return c
	}
	all := []Condition{
		{Type: "Registered", Status: "True"}, {Type: "Connected", Status: "True"},
		{Type: "HealthReported", Status: "True"}, {Type: "SchedulingReady", Status: "True"},
		{Type: "RecoveryControllerReady", Status: "True"},
	}
	if err := cellNotReady(cell(all...)); err != nil {
		t.Errorf("a cell with all five conditions True: %v", err)
	}
	for i, c := range all {
		missing := slices.Delete(slices.Clone(all), i, i+1)
		if err := cellNotReady(cell(missing...)); err == nil || !strings.Contains(err.Error(), c.Type) {
			t.Errorf("a cell without %s: %v; want an error naming it", c.Type, err)
		}
		down := slices.Clone(all)
		down[i] = Condition{Type: c.Type, Status: "False", Reason: "Why", Message: "because"}
		if err := cellNotReady(cell(down...)); err == nil || !strings.Contains(err.Error(), "Why") || !strings.Contains(err.Error(), "because") {
			t.Errorf("a cell with %s False: %v; want its reason and message", c.Type, err)
		}
	}
}

func TestCellBootstrapTokenArgs(t *testing.T) {
	if credentialLifetime != 7*24*time.Hour {
		t.Fatalf("credentialLifetime = %v; want 7 days", credentialLifetime)
	}
	args := cellBootstrapTokenArgs(PoolACluster)
	want := []string{"-n", "ectobase-cell-agents", "create", "token", "cell-a", "--duration=168h0m0s"}
	if !slices.Equal(args, want) {
		t.Errorf("cellBootstrapTokenArgs = %v, want %v", args, want)
	}
}

func TestCellProcessesNotReady(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	lease := func(name, holder string, renewedAgo time.Duration) Lease {
		var l Lease
		l.Metadata.Name = name
		l.Spec.HolderIdentity = holder
		l.Spec.LeaseDurationSeconds = 20
		l.Spec.RenewTime = now.Add(-renewedAgo).Format("2006-01-02T15:04:05.000000Z07:00")
		return l
	}
	ok := func() []Lease {
		return []Lease{
			lease("ectobase-broker.ectobase.dev", "b_1", time.Second),
			lease("ectobase-cell-scheduler.ectobase.dev", "s_1", time.Second),
			lease("ectobase-cell-scheduler-progress", "s_1", 3*time.Second),
			lease("ectobase-cell-controller-manager.ectobase.dev", "c_1", time.Second),
			lease("ectobase-cell-controller-manager-progress", "c_1", 3*time.Second),
		}
	}
	if err := cellProcessesNotReady(ok(), now); err != nil {
		t.Errorf("all three elected and progressing: %v", err)
	}
	for _, c := range []struct {
		name   string
		change func([]Lease) []Lease
		want   string
	}{
		{"no broker Lease", func(l []Lease) []Lease { return l[1:] }, "ectobase-broker.ectobase.dev"},
		{"no scheduler holder", func(l []Lease) []Lease { l[1].Spec.HolderIdentity = ""; return l }, "no holder"},
		{"shared holder", func(l []Lease) []Lease {
			l[3].Spec.HolderIdentity, l[4].Spec.HolderIdentity = "s_1", "s_1"
			return l
		}, "both held by s_1"},
		{"no progress Lease", func(l []Lease) []Lease { return l[:4] }, "ectobase-cell-controller-manager-progress"},
		{"progress held by another", func(l []Lease) []Lease { l[2].Spec.HolderIdentity = "s_0"; return l }, `held by "s_0"`},
		{"stale progress", func(l []Lease) []Lease { l[4] = lease(l[4].Metadata.Name, "c_1", 21*time.Second); return l }, "renewed 21s ago"},
	} {
		if err := cellProcessesNotReady(c.change(ok()), now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error with %q", c.name, err, c.want)
		}
	}
}
