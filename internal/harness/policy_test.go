// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// The egress policy covers every pod of the cell's namespace, and allows
// exactly: its own pods, the cluster DNS, central's external endpoint, its
// cell-apiserver's NodePort on the infra node, its own hosts. Neither the
// control plane's address nor another cell's host is among them.
func TestCellEgressPolicy(t *testing.T) {
	ips := map[string]string{ControlPlane: "172.18.0.2", InfraNode: "172.18.0.3",
		CellA.Hosts[0]: "172.18.0.4", CellA.Hosts[1]: "172.18.0.5", CellB.Hosts[0]: "172.18.0.6"}
	b, err := cellEgressPolicy(CellA, "172.18.0.9", ips, false)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Metadata struct{ Name, Namespace string }
		Spec     struct {
			PodSelector map[string]any `json:"podSelector"`
			PolicyTypes []string       `json:"policyTypes"`
			Egress      []struct {
				To []struct {
					IPBlock           *struct{ CIDR string } `json:"ipBlock"`
					PodSelector       map[string]any         `json:"podSelector"`
					NamespaceSelector map[string]any         `json:"namespaceSelector"`
				}
				Ports []struct {
					Protocol string
					Port     int
				}
			}
		}
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Metadata.Namespace != "ectobase-cell-a" || len(p.Spec.PodSelector) != 0 || strings.Join(p.Spec.PolicyTypes, ",") != "Egress" {
		t.Errorf("the policy is not an egress policy for every pod of ectobase-cell-a: %s", b)
	}
	var got []string
	for _, r := range p.Spec.Egress {
		var ports []string
		for _, pt := range r.Ports {
			ports = append(ports, pt.Protocol+"/"+strconv.Itoa(pt.Port))
		}
		for _, to := range r.To {
			switch {
			case to.IPBlock != nil:
				got = append(got, to.IPBlock.CIDR+" "+strings.Join(ports, ","))
			case to.NamespaceSelector != nil:
				got = append(got, "kube-dns "+strings.Join(ports, ","))
			default:
				got = append(got, "own pods "+strings.Join(ports, ","))
			}
		}
	}
	want := []string{"own pods ", "kube-dns UDP/53,TCP/53", "172.18.0.9/32 TCP/6443", "172.18.0.3/32 TCP/30443", "172.18.0.4/32 ", "172.18.0.5/32 "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the policy allows\n  %v\nwant\n  %v", got, want)
	}
	if _, err := cellEgressPolicy(CellA, "", ips, false); err == nil {
		t.Error("a policy without central's endpoint's address succeeded")
	}
}

