// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// An epoch whose host is alive ends without a Fence: the host lets go of all it
// had (core docs/operations.md, "A Machine that waits for its last host to let
// go"). So an offline move, a drain, a VM that died and a deletion leave no
// Fence in central, and nobody's client on Ceph's blocklist, not even for a
// moment. Only a lost host or cell is fenced.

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

// nothingFenced fails if epoch of Machine name has a Fence, or if anything of a
// host was put on Ceph's blocklist since the OSD map since. what names the
// operation that ended the epoch.
func nothingFenced(t *testing.T, since harness.OSDMap, name string, epoch int64, what string) {
	t.Helper()
	if f := fmt.Sprintf("%s.e%d", name, epoch); slices.Contains(fenceNames(t), f) {
		t.Errorf("%s left the Fence %s: its host is alive and lets go itself", what, f)
	}
	if found := blocklistedSince(t, since); len(found) != 0 {
		t.Errorf("%s put clients on Ceph's blocklist: %+v", what, found)
	}
}
