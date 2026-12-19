// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"maps"
	"slices"
	"testing"
)

// TestImageTargets lists, for every image, exactly the nodes it goes to:
// a node missing from an entry must not get the image (a worker never
// gets a control plane's, central never gets a host's).
func TestImageTargets(t *testing.T) {
	central := map[string][]string{CentralCluster: {"ectobase-central-control-plane"}}
	poolCPs := map[string][]string{
		PoolACluster: {"ectobase-pool-a-control-plane"},
		PoolBCluster: {"ectobase-pool-b-control-plane"},
	}
	hosts := map[string][]string{
		PoolACluster: {"ectobase-pool-a-worker", "ectobase-pool-a-worker2"},
		PoolBCluster: {"ectobase-pool-b-worker"},
	}
	allCPs := map[string][]string{
		CentralCluster: {"ectobase-central-control-plane"},
		PoolACluster:   {"ectobase-pool-a-control-plane"},
		PoolBCluster:   {"ectobase-pool-b-control-plane"},
	}
	want := map[string]map[string][]string{
		"image-ectobase-etcd":                    allCPs,
		"image-ectobase-apiserver":               allCPs,
		"image-ectobase-controller-manager":      central,
		"image-ectobase-broker":                  poolCPs,
		"image-ectobase-cell-scheduler":          poolCPs,
		"image-ectobase-cell-controller-manager": poolCPs,
		"image-ectobase-credential-agent":        poolCPs,
		"image-ectobase-computelet":              hosts,
		"image-ectobase-ceph-volumeprovider":     central,
		"image-ectobase-ceph-volumeplugin":       hosts,
		"image-ectobase-ch-machineruntime":       hosts,
		"image-ectobase-evpn-controller":         central,
		"image-ectobase-evpn-rr":                 central,
		"image-ectobase-evpn-node":               hosts,
	}
	if len(Images) != len(want) {
		t.Errorf("%d images, the table has %d", len(Images), len(want))
	}
	for _, img := range Images {
		w, ok := want[img.Attr]
		if !ok {
			t.Errorf("%s is not in the table", img.Attr)
			continue
		}
		if got := img.Targets(); !maps.EqualFunc(got, w, slices.Equal[[]string]) {
			t.Errorf("%s targets %v, want %v", img.Attr, got, w)
		}
	}
}

func TestEveryRepoHasAnImage(t *testing.T) {
	repos := map[string]bool{}
	for _, img := range Images {
		repos[img.Repo] = true
	}
	for _, r := range []string{"ectobase", "ceph", "ch", "evpn"} {
		if !repos[r] {
			t.Errorf("no image of %s: its tag would be unknown", r)
		}
	}
}
