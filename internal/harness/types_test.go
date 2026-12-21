// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"testing"
)

func TestConditions(t *testing.T) {
	conds := []Condition{{Type: "Ready", Status: "True"}, {Type: "Lost", Status: "False", Reason: "x"}}
	if c := ConditionOf(conds, "Lost"); c == nil || c.Reason != "x" {
		t.Errorf("ConditionOf(Lost) = %+v", c)
	}
	if ConditionOf(conds, "Gone") != nil {
		t.Error("ConditionOf a missing type is not nil")
	}
	if !IsTrue(conds, "Ready") || IsTrue(conds, "Lost") || IsTrue(conds, "Gone") {
		t.Error("IsTrue is wrong")
	}
}

func TestFenceEnforced(t *testing.T) {
	var f Fence
	if err := json.Unmarshal([]byte(`{
	  "metadata": {"name": "vm-a.e3", "namespace": "e2e", "uid": "u"},
	  "spec": {"epoch": 3, "reason": "HostLost", "enforcers": ["evpn.ectobase.dev", "volumepool/ceph-a"], "hostAddresses": ["172.18.0.3"]},
	  "status": {"enforcers": [{"name": "evpn.ectobase.dev", "phase": "Enforced"}], "conditions": [{"type": "Complete", "status": "False"}]}
	}`), &f); err != nil {
		t.Fatal(err)
	}
	if f.Spec.Reason != "HostLost" || f.Spec.HostAddresses[0] != "172.18.0.3" {
		t.Errorf("decoded %+v", f.Spec)
	}
	if f.Enforced() {
		t.Error("Enforced with volumepool/ceph-a missing")
	}
	f.Status.Enforcers = append(f.Status.Enforcers, EnforcerStatus{Name: "volumepool/ceph-a", Phase: "Enforced"})
	if !f.Enforced() {
		t.Error("not Enforced with both enforcers Enforced")
	}
}

func TestComputeCellAllocatable(t *testing.T) {
	var cc ComputeCell
	if err := json.Unmarshal([]byte(`{"metadata": {"name": "cell-a"}, "status": {"classes": [{"name": "e2e-small", "allocatable": 8, "allocated": 1}]}}`), &cc); err != nil {
		t.Fatal(err)
	}
	if got := cc.Allocatable("e2e-small"); got != 8 {
		t.Errorf("Allocatable = %d, want 8", got)
	}
	if got := cc.Allocatable("other"); got != 0 {
		t.Errorf("Allocatable of an unoffered class = %d, want 0", got)
	}
}

func TestMachineDecodes(t *testing.T) {
	var m Machine
	if err := json.Unmarshal([]byte(`{
	  "metadata": {"name": "vm-a", "namespace": "e2e", "uid": "mu", "annotations": {"compute.ectobase.dev/migrate": "2"}},
	  "spec": {"power": "On"},
	  "status": {"state": "Running", "host": "ectobase-cell-a-worker", "epoch": 2,
	             "migration": {"phase": "", "mode": "Live", "targetEpoch": 2},
	             "conditions": [{"type": "Migration", "status": "True", "reason": "Succeeded"}]}
	}`), &m); err != nil {
		t.Fatal(err)
	}
	if m.Metadata.UID != "mu" || m.Status.State != "Running" || m.Status.Epoch != 2 || m.Status.Migration.Mode != "Live" ||
		!IsTrue(m.Status.Conditions, "Migration") || m.Metadata.Annotations["compute.ectobase.dev/migrate"] != "2" {
		t.Errorf("decoded %+v", m)
	}
}
