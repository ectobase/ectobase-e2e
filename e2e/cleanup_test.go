// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testCleanup (spec §4.6, §8.3): no leaked holders. Deleting every Machine,
// the boot Volumes and the Network releases everything on every backend:
//   - no Machine, MachineInstance, grant or Fence is left, in central or a cell,
//     and no HostAllocation of a cell holds an entry. A Fence that waits for
//     Ceph alone, as central's of the lost cell's vm-a, goes with its Machine, though
//     Ceph ends that block hours later: no deletion waits for it;
//   - no Volume, Network or NetworkLease is left;
//   - no krbd mapping of the suite's pool is left;
//   - no VM unit or tap is left on any host;
//   - Ceph holds no volume namespace and no client.ecto* user (attachment
//     or import), including the data volumes' of Tasks 17 and 17a.
//     The user of a client that was cut off goes with its volume;
//   - evpn's controller holds no FabricSubject. It deletes those of gone Machines
//     by itself, at an interval (--collect-interval, a minute by default).
//
// It only observes: it deletes the tenant's objects and waits for their
// release, and never cleans up anything itself. Down runs after it, so
// Down's forced cleanup cannot hide a leak this check would see.
func testCleanup(t *testing.T) { cleanup(t, vmA, vmB, vmD) }

// cleanup is testCleanup for the given Machines and their boot Volumes.
func cleanup(t *testing.T, machines ...string) {
	t.Helper()
	del := func(res string, names ...string) {
		kubectl(t, append(append([]string{"-n", ns, "delete", res}, names...), "--ignore-not-found", "--wait=false")...)
	}
	t.Logf("the Fences before the Machines are deleted: %v", allFences(t))
	del(harness.ResMachine, machines...)
	gone(t, central, harness.ResMachine, 10*time.Minute)
	for _, c := range harness.RuntimeScopes() {
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment, harness.ResFence} {
			gone(t, c, res, 5*time.Minute)
		}
	}
	var volumes []string
	for _, m := range machines {
		volumes = append(volumes, m+"-root")
	}
	del(harness.ResVolume, volumes...)
	kubectl(t, "-n", ns, "delete", harness.ResNetwork, network, "--ignore-not-found", "--wait=false")
	gone(t, central, harness.ResVolume, 5*time.Minute)
	gone(t, central, harness.ResNetwork, 5*time.Minute)
	gone(t, central, harness.ResNetworkLease, 5*time.Minute)

	for _, c := range harness.Cells {
		eventually(t, 5*time.Minute, c.Name+"'s HostAllocations to hold no entry", func() (bool, string, error) {
			var records harness.List[struct {
				Metadata harness.Meta `json:"metadata"`
				Spec     struct {
					Entries []json.RawMessage `json:"entries"`
				} `json:"spec"`
			}]
			if err := env.CellGet(ctx, c, &records, harness.ResHostAllocation); err != nil {
				return false, "", err
			}
			var held []string
			for _, r := range records.Items {
				if n := len(r.Spec.Entries); n > 0 {
					held = append(held, fmt.Sprintf("%s: %d", r.Metadata.Name, n))
				}
			}
			return len(held) == 0, fmt.Sprint(held), nil
		})
	}
	waitMappings(t, 0)
	if devs, err := harness.ListDMDevices("/sys"); err != nil || len(devs) != 0 {
		t.Errorf("device-mapper devices of provider-ceph are left: %+v (%v)", devs, err)
	}
	for _, w := range harness.AllHosts() {
		hostIsEmpty(t, w)
	}
	eventually(t, 5*time.Minute, "evpn to hold no FabricSubject", func() (bool, string, error) {
		var l harness.List[harness.Object]
		if err := env.Get(ctx, &l, "-A", harness.ResFabricSubject); err != nil {
			return false, "", err
		}
		var left []string
		for _, o := range l.Items {
			left = append(left, o.Metadata.Name)
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
	eventually(t, 5*time.Minute, "Ceph to hold no volume namespace and no client.ecto* user", func() (bool, string, error) {
		nsOut, err := harness.RBD(ctx, "namespace", "ls", harness.CephPool, "--format", "json")
		if err != nil {
			return false, "", err
		}
		var namespaces []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(nsOut), &namespaces); err != nil {
			return false, "", err
		}
		users, err := ectoUsers()
		if err != nil {
			return false, "", err
		}
		var left []string
		for _, n := range namespaces {
			if n.Name != "_ectobase-system" {
				left = append(left, "namespace "+n.Name)
			}
		}
		for _, u := range users {
			left = append(left, "user "+u)
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
}

// gone waits until the tenant namespace holds no res in cell c (central
// when nil).
func gone(t *testing.T, c *harness.Cell, res string, timeout time.Duration) {
	t.Helper()
	eventually(t, timeout, res+" in "+c.String()+" to be gone", func() (bool, string, error) {
		out, err := env.RuntimeKubectl(ctx, c, "-n", ns, "get", res, "-o", "name")
		if err != nil {
			return false, "", err
		}
		return strings.TrimSpace(out) == "", out, nil
	})
}
