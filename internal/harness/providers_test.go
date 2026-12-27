// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

func TestProvidersNotReady(t *testing.T) {
	report := func(kind, name string) HostProviderStatus {
		var r HostProviderStatus
		r.Metadata.Generation = 2
		r.Spec.HostRef = ObjectRef{Name: "h", UID: "u1"}
		r.Spec.ProviderRef.Kind, r.Spec.ProviderRef.Name = kind, name
		r.Status.ObservedGeneration = 2
		r.Status.Conditions = []Condition{{Type: "Ready", Status: "True"}}
		return r
	}
	ok := func() (Host, []HostProviderStatus) {
		var h Host
		h.Metadata.Name, h.Metadata.UID = "h", "u1"
		h.Status.VolumePlugins = []HostPlugin{{Name: "ceph", Drivers: []string{"ceph-rbd"}, Ready: true}}
		reports := []HostProviderStatus{report("MachineRuntime", "whatever")}
		for _, p := range CentralProviders {
			reports = append(reports, report(p.Kind, p.Name))
			if p.Kind == KindNetworkPlugin {
				h.Status.NetworkPlugins = append(h.Status.NetworkPlugins, HostPlugin{Name: p.Name, Ready: true})
			}
		}
		return h, reports
	}
	if h, rs := ok(); (&Env{}).providersNotReady(h, rs) != nil {
		t.Errorf("a host with every provider: %v", (&Env{}).providersNotReady(h, rs))
	}
	for name, c := range map[string]struct {
		change func(*Host, []HostProviderStatus) []HostProviderStatus
		want   string
	}{
		"no network plugin": {func(h *Host, rs []HostProviderStatus) []HostProviderStatus {
			h.Status.NetworkPlugins = nil
			return rs
		}, "no Ready network plugin evpn.ectobase.dev"},
		"network plugin down": {func(h *Host, rs []HostProviderStatus) []HostProviderStatus {
			h.Status.NetworkPlugins[0].Ready = false
			return rs
		}, "no Ready network plugin evpn.ectobase.dev"},
		"volume plugin of another driver": {func(h *Host, rs []HostProviderStatus) []HostProviderStatus {
			h.Status.VolumePlugins[0].Drivers = []string{"nfs"}
			return rs
		}, "driver ceph-rbd"},
		"no report of the pool": {func(_ *Host, rs []HostProviderStatus) []HostProviderStatus {
			return slices.DeleteFunc(rs, func(r HostProviderStatus) bool { return r.Spec.ProviderRef.Kind == KindVolumePool })
		}, "no report of VolumePool ceph-a"},
		"a report of another incarnation": {func(_ *Host, rs []HostProviderStatus) []HostProviderStatus {
			rs[0].Spec.HostRef.UID = "u0"
			return rs
		}, "no report of MachineRuntime"},
		"a stale report": {func(_ *Host, rs []HostProviderStatus) []HostProviderStatus {
			rs[1].Metadata.Generation = 3
			return rs
		}, "stale: of generation 2, not 3"},
		"a report that is not Ready": {func(_ *Host, rs []HostProviderStatus) []HostProviderStatus {
			rs[1].Status.Conditions = []Condition{{Type: "Ready", Status: "Unknown", Reason: "ProviderUnavailable", Message: "why"}}
			return rs
		}, "ProviderUnavailable: why"},
	} {
		h, rs := ok()
		rs = c.change(&h, rs)
		if err := (&Env{}).providersNotReady(h, rs); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error with %q", name, err, c.want)
		}
	}
}
