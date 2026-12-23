// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"testing"
)

// TestImageTargets lists, for every image, exactly the nodes it goes to:
// the control plane never gets one, the infra worker never a host's, a
// host never central's or a cell control plane's.
func TestImageTargets(t *testing.T) {
	infra := []string{"ectobase-e2e-worker"}
	hosts := []string{"ectobase-e2e-worker2", "ectobase-e2e-worker3", "ectobase-e2e-worker4"}
	want := map[string][]string{
		"image-ectobase-etcd":                    infra,
		"image-ectobase-apiserver":               infra,
		"image-ectobase-controller-manager":      infra,
		"image-ectobase-broker":                  infra,
		"image-ectobase-cell-scheduler":          infra,
		"image-ectobase-cell-controller-manager": infra,
		"image-ectobase-credential-agent":        infra,
		"image-ectobase-computelet":              hosts,
		"image-ectobase-ceph-volumeprovider":     infra,
		"image-ectobase-ceph-volumeplugin":       hosts,
		"image-ectobase-ch-machineruntime":       hosts,
		"image-ectobase-evpn-controller":         infra,
		"image-ectobase-evpn-rr":                 infra,
		"image-ectobase-evpn-node":               hosts,
		"image-ectobase-bridge-controller":       infra,
		"image-ectobase-bridge-node":             hosts,
		"image-e2e-hostkit":                      infra,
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
		if got := img.Targets(); !slices.Equal(got, w) {
			t.Errorf("%s targets %v, want %v", img.Attr, got, w)
		}
	}
}

func TestEveryRepoHasAnImage(t *testing.T) {
	repos := map[string]bool{}
	for _, img := range Images {
		repos[img.Repo] = true
	}
	for _, r := range []string{"ectobase", "ceph", "ch", "evpn", "bridge"} {
		if !repos[r] {
			t.Errorf("no image of %s: its tag would be unknown", r)
		}
	}
}
