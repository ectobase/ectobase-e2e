// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"strings"
	"testing"
)

func TestNotServing(t *testing.T) {
	ceph, evpn := ServingProvider{"VolumePool", "ceph-a"}, ServingProvider{"NetworkPlugin", "evpn.ectobase.dev"}
	for name, c := range map[string]struct {
		serving []ServingProvider
		want    []string
	}{
		"both":            {[]ServingProvider{evpn, ceph}, nil},
		"no ceph":         {[]ServingProvider{evpn}, []string{"the VolumePool ceph-a does not serve cell-b"}},
		"none":            {nil, []string{"the VolumePool ceph-a", "the NetworkPlugin evpn.ectobase.dev"}},
		"of another kind": {[]ServingProvider{ceph, {"VolumePool", evpn.Name}}, []string{"the NetworkPlugin evpn.ectobase.dev does not serve cell-b"}},
	} {
		var cc ComputeCell
		cc.Metadata.Name, cc.Status.ServingProviders = "cell-b", c.serving
		err := notServing(cellProviders, cc)
		if (err == nil) != (len(c.want) == 0) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v; want %q", name, err, w)
			}
		}
	}
}
