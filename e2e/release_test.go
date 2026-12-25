// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// An epoch whose host is alive ends without a Fence: the host lets go of all it
// had (core docs/operations.md, "A Machine that waits for its last host to let
// go"). So an offline move, a drain, a VM that died and a deletion leave no
// Fence, and nobody's client on Ceph's blocklist, not even for a moment. Only a
// lost host is fenced, by its cell, and a lost cell, by central.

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

// nothingFenced fails if Machine name has a Fence anywhere, or if anything of a host
// was put on Ceph's blocklist since the OSD map since. what names the operation that
// ended the epoch. A cell deletes the Fence of a lost
// host's run itself, once the next run is there.
func nothingFenced(t *testing.T, since harness.OSDMap, name, what string) {
	t.Helper()
	if fs := fencesOf(t, name); len(fs) != 0 {
		t.Errorf("%s left the Fences %v: its host is alive and lets go itself", what, fs)
	}
	if found := blocklistedSince(t, since); len(found) != 0 {
		t.Errorf("%s put clients on Ceph's blocklist: %+v", what, found)
	}
}
