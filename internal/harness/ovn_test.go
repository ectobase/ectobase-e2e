// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

func TestOVNIsOptIn(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv(OVNEnv, v)
		if got, err := OVNWanted(); err != nil || got != want {
			t.Errorf("%s=%q: %v, %v; want %v", OVNEnv, v, got, err, want)
		}
		if err := (&Env{OVN: want}).CheckOptIns(); err != nil {
			t.Errorf("%s=%q on such an environment: %v", OVNEnv, v, err)
		}
		if err := (&Env{OVN: !want}).CheckOptIns(); err == nil {
			t.Errorf("%s=%q passes on an environment made with the opposite", OVNEnv, v)
		}
	}
}

// Off, nothing of OVN is built, installed or waited for. On, each list has it besides what
// the suite always has, and evpn stays the network of the other tests.
func TestOVNLists(t *testing.T) {
	off := &Env{Repo: "/r", Charts: "/c", NodeIPs: map[string]string{InfraNode: "10.0.0.2"}}
	on := *off
	on.OVN, on.Tags = true, map[string]string{"ovn": "abc"}
	if len(off.images()) != len(Images) || len(on.images()) != len(Images)+5 {
		t.Errorf("%d images off, %d on; the suite has %d", len(off.images()), len(on.images()), len(Images))
	}
	if slices.Contains(off.modules(), "openvswitch") || !slices.Contains(on.modules(), "openvswitch") || !slices.Contains(on.modules(), "geneve") {
		t.Errorf("modules off: %v, on: %v", off.modules(), on.modules())
	}
	if len(off.cellProviders()) != 2 || len(on.cellProviders()) != 3 {
		t.Errorf("providers of the cells off: %v, on: %v", off.cellProviders(), on.cellProviders())
	}
	if len(off.centralProviders()) != 2 || len(on.centralProviders()) != 3 {
		t.Errorf("central's providers off: %v, on: %v", off.centralProviders(), on.centralProviders())
	}
	offReleases, onReleases := hostReleases(off, CellA), hostReleases(&on, CellA)
	if len(onReleases) != len(offReleases)+1 {
		t.Fatalf("%d releases in a cell off, %d on", len(offReleases), len(onReleases))
	}
	want := []string{"install", "ovn", "/c/ovn", "-n", CellA.Namespace, "-f", "/r/values/ovn-cell.yaml", "--set", "image.tag=abc",
		"--set", "server=https://10.0.0.2:30643", "--timeout", "5m", "--set", "node.cell=cell-a", "--set-json",
		`node.hosts=[{"name":"ectobase-e2e-worker2","node":"ectobase-e2e-worker2"},{"name":"ectobase-e2e-worker3","node":"ectobase-e2e-worker3"}]`}
	if got := onReleases[len(onReleases)-1]; !slices.Equal(got, want) {
		t.Errorf("the release in cell-a:\n%q\nwant\n%q", got, want)
	}
}

// A host without OVN's plugin is not ready for the environment that has it.
func TestHostNeedsTheOVNPlugin(t *testing.T) {
	var h Host
	h.Metadata.Name = "h"
	h.Status.NetworkPlugins = []HostPlugin{{Name: NetworkPlugin, Ready: true}}
	h.Status.VolumePlugins = []HostPlugin{{Name: "ceph.ectobase.dev", Ready: true, Drivers: []string{VolumeDriver}}}
	if err := (&Env{OVN: true}).providersNotReady(h, nil); err == nil || !strings.Contains(err.Error(), "the Host h has no Ready network plugin ovn.ectobase.dev") {
		t.Errorf("a host without the plugin of OVN: %v", err)
	}
}
