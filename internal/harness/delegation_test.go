// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDelegationIsOptIn(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv(DelegationEnv, v)
		if got, err := DelegationWanted(); err != nil || got != want {
			t.Errorf("%s=%q: %v, %v; want %v", DelegationEnv, v, got, err, want)
		}
		if err := (&Env{Delegation: want}).CheckDelegation(); err != nil {
			t.Errorf("%s=%q on such an environment: %v", DelegationEnv, v, err)
		}
		if err := (&Env{Delegation: !want}).CheckDelegation(); err == nil {
			t.Errorf("%s=%q passes on an environment made with the opposite", DelegationEnv, v)
		}
	}
	t.Setenv(DelegationEnv, "yes")
	if _, err := DelegationWanted(); err == nil {
		t.Errorf("%s=yes passes: it would silently stay off", DelegationEnv)
	}
}

// Off, nothing of delegation reaches a release. On, each provider gets its switch
// and every cell, by the UID and the ranges of its ComputeCell, with a Secret of
// its own.
func TestDelegationValues(t *testing.T) {
	uids := map[string]string{"cell-a": "uid-a", "cell-b": "uid-b"}
	e := &Env{Repo: "/r", Charts: "/c", NodeIPs: map[string]string{}}
	for i, h := range AllHosts() {
		e.NodeIPs[h] = "172.18.0." + string(rune('4'+i))
	}
	off, err := cephRelease(e, uids)
	if err != nil || strings.Contains(strings.Join(off, " "), "elegation") || strings.Contains(strings.Join(off, " "), "volumePools[0].cells=") {
		t.Errorf("off, ceph's release is %v (%v)", off, err)
	}
	e.Delegation = true
	on, err := cephRelease(e, uids)
	if err != nil {
		t.Fatal(err)
	}
	if want := append(off, "--set", "volumeprovider.enableDelegation=true", "--set-json", `volumePools[0].cells=[`+
		`{"hostRanges":["172.18.0.4/32","172.18.0.5/32"],"kubeconfigSecret":"ceph-a-cell-a","name":"cell-a","uid":"uid-a"},`+
		`{"hostRanges":["172.18.0.6/32"],"kubeconfigSecret":"ceph-a-cell-b","name":"cell-b","uid":"uid-b"}]`); !slices.Equal(on, want) {
		t.Errorf("on, ceph's release is\n%v, want\n%v", on, want)
	}
	evpn, err := e.delegationValues(evpnInCell, "controller.enableDelegation", "controller.cells", uids)
	if got := strings.Join(evpn, " "); err != nil || !strings.HasPrefix(got, "--set controller.enableDelegation=true --set-json controller.cells=[") ||
		!strings.Contains(got, `"evpn-cell-a"`) || !strings.Contains(got, `"evpn-cell-b"`) {
		t.Errorf("on, evpn's values are %s (%v)", got, err)
	}
	if _, err := e.delegationValues(evpnInCell, "a", "b", map[string]string{"cell-a": "uid-a"}); err == nil {
		t.Error("a cell without a UID passes")
	}
}

// The class is the suite's, and asks for delegation.
func TestDelegatedClass(t *testing.T) {
	spec := func(file, name string) string {
		b, err := os.ReadFile("../../manifests/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for doc := range strings.SplitSeq(string(b), "\n---\n") {
			if strings.Contains(doc, "kind: MachineClass\n") && strings.Contains(doc, "\n  name: "+name+"\n") {
				return doc[strings.Index(doc, "\nspec:\n"):]
			}
		}
		t.Fatalf("%s has no MachineClass %s", file, name)
		return ""
	}
	want := strings.TrimSpace(spec("central.yaml", MachineClass)) + "\n  recovery:\n    delegated: true"
	if got := strings.TrimSpace(spec("delegation.yaml", DelegatedClass)); got != want {
		t.Errorf("%s is\n%s\nwant\n%s", DelegatedClass, got, want)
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
