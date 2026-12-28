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
//  1. An empty data Volume is added to the running vm-a, and the guest gets it: it
//     finds the disk by the serial number of its Volume, writes to it, and
//     did not reboot. Its host has a third mapping.
//  2. vm-a migrates in Offline mode to the other cell-a host (moveWithin). It
//     boots again at a new assignment with the same IP, MAC and boot disk, and
//     with the data disk and what was written to it; vm-b reaches it; the source
//     runs none of the old instance's units. The old epoch left no Fence.
//  3. The data volume is removed from vm-a's spec: it is hot-unplugged.
//     The guest loses the device, the mapping, the grants (central's and the
//     cell's) and its cephx user go, and vm-a's boot id and epochs stay: no
//     reboot hid behind the unplug.
//
// Neither the move nor the unplug put a client on Ceph's blocklist.
//
// Afterwards vm-a and vm-b are on different hosts again.
func testOfflineMigration(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	from := a.Status.Host
	if b.Status.Host != from {
		t.Fatalf("vm-a runs on %s and vm-b on %s; colocate put them together", from, b.Status.Host)
	}
	rescheduled(t)
	to := otherCellAHost(t, from)
	old := guest(t, vmA)
	before := disks(t, old)
	start := fencedNow(t)

	apply(t, dataVolumeYAML(dataVolume))
	waitVolume(t, dataVolume)
	oldBoot, added := bootID(t, old), time.Now()
	setVolumes(t, vmA, dataVolume)
	dev := diskOf(t, old, dataVolume)
	arrived := time.Since(added)
	attachmentOf(t, dataVolume, old)
	waitMappingsOn(t, from, 3)
	if id := bootID(t, old); id != oldBoot {
		t.Fatalf("vm-a's boot id went from %s to %s as it got a disk: it rebooted", oldBoot, id)
	}
	if after := disks(t, old); len(after) != len(before)+1 {
		t.Fatalf("with the data disk vm-a has the disks %+v, want one more than %+v", after, before)
	}
	written := writeReadDevice(t, old, dev)
	record(t, "data-volume.json", map[string]any{
		"hotPlug":        true,
		"arrivedSeconds": arrived.Seconds(),
		"host":           from,
	})

	m := moveWithin(t, vmA)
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
	dev = diskOf(t, g, dataVolume)
	if got := deviceHash(t, g, dev); got != written {
		t.Errorf("after the offline migration the data disk hashes to %s, want %s", got, written)
	}
	writeReadDevice(t, g, dev)
	ping(t, guest(t, vmB), s.ipA)
	instanceGone(t, from, old.ID, 5*time.Minute)
	waitMappingsOn(t, to, 2)
	waitMappingsOn(t, from, 1)
	waitMappings(t, 3)
	nothingFenced(t, start, vmA, "vm-a's offline migration")

	att := attachmentOf(t, dataVolume, g)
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
	grantGone(t, dataVolume)
	waitMappingsOn(t, to, 1)
	waitMappings(t, 2)
	waitUser(t, att, false)
	if id := bootID(t, g); id != boot {
		t.Errorf("vm-a's boot id went from %s to %s across the hot-unplug: it rebooted", boot, id)
	}
	if now := machine(t, vmA).Status; now.Epoch != m.Status.Epoch || now.ExecutionEpoch != m.Status.ExecutionEpoch {
		t.Errorf("vm-a went from epoch %d, running at %d, to %d and %d across the hot-unplug", m.Status.Epoch, m.Status.ExecutionEpoch, now.Epoch, now.ExecutionEpoch)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the hot-unplug vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	deleteVolume(t, dataVolume)
	nothingFenced(t, start, vmA, "the hot-unplug")
}

// rescheduled asks for a new place for vm-a without naming one
// (https://ectobase.dev/operate/machines/#a-new-place-for-machines). Its host works, so this is a
// planned move: one attempt, the same IP, MAC and data on any other host, of either
// cell, and nobody is cut off. Then vm-a moves back next to vm-b, with the
// annotation still on it: a value asks once. If it is still in cell-a, the place held
// there is on its other host, where vm-b is, and else its scheduler fills the host that
// is in use first.
func rescheduled(t *testing.T) {
	t.Helper()
	before, start := machine(t, vmA), fencedNow(t)
	hosts := slices.DeleteFunc(harness.AllHosts(), func(h string) bool { return h == before.Status.Host })
	arrived := func(m harness.Machine, from harness.Machine, old harness.Guest) {
		t.Helper()
		oneMove(t, from, m)
		g := guest(t, vmA)
		if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
			t.Errorf("on %s vm-a has %s and %s, want %s and %s", m.Status.Host, ip, mac, s.ipA, s.macA)
		}
		if got := readData(t, g); got != s.dataHash {
			t.Errorf("on %s vm-a's data area hashes to %s, want %s", m.Status.Host, got, s.dataHash)
		}
		ping(t, guest(t, vmB), s.ipA)
		instanceGone(t, from.Status.Host, old.ID, 5*time.Minute)
		nothingFenced(t, start, vmA, "vm-a's move to "+m.Status.Host)
	}

	old := guest(t, vmA)
	asked := time.Now()
	patch(t, vmA, map[string]any{"metadata": map[string]any{"annotations": map[string]any{"compute.ectobase.dev/reschedule": "e2e"}}})
	m := waitMigrated(t, vmA, before.Status.Epoch, hosts...)
	t.Logf("rescheduled, vm-a went from %s to %s in %.0f s", before.Status.Host, m.Status.Host, time.Since(asked).Seconds())
	arrived(m, before, old)

	b := machine(t, vmB).Status.Host
	old, m = guest(t, vmA), machine(t, vmA)
	moveToCell(t, vmA, m.Status.Epoch, "Offline", cellOf(t, b))
	arrived(waitMigrated(t, vmA, m.Status.Epoch, b), m, old)
	selectCells(t, vmA, m.Spec.CellSelector)
	waitMappings(t, 2)
}
