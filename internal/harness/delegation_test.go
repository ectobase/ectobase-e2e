// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Every Machine is delegated: both providers offer it, and the one class asks for it.
func TestDelegationIsOn(t *testing.T) {
	for file, want := range map[string]string{
		"values/ceph.yaml":       "\nvolumeprovider:\n  enableDelegation: true\n",
		"values/evpn.yaml":       "\ncontroller:\n  enableDelegation: true\n",
		"manifests/central.yaml": "\n  name: " + MachineClass + "\nspec:\n  resources:\n    cpu: \"1\"\n    memory: 512Mi\n  recovery:\n    delegated: true\n",
	} {
		b, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s has no%s", file, want)
		}
	}
}

func TestDelegationMissing(t *testing.T) {
	now := time.Now()
	provider := func(name string, caps ...string) (p ProviderObject) {
		p.Metadata.Name, p.Status.Capabilities = name, caps
		return p
	}
	lease := func(name string, renewed time.Time) (l Lease) {
		l.Metadata.Name = name
		l.Spec.HolderIdentity, l.Spec.LeaseDurationSeconds, l.Spec.RenewTime = "p", 15, renewed.Format(time.RFC3339Nano)
		return l
	}
	both := []Lease{lease("volume-pool.ceph-a", now), lease("network-plugin.evpn.ectobase.dev", now)}
	good := []ProviderObject{provider(VolumePool, "delegation"), provider(NetworkPlugin, "delegation")}
	if err := delegationMissing(good, map[string][]Lease{"cell-a": both, "cell-b": both}, now); err != nil {
		t.Errorf("nothing is missing: %v", err)
	}
	for name, c := range map[string]struct {
		providers []ProviderObject
		inB       []Lease
		want      string
	}{
		"evpn offers none":       {[]ProviderObject{good[0], provider(NetworkPlugin, "x")}, both, NetworkPlugin + " does not offer"},
		"a cell without ceph":    {good, both[1:], "cell-b has no Lease"},
		"a cell that evpn left":  {good, []Lease{both[0], lease(both[1].Metadata.Name, now.Add(-time.Minute))}, "cell-b's Lease network-plugin.evpn.ectobase.dev is not fresh"},
		"a cell without a Lease": {good, nil, "cell-b has no Lease"},
	} {
		if err := delegationMissing(c.providers, map[string][]Lease{"cell-a": both, "cell-b": c.inB}, now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
}
