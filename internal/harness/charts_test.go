// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

// A cell's releases go into its namespace, with its name and
// NodePort; it reaches central only at the external endpoint; its
// computelets, its cloud-hypervisor and its bridge agent run on its own
// hosts only.
func TestCellReleases(t *testing.T) {
	e := &Env{Repo: "/r", Charts: "/c", Tags: map[string]string{"ectobase": "core1", "ch": "ch1", "bridge": "br1"},
		NodeIPs: map[string]string{InfraNode: "172.18.0.3"}}
	rs := cellReleases(e, CellB, `[{"name":"h"}]`)
	if len(rs) != 3 {
		t.Fatalf("%d releases, want core, cloud-hypervisor and bridge", len(rs))
	}
	onCell := `{"ectobase.dev/host":"true","ectobase.dev/cell":"cell-b"}`
	core, ch, bridge := strings.Join(rs[0], " "), strings.Join(rs[1], " "), strings.Join(rs[2], " ")
	for _, want := range []string{
		"install ectobase /c/ectobase -n ectobase-cell-b -f /r/values/ectobase-cell.yaml",
		"cell.name=cell-b", "cell.service.nodePort=30444",
		"cell.server=https://172.18.0.3:30444", "cell.central.server=https://central.e2e:6443",
		`cell.hosts=[{"name":"h"}]`, "computelet.nodeSelector=" + onCell,
	} {
		if !strings.Contains(core, want) {
			t.Errorf("the core release lacks %q: %s", want, core)
		}
	}
	for _, want := range []string{"install ch /c/ch -n ectobase-cell-b -f /r/values/ch.yaml", "image.tag=ch1", "machineruntime.nodeSelector=" + onCell} {
		if !strings.Contains(ch, want) {
			t.Errorf("the cloud-hypervisor release lacks %q: %s", want, ch)
		}
	}
	for _, want := range []string{"install bridge /c/bridge -n ectobase-cell-b --skip-crds -f /r/values/bridge.yaml", "image.tag=br1",
		"controller.enabled=false", "node.nodeSelector=" + onCell} {
		if !strings.Contains(bridge, want) {
			t.Errorf("the bridge release lacks %q: %s", want, bridge)
		}
	}
	for _, r := range rs {
		if slices.Contains(r, "--wait") {
			t.Errorf("a cell release is awaited (its pods wait for one another): %v", r)
		}
	}
}
