// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"testing"
	"time"
)

func TestHostUsage(t *testing.T) {
	busy, total := cpuTicks("cpu  10 1 20 100 5 2 3 4 7 7\ncpu0 1 1 1 1 1 1 1 1 0 0\n")
	if busy != 40 || total != 145 {
		t.Errorf("cpuTicks = %v busy of %v, want 40 of 145", busy, total)
	}
	if got := psiTotal("some avg10=1.53 avg60=0.87 avg300=0.73 total=9088\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=7\n"); got != 9088 {
		t.Errorf("psiTotal = %v, want 9088", got)
	}
	at := time.Unix(100, 0)
	l := HostUsage{at: at, busy: 10, total: 100, cpuStall: 0, ioStall: 500_000}.Until(
		HostUsage{at: at.Add(2 * time.Second), busy: 35, total: 200, cpuStall: 200_000, ioStall: 1_500_000, load1: 3, availMiB: 9})
	if l.CPUBusy != 25 || l.CPUPressure != 10 || l.IOPressure != 50 || l.Load1 != 3 || l.AvailMiB != 9 {
		t.Errorf("Until = %+v", l)
	}
	if u := ReadHostUsage(); u.total == 0 || u.availMiB == 0 {
		t.Errorf("ReadHostUsage = %+v", u)
	}
}
