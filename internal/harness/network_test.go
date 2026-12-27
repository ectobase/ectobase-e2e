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

// kind installs no CNI (kindnet's policy enforcement lets a new pod's first
// connections through), Calico's pool is kind's pod subnet, and the
// cluster is created without waiting for Ready nodes: there are none
// before InstallNetwork.
func TestKindHasNoCNI(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "kind", "e2e.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	if !strings.Contains(cfg, "\n  disableDefaultCNI: true\n") || !strings.Contains(cfg, "\n  podSubnet: "+PodSubnet+"\n") {
		t.Errorf("kind/e2e.yaml does not disable the default CNI with podSubnet %s:\n%s", PodSubnet, cfg)
	}
	nix, err := os.ReadFile(filepath.Join("..", "..", "nix", "calico.nix"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(nix), `'  value: "`+PodSubnet+`"'`) {
		t.Errorf("nix/calico.nix does not set the pool to %s", PodSubnet)
	}
	if args := kindCreateArgs("cfg", "kc"); slices.Contains(args, "--wait") {
		t.Errorf("kindCreateArgs = %v waits for Ready nodes", args)
	}
}

// The network is the step right after the cluster, before anything runs a
// pod; its images go to every node and are built with the rest.
func TestNetworkStep(t *testing.T) {
	var names []string
	for _, s := range UpSteps {
		names = append(names, s.Name)
	}
	i := slices.Index(names, "cluster")
	if i < 0 || i+1 >= len(names) || names[i+1] != "network" {
		t.Errorf("UpSteps = %v, want network right after cluster", names)
	}
	if len(NetworkImages) == 0 {
		t.Fatal("no NetworkImages")
	}
	for _, img := range NetworkImages {
		if !slices.Equal(img.Targets(), Nodes()) {
			t.Errorf("%s goes to %v, want every node %v", img.Attr, img.Targets(), Nodes())
		}
		if !slices.Contains(buildAttrs(Images), img.Attr) {
			t.Errorf("BuildAll does not build %s", img.Attr)
		}
	}
	if !slices.Contains(buildAttrs(Images), NetworkManifest) {
		t.Errorf("BuildAll does not build %s", NetworkManifest)
	}
}
