// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"testing"
)

// The cut takes the Ceph container alone away from the volumeprovider's
// pod: the rest of its egress (the kube-apiserver, the registry) stays.
func TestCephCutPolicy(t *testing.T) {
	b, err := cephCutPolicy("172.18.255.200")
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy",` +
		`"metadata":{"name":"ectobase-e2e-ceph-cut","namespace":"ectobase-providers"},` +
		`"spec":{"egress":[{"to":[{"ipBlock":{"cidr":"0.0.0.0/0","except":["172.18.255.200/32"]}}]}],` +
		`"podSelector":{"matchLabels":{"ectobase.dev/volume-pool":"ceph-a"}},"policyTypes":["Egress"]}}`
	if string(b) != want {
		t.Errorf("the policy is\n%s\nwant\n%s", b, want)
	}
	for _, bad := range []string{"", "ceph", "fd00::1"} {
		if _, err := cephCutPolicy(bad); err == nil {
			t.Errorf("the address %q makes a policy", bad)
		}
	}
}

// Taking an agent off some hosts restarts no other host's pod, and undoing
// it leaves the DaemonSet as its chart made it.
func TestWithoutHosts(t *testing.T) {
	type patch struct {
		Spec struct {
			UpdateStrategy map[string]any `json:"updateStrategy"`
			Template       struct {
				Spec map[string]any `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	read := func(hosts ...string) (p patch) {
		b, err := withoutHosts(hosts)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	off := read("h1", "h2")
	if off.Spec.UpdateStrategy["type"] != "OnDelete" {
		t.Errorf("the update strategy without the hosts is %v, want OnDelete", off.Spec.UpdateStrategy)
	}
	b, _ := json.Marshal(off.Spec.Template.Spec["affinity"])
	const want = `{"nodeAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":{"nodeSelectorTerms":[{"matchExpressions":` +
		`[{"key":"kubernetes.io/hostname","operator":"NotIn","values":["h1","h2"]}]}]}}}`
	if string(b) != want {
		t.Errorf("the affinity is\n%s\nwant\n%s", b, want)
	}
	on := read()
	if a, ok := on.Spec.Template.Spec["affinity"]; !ok || a != nil {
		t.Errorf("undoing leaves the affinity %v (set: %v), want null", a, ok)
	}
	if on.Spec.UpdateStrategy["type"] != "RollingUpdate" {
		t.Errorf("undoing leaves the update strategy %v", on.Spec.UpdateStrategy)
	}
}
