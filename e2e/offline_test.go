// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"slices"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// dataVolume is the empty Volume this scenario adds to vm-a.
const dataVolume = vmA + "-data"

// testOfflineMigration (spec §4.3 and §8.1). vm-a and vm-b share a cell-a
// host (colocate, at the start of the drain).
//  0. An operator reschedules vm-a, and it is brought back (rescheduled).
//  1. An empty data Volume is added to the running vm-a. Its grant is
//     Ready and it is staged on vm-a's host (a third mapping there), but
//     the guest has no new disk for 30 s: core has no hot-plug (recorded gap).
//  2. vm-a migrates in Offline mode to the other cell-a host. It boots
//     again at the next epoch with the same IP, MAC and boot disk, now
//     with the data disk, which takes a write; vm-b reaches it; the source
//     runs none of the old instance's units. The old epoch left no Fence.
//  3. The data volume is removed from vm-a's spec: it is hot-unplugged.
//     The guest loses the device, the mapping, the grant (central and
//     pool) and its cephx user go, and vm-a's boot id and epoch stay: no
//     reboot hid behind the unplug.
//
// Neither the move nor the unplug put a client on Ceph's blocklist.
//
// Afterwards vm-a and vm-b are on different hosts again.
func testOfflineMigration(t *testing.T) {
	rescheduled(t)
	a, b := machine(t, vmA), machine(t, vmB)
	from := a.Status.Host
	if b.Status.Host != from {
		t.Fatalf("vm-a runs on %s and vm-b on %s; colocate put them together", from, b.Status.Host)
	}
	to := otherCellAHost(t, from)
	old := guest(t, vmA)
	before := disks(t, old)
	osdMap := osdMapNow(t)

	apply(t, dataVolumeYAML(dataVolume))
	waitVolume(t, dataVolume)
	setVolumes(t, vmA, dataVolume)
	readyGrant(t, dataVolume)
	waitMappingsOn(t, from, 3)
	// The volume is staged; give a late attach time to show, and require
	// the guest's disks to stay the same throughout.
	for i := range 7 {
		if i > 0 {
			time.Sleep(5 * time.Second)
		}
		if after := disks(t, old); !slices.Equal(after, before) {
			t.Fatalf("vm-a's disks went from %+v to %+v without it being created again: core hot-plugs volumes now; update spec §8.1 and this scenario", before, after)
		}
	}
	record(t, "data-volume.json", map[string]any{
		"hotPlug":            false,
		"stagedWhileRunning": true,
		"host":               from,
		"note":               "a volume added to a running Machine is staged on its host but reaches the guest only when the machine is created again",
	})

	requestMigration(t, vmA, a.Status.Epoch, "Offline", to, "")
	m := waitMigrated(t, vmA, a.Status.Epoch, to)
	if m.Status.Epoch != a.Status.Epoch+1 {
		t.Errorf("vm-a went from epoch %d to %d; an offline migration takes one", a.Status.Epoch, m.Status.Epoch)
	}
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the offline migration vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the offline migration vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	moved := disks(t, g)
	if len(moved) != len(before)+1 {
		t.Fatalf("after the offline migration vm-a has the disks %+v, want one more than %+v", moved, before)
	}
	dev := dataDisk(t, g, moved)
	writeReadDevice(t, g, dev)
	ping(t, guest(t, vmB), s.ipA)
	instanceGone(t, from, old.ID, 5*time.Minute)
	waitMappingsOn(t, to, 2)
	waitMappingsOn(t, from, 1)
	waitMappings(t, 3)
	nothingFenced(t, osdMap, vmA, a.Status.Epoch, "vm-a's offline migration")

	att := readyGrant(t, dataVolume)
	waitUser(t, att, true)
	boot := bootID(t, g)
	setVolumes(t, vmA, "")
	eventually(t, 5*time.Minute, dev+" to leave vm-a", func() (bool, string, error) {
		ds, state, err := disksOf(g)
		if err != nil {
			return false, state, err
		}
		gone := !slices.ContainsFunc(ds, func(d vdisk) bool { return "/dev/"+d.Name == dev })
		return gone && len(ds) == len(before), state, nil
	})
	grantGone(t, dataVolume, att, cellOf(t, to))
	waitMappingsOn(t, to, 1)
	waitMappings(t, 2)
	waitUser(t, att, false)
	if id := bootID(t, g); id != boot {
		t.Errorf("vm-a's boot id went from %s to %s across the hot-unplug: it rebooted", boot, id)
	}
	if e := machine(t, vmA).Status.Epoch; e != m.Status.Epoch {
		t.Errorf("vm-a's epoch went from %d to %d across the hot-unplug", m.Status.Epoch, e)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the hot-unplug vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	deleteVolume(t, dataVolume)
	nothingFenced(t, osdMap, vmA, m.Status.Epoch, "the hot-unplug")
}

// rescheduled asks for a new place for vm-a without naming one (core
// docs/operations.md, "A new place for Machines"). Its host works, so this is a
// planned move: one epoch, the same IP, MAC and data on any other host, of either
// cell, and nobody is cut off. Then vm-a moves back next to vm-b, with the
// annotation still on it: a value asks once.
func rescheduled(t *testing.T) {
	t.Helper()
	before, osdMap := machine(t, vmA), osdMapNow(t)
	hosts := slices.DeleteFunc(harness.AllHosts(), func(h string) bool { return h == before.Status.Host })
	arrived := func(m harness.Machine, from harness.Machine, old harness.Guest) {
		t.Helper()
		if m.Status.Epoch != from.Status.Epoch+1 {
			t.Errorf("vm-a went from epoch %d to %d; an offline move takes one", from.Status.Epoch, m.Status.Epoch)
		}
		g := guest(t, vmA)
		if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
			t.Errorf("on %s vm-a has %s and %s, want %s and %s", m.Status.Host, ip, mac, s.ipA, s.macA)
		}
		if got := readData(t, g); got != s.dataHash {
			t.Errorf("on %s vm-a's data area hashes to %s, want %s", m.Status.Host, got, s.dataHash)
		}
		ping(t, guest(t, vmB), s.ipA)
		instanceGone(t, from.Status.Host, old.ID, 5*time.Minute)
		nothingFenced(t, osdMap, vmA, from.Status.Epoch, "vm-a's move to "+m.Status.Host)
	}

	old := guest(t, vmA)
	asked := time.Now()
	patch(t, vmA, map[string]any{"metadata": map[string]any{"annotations": map[string]any{"compute.ectobase.dev/reschedule": "e2e"}}})
	m := waitMigrated(t, vmA, before.Status.Epoch, hosts...)
	t.Logf("rescheduled, vm-a went from %s to %s in %.0f s", before.Status.Host, m.Status.Host, time.Since(asked).Seconds())
	arrived(m, before, old)

	b := machine(t, vmB).Status.Host
	old = guest(t, vmA)
	requestMigration(t, vmA, m.Status.Epoch, "Offline", b, cellOf(t, b).Name)
	arrived(waitMigrated(t, vmA, m.Status.Epoch, b), m, old)
	waitMappings(t, 2)
}
