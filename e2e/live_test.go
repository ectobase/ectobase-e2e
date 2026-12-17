// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testLiveMigration (spec §4.2): vm-a live-migrates by annotation to vm-b's
// host. The epoch advances by one; vm-a keeps its IP, MAC and disk; vm-b's
// pings (one per 0.2 s throughout) lose at most maxLostPings; the source
// host keeps no VM unit, tap or krbd mapping (the two left, vm-a's and
// vm-b's, are the target's).
func testLiveMigration(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	from, to := a.Status.Host, b.Status.Host
	if from == to {
		t.Fatalf("vm-a and vm-b share %s; the golden path keeps them apart", from)
	}
	gB := guest(t, vmB)
	run(t, gB, "ping -q -i 0.2 "+s.ipA+" >/tmp/live.ping 2>&1 & echo $! >/tmp/live.pid", time.Minute)

	requestMigration(t, vmA, a.Status.Epoch, "Live", to, "")
	m := waitMigrated(t, vmA, a.Status.Epoch, to)
	if m.Status.Epoch != a.Status.Epoch+1 {
		t.Errorf("vm-a went from epoch %d to %d; a live migration takes one", a.Status.Epoch, m.Status.Epoch)
	}

	out := run(t, gB, "kill -INT $(cat /tmp/live.pid); sleep 1; cat /tmp/live.ping", time.Minute)
	tx, rx, ok := harness.PingCount(out)
	if !ok || tx < 10 {
		t.Fatalf("vm-b's pings across the migration: %q", out)
	}
	t.Logf("pings across the live migration: %d sent, %d answered", tx, rx)
	if tx-rx > maxLostPings {
		t.Errorf("the live migration lost %d pings, more than %d", tx-rx, maxLostPings)
	}

	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the live migration vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the live migration vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	hostIsEmpty(t, from)
	waitMappings(t, 2)
	noMappingsOf(t, from)
}

// hostIsEmpty waits until node runs no VM or relay unit and has no tap.
func hostIsEmpty(t *testing.T, node string) {
	t.Helper()
	eventually(t, 5*time.Minute, node+" to have no VM, relay or tap left", func() (bool, string, error) {
		units, ts := vmUnits(t, node, ""), taps(t, node)
		return len(units) == 0 && len(ts) == 0, fmt.Sprintf("units %v, taps %v", units, ts), nil
	})
}

// instanceGone waits until node runs no unit of instance id.
func instanceGone(t *testing.T, node, id string, timeout time.Duration) {
	t.Helper()
	eventually(t, timeout, fmt.Sprintf("the units of instance %s on %s to go", id, node), func() (bool, string, error) {
		units := vmUnits(t, node, id)
		return len(units) == 0, fmt.Sprint(units), nil
	})
}
