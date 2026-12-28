// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// liveDisk is the empty Volume that testLiveDisk gives to vm-l.
const liveDisk = vmL + "-data"

// diskWriter writes a counter to the device %[1]s, 8 MiB behind its start, each value to the
// disk itself and only then to the guest's memory. It goes on until it is killed, or a write fails.
// diskCounter kills it, fails if it was not there any more, and prints what the disk has and what the memory has.
const (
	diskWriter  = `rm -f /tmp/disk.n; (n=0; while :; do n=$((n+1)); echo $n | dd of=%[1]s bs=512 seek=16384 count=1 oflag=direct conv=notrunc,sync 2>/dev/null || exit 1; echo $n >/tmp/disk.n; done) >/dev/null 2>&1 & echo $! >/tmp/disk.pid`
	diskCounter = `kill $(cat /tmp/disk.pid) && sleep 1 && dd if=%[1]s bs=512 skip=16384 count=1 iflag=direct 2>/dev/null | head -n 1 && cat /tmp/disk.n`
)

// testLiveDisk: vm-l gets a second disk while it runs, writes to it, and moves live with it to
// cell-a's other host, as its own is drained. It gives the disk back and gets it again. All
// the while it is the same guest: it never boots.
//
//   - The guest finds the disk by the serial number of its Volume (diskOf), each time.
//   - It writes on during the move, and the disk has every write that it was told is done.
//   - After the move only the target maps the disk. After the disk was taken away nobody does,
//     and its grants and its user are gone.
//   - The disk has the same content when it comes back.
//   - The Machine says the same of its disks (status.volumes).
//   - Nothing was fenced.
func testLiveDisk(t *testing.T) {
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	from, to := m.Status.Host, otherCellAHost(t, m.Status.Host)
	src, start := guest(t, vmL), fencedNow(t)
	boot, before := bootID(t, src), len(disks(t, src))
	same := func(g harness.Guest, when string) {
		t.Helper()
		if id := bootID(t, g); id != boot {
			t.Fatalf("%s: %s's boot id went from %s to %s: it rebooted", when, vmL, boot, id)
		}
	}

	// says waits until the Machine itself shows its disks so: the boot disk, and the new one or not.
	says := func(uid string, want int) {
		t.Helper()
		waitMachine(t, vmL, 2*time.Minute, fmt.Sprintf("%s to say that it has %d disks", vmL, want), func(m harness.Machine) (bool, error) {
			vols := m.Status.Volumes
			ok := len(vols) == want
			for _, v := range vols {
				ok = ok && v.Attached && v.Message == "" && len(v.VolumeUID) > 20 && v.Serial == v.VolumeUID[:20]
			}
			return ok && (want == 1 || vols[1].VolumeUID == uid), nil
		})
	}

	apply(t, dataVolumeYAML(liveDisk))
	uid := waitVolume(t, liveDisk).Metadata.UID
	added := time.Now()
	setVolumes(t, vmL, liveDisk)
	dev := diskOf(t, src, liveDisk)
	arrived := time.Since(added)
	same(src, "with the new disk")
	says(uid, 2)
	att := attachmentOf(t, liveDisk, src)
	hash := writeReadDevice(t, src, dev)
	run(t, src, fmt.Sprintf(diskWriter, dev), time.Minute)

	undrain := drainHost(t, from)
	r := waitNextRun(t, m, to)
	dst := guest(t, vmL)
	instanceGone(t, from, src.ID, 5*time.Minute)
	hostIsEmpty(t, from)
	waitMappingsOn(t, from, 0)
	undrain()
	same(dst, "after the move")
	says(uid, 2)
	arrivedWith := strings.TrimSpace(run(t, dst, "cat /tmp/disk.n; sleep 2", time.Minute))
	if got := diskOf(t, dst, liveDisk); got != dev {
		t.Errorf("the disk was %s before the move and is %s after it, in the same guest", dev, got)
	}
	n := strings.Fields(run(t, dst, fmt.Sprintf(diskCounter, dev), time.Minute))
	var at, disk, memory int
	if _, err := fmt.Sscan(strings.Join(append([]string{arrivedWith}, n...), " "), &at, &disk, &memory); err != nil {
		t.Fatalf("the counts are %q at the target, and %q later: %v", arrivedWith, n, err)
	}
	// The writer may have been killed between its two steps.
	if disk != memory && disk != memory+1 {
		t.Errorf("the disk has the count %d, and the guest was told that %d is written", disk, memory)
	}
	if memory <= at {
		t.Errorf("the guest wrote %d times until it was at the target and %d times in all: it writes no more", at, memory)
	}
	if got := deviceHash(t, dst, dev); got != hash {
		t.Errorf("after the move the disk hashes to %s, want %s", got, hash)
	}
	if mapping := onlyMapping(t, uid); mapping.ReadOnly || !mappedOn(t, to, mapping) {
		t.Errorf("after the move the disk is mapped as %+v, want it writable on %s", mapping, to)
	}
	waitUser(t, att, false)
	att = attachmentOf(t, liveDisk, dst)

	takeAway := func() {
		t.Helper()
		setVolumes(t, vmL, "")
		eventually(t, 5*time.Minute, "the disk to leave "+vmL, func() (bool, string, error) {
			ds, state, err := disksOf(dst)
			return len(ds) == before, state, err
		})
		grantGone(t, liveDisk)
		waitMappingsOn(t, to, 1)
		waitUser(t, att, false)
		same(dst, "without the disk")
		says(uid, 1)
	}
	takeAway()

	setVolumes(t, vmL, liveDisk)
	dev = diskOf(t, dst, liveDisk)
	same(dst, "with the disk again")
	att = attachmentOf(t, liveDisk, dst)
	if got := deviceHash(t, dst, dev); got != hash {
		t.Errorf("the disk came back and hashes to %s, want %s", got, hash)
	}
	takeAway()
	deleteVolume(t, liveDisk)
	if now := machine(t, vmL).Status; now.Epoch != r.Status.Epoch || now.ExecutionEpoch != r.Status.ExecutionEpoch {
		t.Errorf("%s went from epoch %d, running at %d, to %d and %d as its disk went and came", vmL, r.Status.Epoch, r.Status.ExecutionEpoch, now.Epoch, now.ExecutionEpoch)
	}
	nothingFenced(t, start, vmL, "a disk that was added, moved live and taken away")
	record(t, "live-disk.json", map[string]any{"from": from, "to": to, "arrivedSeconds": arrived.Seconds(), "writes": memory})
}
