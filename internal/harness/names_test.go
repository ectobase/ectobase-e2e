// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"testing"
)

func TestNames(t *testing.T) {
	if got := Pool(PoolACluster); got != "pool-a" {
		t.Errorf("Pool(%s) = %q, want pool-a", PoolACluster, got)
	}
	if got := Pool(CentralCluster); got != "central" {
		t.Errorf("Pool(%s) = %q, want central", CentralCluster, got)
	}
	if got, want := Workers(PoolACluster), []string{"ectobase-pool-a-worker", "ectobase-pool-a-worker2"}; !slices.Equal(got, want) {
		t.Errorf("Workers(pool-a) = %v, want %v", got, want)
	}
	if got := Workers(CentralCluster); len(got) != 0 {
		t.Errorf("Workers(central) = %v, want none", got)
	}
	if got, want := AllWorkers(), []string{"ectobase-pool-a-worker", "ectobase-pool-a-worker2", "ectobase-pool-b-worker"}; !slices.Equal(got, want) {
		t.Errorf("AllWorkers() = %v, want %v", got, want)
	}
	if got, want := Nodes(PoolBCluster), []string{"ectobase-pool-b-control-plane", "ectobase-pool-b-worker"}; !slices.Equal(got, want) {
		t.Errorf("Nodes(pool-b) = %v, want %v", got, want)
	}
	for node, want := range map[string]string{
		"ectobase-pool-b-worker":         PoolBCluster,
		"ectobase-central-control-plane": CentralCluster,
		"ectobase-pool-a-worker2":        PoolACluster,
		"elsewhere":                      "",
	} {
		if got := ClusterOf(node); got != want {
			t.Errorf("ClusterOf(%s) = %q, want %q", node, got, want)
		}
	}
}
