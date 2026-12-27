// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

// A cell's releases go into its namespace, with its name and NodePort. What runs on hosts
// runs on the cell's own only.
func TestCellReleases(t *testing.T) {
	e := &Env{Repo: "/r", Charts: "/c", Tags: map[string]string{"ectobase": "core1", "ch": "ch1", "ceph": "ceph1"},
		NodeIPs: map[string]string{InfraNode: "172.18.0.3", CellB.Hosts[0]: "172.18.0.6"}}
	hosts := hostReleases(e, CellB)
	if len(hosts) != 2 {
		t.Fatalf("%d releases for the hosts, want cloud-hypervisor and ceph's volumeplugin", len(hosts))
	}
	for name, c := range map[string]struct {
		release []string
		want    []string
	}{
		"core": {cellRelease(e, CellB), []string{
			"install ectobase /c/ectobase -n ectobase-cell-b -f /r/values/ectobase-cell.yaml", "image.tag=core1",
			"cell.name=cell-b", "cell.service.nodePort=30444",
			"cell.server=https://172.18.0.3:30444",
			`cell.hosts=[{"name":"ectobase-e2e-worker4","node":"ectobase-e2e-worker4","storageAddresses":["172.18.0.6"]}]`,
			`computelet.nodeSelector={"ectobase.dev/host":"true","ectobase.dev/cell":"cell-b"}`,
		}},
		"cloud-hypervisor": {hosts[0], []string{
			"install ch /c/ch -n ectobase-cell-b -f /r/values/ch.yaml", "image.tag=ch1",
			`machineruntime.hosts=[{"name":"ectobase-e2e-worker4","node":"ectobase-e2e-worker4"}]`,
		}},
		"ceph's volumeplugin": {hosts[1], []string{
			"install ceph-hosts /c/ceph -n ectobase-cell-b -f /r/values/ceph-hosts.yaml", "image.tag=ceph1",
			`volumeplugin.hosts=[{"name":"ectobase-e2e-worker4","node":"ectobase-e2e-worker4"}]`,
		}},
	} {
		got := strings.Join(c.release, " ")
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("the release of %s lacks %q: %s", name, want, got)
			}
		}
		if slices.Contains(c.release, "--wait") {
			t.Errorf("a cell release is awaited (its pods wait for one another): %s", got)
		}
	}
}
