// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
)

// HostUsage is a reading of the host's counters.
type HostUsage struct {
	at                time.Time
	busy, total       float64 // of all CPUs, in ticks
	cpuStall, ioStall float64 // PSI "some" totals, in microseconds
	load1             float64
	availMiB          int64
}

// ReadHostUsage reads the counters; one it cannot read stays 0.
func ReadHostUsage() HostUsage {
	read := func(path string) string {
		b, _ := os.ReadFile(path)
		return string(b)
	}
	u := HostUsage{at: time.Now(), cpuStall: psiTotal(read("/proc/pressure/cpu")), ioStall: psiTotal(read("/proc/pressure/io"))}
	u.busy, u.total = cpuTicks(read("/proc/stat"))
	if f := strings.Fields(read("/proc/loadavg")); len(f) > 0 {
		u.load1, _ = strconv.ParseFloat(f[0], 64)
	}
	for line := range strings.Lines(read("/proc/meminfo")) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemAvailable:" {
			kib, _ := strconv.ParseInt(f[1], 10, 64)
			u.availMiB = kib >> 10
		}
	}
	return u
}

// Until is the host's load from u to end.
func (u HostUsage) Until(end HostUsage) bench.HostLoad {
	l := bench.HostLoad{Load1: end.load1, AvailMiB: end.availMiB}
	if d := end.total - u.total; d > 0 {
		l.CPUBusy = 100 * (end.busy - u.busy) / d
	}
	if us := float64(end.at.Sub(u.at).Microseconds()); us > 0 {
		l.CPUPressure, l.IOPressure = 100*(end.cpuStall-u.cpuStall)/us, 100*(end.ioStall-u.ioStall)/us
	}
	return l
}

// cpuTicks reads /proc/stat's first line: user nice system idle iowait irq
// softirq steal, of all CPUs.
func cpuTicks(stat string) (busy, total float64) {
	f := strings.Fields(strings.SplitN(stat, "\n", 2)[0])
	if len(f) < 9 || f[0] != "cpu" {
		return 0, 0
	}
	for i, s := range f[1:9] {
		n, _ := strconv.ParseFloat(s, 64)
		if total += n; i != 3 && i != 4 {
			busy += n
		}
	}
	return busy, total
}

// psiTotal reads the "some" line's total of a /proc/pressure file.
func psiTotal(psi string) float64 {
	line, _, _ := strings.Cut(psi, "\n")
	_, s, _ := strings.Cut(line, "total=")
	n, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n
}

// Blocklist are the entries on Ceph's OSD blocklist.
func Blocklist(ctx context.Context) ([]bench.BlocklistEntry, error) {
	out, err := Ceph(ctx, "osd", "blocklist", "ls", "--format", "json")
	if err != nil {
		return nil, err
	}
	var entries []bench.BlocklistEntry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		return nil, fmt.Errorf("osd blocklist ls: %w: %q", err, out)
	}
	return entries, nil
}
