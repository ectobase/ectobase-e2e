// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	if got, want := AllHosts(), []string{"ectobase-e2e-worker2", "ectobase-e2e-worker3", "ectobase-e2e-worker4"}; !slices.Equal(got, want) {
		t.Errorf("AllHosts() = %v, want %v", got, want)
	}
	if got, want := Nodes(), []string{"ectobase-e2e-control-plane", "ectobase-e2e-worker", "ectobase-e2e-worker2", "ectobase-e2e-worker3", "ectobase-e2e-worker4"}; !slices.Equal(got, want) {
		t.Errorf("Nodes() = %v, want %v", got, want)
	}
	for node, want := range map[string]*Cell{
		"ectobase-e2e-worker2":       CellA,
		"ectobase-e2e-worker4":       CellB,
		"ectobase-e2e-worker":        nil,
		"ectobase-e2e-control-plane": nil,
	} {
		if got := CellOf(node); got != want {
			t.Errorf("CellOf(%s) = %v, want %v", node, got, want)
		}
	}
	if CellNamed("cell-b") != CellB || CellNamed("cell-c") != nil {
		t.Errorf("CellNamed(cell-b) = %v, CellNamed(cell-c) = %v", CellNamed("cell-b"), CellNamed("cell-c"))
	}
	if got := RuntimeScopes(); len(got) != 3 || got[0] != nil || got[1] != CellA || got[2] != CellB {
		t.Errorf("RuntimeScopes() = %v, want central, cell-a, cell-b", got)
	}
	if s := (*Cell)(nil).String(); s != "central" {
		t.Errorf("a nil Cell is %q, want central", s)
	}
}

// Every cell has a namespace, a NodePort and hosts of its own, and its
// namespace is none of central's: two cells sharing one would collide on
// the chart's fixed Secret names and the cluster-wide NodePort, and a cell
// release in ectobase-cells would put its pods' ServiceAccounts into the
// cell-principal group.
func TestCellsAreDisjoint(t *testing.T) {
	namespaces := map[string]bool{SystemNamespace: true, EvpnNamespace: true, BridgeNamespace: true, ProvidersNamespace: true, TenantNamespace: true, CellNamespace: true, CellAgentNamespace: true}
	ports := map[int]bool{}
	hosts := map[string]bool{}
	for _, c := range Cells {
		if namespaces[c.Namespace] {
			t.Errorf("%s's namespace %s is taken", c.Name, c.Namespace)
		}
		namespaces[c.Namespace] = true
		if ports[c.NodePort] || c.NodePort < 30000 || c.NodePort > 32767 {
			t.Errorf("%s's NodePort %d is taken or out of the NodePort range", c.Name, c.NodePort)
		}
		ports[c.NodePort] = true
		if len(c.Hosts) == 0 {
			t.Errorf("%s has no hosts", c.Name)
		}
		for _, h := range c.Hosts {
			if hosts[h] || h == InfraNode || h == ControlPlane {
				t.Errorf("%s's host %s is taken", c.Name, h)
			}
			hosts[h] = true
		}
		if c.Name == "default" {
			t.Errorf("default is a reserved cell name")
		}
	}
}

// kind/e2e.yaml has the nodes the Cells table names, in kind's naming
// order: the control plane, the untainted infra worker, then each cell's
// hosts, labelled and tainted as hosts and labelled with their cell.
func TestKindConfig(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "kind", "e2e.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	nodes := strings.Split(string(b), "\n  - role: ")[1:]
	if len(nodes) != len(Nodes()) {
		t.Fatalf("kind/e2e.yaml has %d nodes, the harness %d", len(nodes), len(Nodes()))
	}
	if !strings.HasPrefix(nodes[0], "control-plane") || !strings.Contains(nodes[0], "- central.e2e") || !strings.Contains(nodes[0], "- 127.0.0.1") {
		t.Errorf("the first node is not the control plane with central.e2e and 127.0.0.1 as SANs:\n%s", nodes[0])
	}
	if !strings.HasPrefix(nodes[1], "worker") || strings.Contains(nodes[1], "taints") || strings.Contains(nodes[1], HostLabel) {
		t.Errorf("the second node is not the untainted infra worker:\n%s", nodes[1])
	}
	i := 2
	for _, c := range Cells {
		for _, h := range c.Hosts {
			n := nodes[i]
			if !strings.HasPrefix(n, "worker") || !strings.Contains(n, HostLabel+`: "true"`) ||
				!strings.Contains(n, CellLabel+": "+c.Name+"\n") || !strings.Contains(n, "key: "+HostLabel) {
				t.Errorf("node %d (%s) is not a host of %s, labelled and tainted:\n%s", i, h, c.Name, n)
			}
			i++
		}
	}
}
