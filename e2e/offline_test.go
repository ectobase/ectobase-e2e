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

// testOfflineMigration (spec §4.3 and §8.1). vm-a and vm-b share a pool-a
// host after the live migration.
//  1. An empty data Volume is added to the running vm-a. Its grant is
//     Ready and it is staged on vm-a's host (a third mapping there), but
//     the guest has no new device: core has no hot-plug (recorded gap).
//  2. vm-a migrates in Offline mode to the other pool-a host. It boots
//     again at the next epoch with the same IP, MAC and boot disk, now
//     with the data disk, which takes a write; vm-b reaches it; the source
//     runs none of the old instance's units.
//  3. The data volume is removed from vm-a's spec: it is hot-unplugged.
//     The guest loses the device, the mapping, the grant (central and
//     pool) and its cephx user go, and vm-a's boot id and epoch stay: no
//     reboot hid behind the unplug.
//
// Afterwards vm-a and vm-b are on different hosts again.
func testOfflineMigration(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	from := a.Status.Host
	if b.Status.Host != from {
		t.Fatalf("vm-a runs on %s and vm-b on %s; the live migration put them together", from, b.Status.Host)
	}
	to := otherPoolAHost(t, from)
	old := guest(t, vmA)
	before := disks(t, old)

	apply(t, dataVolumeYAML(dataVolume))
	waitVolume(t, dataVolume)
	setVolumes(t, vmA, dataVolume)
	readyGrant(t, dataVolume)
	waitMappingsOn(t, from, 3)
	if after := disks(t, old); !slices.Equal(after, before) {
		t.Fatalf("vm-a's disks went from %v to %v without it being created again: core hot-plugs volumes now; update spec §8.1 and this scenario", before, after)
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
	if !hasDevice(t, g, dataDevice) {
		t.Fatalf("after the offline migration vm-a has no %s", dataDevice)
	}
	writeReadDevice(t, g, dataDevice)
	ping(t, guest(t, vmB), s.ipA)
	instanceGone(t, from, old.ID, 5*time.Minute)
	waitMappingsOn(t, to, 2)
	waitMappingsOn(t, from, 1)
	waitMappings(t, 3)

	att := readyGrant(t, dataVolume)
	user := "client.ecto-" + att
	waitUser(t, user, true)
	boot := bootID(t, g)
	setVolumes(t, vmA, "")
	eventually(t, 5*time.Minute, dataDevice+" to leave vm-a", func() (bool, string, error) {
		out, rc, err := env.Console(ctx, g, "test -b "+dataDevice, time.Minute)
		return err == nil && rc == 1, out, err
	})
	grantGone(t, dataVolume, att, harness.ClusterOf(to))
	waitMappingsOn(t, to, 1)
	waitMappings(t, 2)
	waitUser(t, user, false)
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
}
