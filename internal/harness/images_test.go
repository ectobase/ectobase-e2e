// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"maps"
	"slices"
	"testing"
)

func image(t *testing.T, attr string) Image {
	t.Helper()
	for _, img := range Images {
		if img.Attr == attr {
			return img
		}
	}
	t.Fatalf("no image %s", attr)
	return Image{}
}

func TestImageTargets(t *testing.T) {
	for attr, want := range map[string]map[string][]string{
		"image-ectobase-etcd": {
			CentralCluster: {"ectobase-central-control-plane"},
			PoolACluster:   {"ectobase-pool-a-control-plane"},
			PoolBCluster:   {"ectobase-pool-b-control-plane"},
		},
		"image-ectobase-poollet": {
			PoolACluster: {"ectobase-pool-a-worker", "ectobase-pool-a-worker2"},
			PoolBCluster: {"ectobase-pool-b-worker"},
		},
		"image-ectobase-ceph-volumepoollet": {
			CentralCluster: {"ectobase-central-control-plane"},
		},
		"image-ectobase-broker": {
			PoolACluster: {"ectobase-pool-a-control-plane"},
			PoolBCluster: {"ectobase-pool-b-control-plane"},
		},
	} {
		got := image(t, attr).Targets()
		if !maps.EqualFunc(got, want, slices.Equal[[]string]) {
			t.Errorf("%s targets %v, want %v", attr, got, want)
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
