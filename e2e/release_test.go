// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// An epoch whose host is alive ends without a Fence: the host lets go of all it
// had
// (https://ectobase.dev/operate/machines/#a-machine-that-waits-for-its-last-host-to-let-go).
// So an offline move, a drain, a VM that died and a deletion leave no
// Fence, and nobody's client on Ceph's blocklist, not even for a moment. Only a
// lost host is fenced, by its cell, and a lost cell, by central. Such a Fence stays for
// hours, until Ceph has ended its block by itself
// (https://ectobase.dev/operate/fences/#a-fence-that-stays). So a scenario looks for new Fences only: those that were not there before.

// fenceNames are the names of the Fences in cell c, sorted, or in central when c is
// nil.
func fenceNames(t *testing.T, c *harness.Cell) []string {
	t.Helper()
	var fs harness.List[harness.Object]
	if err := env.RuntimeGet(ctx, c, &fs, "-n", ns, harness.ResFence); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range fs.Items {
		names = append(names, f.Metadata.Name)
	}
	slices.Sort(names)
	return names
}

// allFences are the Fences in central and in every cell, as "<where> <name>".
func allFences(t *testing.T) []string {
	t.Helper()
	var all []string
	for _, c := range harness.RuntimeScopes() {
		for _, f := range fenceNames(t, c) {
			all = append(all, c.String()+" "+f)
		}
	}
	return all
}

// fencesOf are those of Machine name.
func fencesOf(t *testing.T, name string) []string {
	t.Helper()
	return slices.DeleteFunc(allFences(t), func(f string) bool { return !strings.Contains(f, " "+name+".e") })
}

// newFences are those of allFences that are not among before. One that went since then is
// no matter: each Fence ends by itself.
func newFences(t *testing.T, before []string) []string {
	t.Helper()
	return slices.DeleteFunc(allFences(t), func(f string) bool { return slices.Contains(before, f) })
}

// onlyNewFence fails unless the Fence name in cell c, or in central when c is nil, is the
// only one anywhere that is new since before.
func onlyNewFence(t *testing.T, before []string, c *harness.Cell, name string) {
	t.Helper()
	if got, want := newFences(t, before), []string{c.String() + " " + name}; !slices.Equal(got, want) {
		t.Errorf("the new Fences are %v, want %v", got, want)
	}
}

// waitFence waits until the Fence name in cell c, or in central when c is nil, meets ok,
// and returns it.
func waitFence(t *testing.T, c *harness.Cell, name string, timeout time.Duration, what string, ok func(harness.Fence) error) harness.Fence {
	t.Helper()
	var f harness.Fence
	eventually(t, timeout, fmt.Sprintf("the Fence %s in %s %s", name, c, what), func() (bool, string, error) {
		var now harness.Fence
		if err := env.RuntimeGet(ctx, c, &now, "-n", ns, harness.ResFence, name); err != nil {
			return false, "", err
		}
		f = now
		err := ok(f)
		return err == nil, fmt.Sprintf("%v; spec %+v status %+v", err, f.Spec, f.Status), nil
	})
	return f
}

// fenceEnforced waits until the Fence name is Complete, with reason and with ip among its
// host addresses, and with both providers as its enforcers, each of which Enforced it: the
// network plugin evpn.ectobase.dev and the VolumePool's volumeprovider.
func fenceEnforced(t *testing.T, c *harness.Cell, name, reason, ip string) {
	t.Helper()
	waitFence(t, c, name, 10*time.Minute, fmt.Sprintf("(%s, %s) to be enforced", reason, ip), func(f harness.Fence) error {
		if f.Spec.Reason != reason || !slices.Contains(f.Spec.HostAddresses, ip) || !slices.Contains(f.Spec.Enforcers, harness.NetworkPlugin) || !slices.Contains(f.Spec.Enforcers, cephEnforcer) {
			return fmt.Errorf("it is not about %s, or not for both providers", ip)
		}
		if !f.Enforced() || !harness.IsTrue(f.Status.Conditions, "Complete") {
			return fmt.Errorf("it is not Complete")
		}
		return nil
	})
}

// cephEnforcer is provider-ceph's name on a Fence.
const cephEnforcer = "volumepool/" + harness.VolumePool

// fenceEndsByItself waits until nobody has anything to do any more about the Fence name:
// the host is healthy again and let go of the old run, evpn has nothing left, and Ceph ends
// its block by itself, hours later (https://ceph.ectobase.dev/how-it-works/fencing/#end-of-a-block). No scenario waits for that. It returns what the Fence says that it waits for.
func fenceEndsByItself(t *testing.T, c *harness.Cell, name string) string {
	t.Helper()
	f := waitFence(t, c, name, 5*time.Minute, "to wait only for what Ceph ends by itself", func(f harness.Fence) error { return f.OnlyWaitsFor(cephEnforcer) })
	why := harness.ConditionOf(f.Status.Conditions, "Lifted").Message
	t.Logf("the Fence %s in %s stays, and nobody has anything to do: %s", name, c, why)
	return why
}

// fencesGoWithAssignment waits until cell c has no Fence of Machine name, once the assignment
// that they are about has left the cell: what Ceph ends by itself keeps none any longer.
func fencesGoWithAssignment(t *testing.T, c *harness.Cell, name string) {
	t.Helper()
	eventually(t, 5*time.Minute, fmt.Sprintf("%s's Fences of %s to go with its assignment", c, name), func() (bool, string, error) {
		fs := slices.DeleteFunc(fenceNames(t, c), func(f string) bool { return !strings.HasPrefix(f, name+".e") })
		return len(fs) == 0, fmt.Sprint(fs), nil
	})
}

// osdMapNow is Ceph's latest OSD map: the start for blocklistedSince.
func osdMapNow(t *testing.T) harness.OSDMap {
	t.Helper()
	m, err := harness.ReadOSDMap(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// blocklistedSince are the entries for a host or a client of one that any OSD
// map after since added, also those that are gone again: Ceph's own history,
// not a sample.
func blocklistedSince(t *testing.T, since harness.OSDMap) []bench.BlocklistedClient {
	t.Helper()
	maps, err := harness.OSDMapsSince(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	return harness.HostClients(harness.Blocklisted(maps), env.CephIP)
}

// fenced is what was cut off before an operation: the start for nothingFenced.
type fenced struct {
	fences []string
	osdMap harness.OSDMap
}

func fencedNow(t *testing.T) fenced {
	t.Helper()
	return fenced{fences: allFences(t), osdMap: osdMapNow(t)}
}

// nothingFenced fails if there is a new Fence of Machine name anywhere since before, or if
// anything of a host was put on Ceph's blocklist since then. what names the operation that
// ended the epoch.
func nothingFenced(t *testing.T, before fenced, name, what string) {
	t.Helper()
	fs := slices.DeleteFunc(fencesOf(t, name), func(f string) bool { return slices.Contains(before.fences, f) })
	if len(fs) != 0 {
		t.Errorf("%s left the Fences %v: its host is alive and lets go itself", what, fs)
	}
	if found := blocklistedSince(t, before.osdMap); len(found) != 0 {
		t.Errorf("%s put clients on Ceph's blocklist: %+v", what, found)
	}
}