// The cell agent alone may reach the hosting kube-apiserver, and nothing else that
// the cell's other pods may not.
func TestCellAgentEgressPolicy(t *testing.T) {
	ips := map[string]string{ControlPlane: "172.18.0.2", InfraNode: "172.18.0.3"}
	b, err := cellAgentEgressPolicy(CellA, ips)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"ectobase-e2e-cell-agent-egress","namespace":"ectobase-cell-a"},` +
		`"spec":{"egress":[{"ports":[{"port":6443,"protocol":"TCP"}],"to":[{"ipBlock":{"cidr":"172.18.0.2/32"}}]}],` +
		`"podSelector":{"matchLabels":{"app.kubernetes.io/component":"cell-agent","app.kubernetes.io/instance":"ectobase"}},"policyTypes":["Egress"]}}`
	if string(b) != want {
		t.Errorf("the cell agent's policy is\n  %s\nwant\n  %s", b, want)
	}
	if _, err := cellAgentEgressPolicy(CellA, nil); err == nil {
		t.Error("a policy without the control plane's address succeeded")
	}
	e := &Env{NodeIPs: ips}
	others, agent := e.CellEgressProbes(CellA, false, false), e.CellEgressProbes(CellA, false, true)
	for i, p := range others {
		hosting := p.Addr == "172.18.0.2:6443" || p.Addr == "kubernetes.default.svc.cluster.local:443"
		if hosting && p.Open {
			t.Errorf("any pod of the cell may reach %s", p.What)
		}
		if agent[i].Addr != p.Addr || agent[i].Open != (p.Open || hosting) {
			t.Errorf("the cell agent's probe %+v, any other pod's %+v", agent[i], p)
		}
	}
}

// The probes include both sides, and the script's lines parse back.
func TestEgressProbes(t *testing.T) {
	e := &Env{NodeIPs: map[string]string{ControlPlane: "172.18.0.2", InfraNode: "172.18.0.3"}}
	probes := e.CellEgressProbes(CellB, false, false)
	var open, closed int
	for _, p := range probes {
		if p.Open {
			open++
		} else {
			closed++
		}
	}
	if open == 0 || closed == 0 {
		t.Fatalf("probes %v: want some that must connect and some that must not", probes)
	}
	script := egressProbeScript(probes)
	for _, want := range []string{"busybox nc -z -w 5 central.e2e 6443", "busybox nc -z -w 5 kubernetes.default.svc.cluster.local 443",
		"busybox nc -z -w 5 172.18.0.2 6443", "busybox nc -z -w 5 ectobase-apiserver.ectobase-system.svc.cluster.local 443",
		"ectobase-apiserver.ectobase-cell-b.svc.cluster.local 443", "172.18.0.3 30444",
		"ectobase-apiserver.ectobase-cell-a.svc.cluster.local 443", "172.18.0.3 30443"} {
		if !strings.Contains(script, want) {
			t.Errorf("the probe script lacks %q:\n%s", want, script)
		}
	}
	got := parseEgressProbes("central.e2e:6443 open\nkubernetes.default.svc.cluster.local:443 closed\nnoise\n")
	if len(got) != 2 || !got["central.e2e:6443"] || got["kubernetes.default.svc.cluster.local:443"] {
		t.Errorf("parseEgressProbes = %v", got)
	}
}

// A partitioned cell's policy is the full one without central's endpoint,
// and its probes require central to be out of reach, the rest unchanged.
func TestPartitionedCellEgress(t *testing.T) {
	ips := map[string]string{ControlPlane: "172.18.0.2", InfraNode: "172.18.0.3",
		CellA.Hosts[0]: "172.18.0.4", CellA.Hosts[1]: "172.18.0.5", CellB.Hosts[0]: "172.18.0.6"}
	full, err := cellEgressPolicy(CellB, "172.18.0.9", ips, false)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := cellEgressPolicy(CellB, "172.18.0.9", ips, true)
	if err != nil {
		t.Fatal(err)
	}
	rules := func(b []byte) []string {
		var p struct {
			Metadata struct{ Name, Namespace string }
			Spec     struct {
				Egress []json.RawMessage
			}
		}
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		if p.Metadata.Name != CellEgressPolicy || p.Metadata.Namespace != CellB.Namespace {
			t.Errorf("the policy is %s/%s, want %s/%s", p.Metadata.Namespace, p.Metadata.Name, CellB.Namespace, CellEgressPolicy)
		}
		var out []string
		for _, r := range p.Spec.Egress {
			out = append(out, string(r))
		}
		return out
	}
	var kept []string
	for _, r := range rules(full) {
		if !strings.Contains(r, "172.18.0.9/32") {
			kept = append(kept, r)
		}
	}
	if got := rules(cut); len(kept) != len(rules(full))-1 || strings.Join(got, "|") != strings.Join(kept, "|") {
		t.Errorf("the partitioned policy allows\n  %v\nwant the full one without central's endpoint\n  %v", got, kept)
	}
	e := &Env{NodeIPs: ips}
	whole, partitioned := e.CellEgressProbes(CellB, false, true), e.CellEgressProbes(CellB, true, true)
	if len(whole) != len(partitioned) {
		t.Fatalf("%d probes, %d when partitioned", len(whole), len(partitioned))
	}
	for i := range whole {
		want := whole[i].Open
		if whole[i].Addr == "central.e2e:6443" {
			if !want {
				t.Errorf("unpartitioned, central must be reachable")
			}
			want = false
		}
		if partitioned[i].Open != want {
			t.Errorf("partitioned, %s (%s) must be open %v, is %v", whole[i].What, whole[i].Addr, want, partitioned[i].Open)
		}
	}
}
