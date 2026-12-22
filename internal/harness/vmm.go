// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The VMMs run in the kind nodes, whose processes are the host's too: their
// vCPU threads' CPU time is world-readable in the host's /proc. A guest
// that executes uses it; a paused guest's vCPU threads sleep.

// FindVMM is the pid of the cloud-hypervisor process of machine instance id
// (its unit ectobase-vm-<id>.service, on whatever node) under procfs
// (normally "/proc"), or 0 when none runs.
func FindVMM(procfs, id string) int {
	entries, err := os.ReadDir(procfs)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(procfs, e.Name(), "comm"))
		if err != nil || !strings.HasPrefix(string(comm), "cloud-hyperviso") {
			continue
		}
		cg, err := os.ReadFile(filepath.Join(procfs, e.Name(), "cgroup"))
		if err == nil && strings.Contains(string(cg), "/ectobase-vm-"+id+".service") {
			return pid
		}
	}
	return 0
}

// VCPUTime is the CPU time, in nanoseconds, that the vCPU threads
// (vcpu<n>) of the VMM pid have used (their schedstat), and how many there
// are: 0 for a process that is gone.
func VCPUTime(procfs string, pid int) (ns int64, threads int) {
	dir := filepath.Join(procfs, strconv.Itoa(pid), "task")
	tasks, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range tasks {
		comm, err := os.ReadFile(filepath.Join(dir, e.Name(), "comm"))
		if err != nil || !strings.HasPrefix(string(comm), "vcpu") {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(dir, e.Name(), "schedstat"))
		if err != nil {
			continue
		}
		f := strings.Fields(string(stat))
		if len(f) == 0 {
			continue
		}
		if n, err := strconv.ParseInt(f[0], 10, 64); err == nil {
			ns += n
			threads++
		}
	}
	return ns, threads
}

// VCPUSample is VCPUTime at a time.
type VCPUSample struct {
	At time.Time
	NS int64
}

// executingBucket and executingMin say when a guest executes: its vCPU
// threads used at least executingMin of CPU time in an executingBucket.
// The journal's writer and ticker (StartJournalScripts) use several times
// that; a VMM that starts or parks its vCPU threads uses less.
const (
	executingBucket = 100 * time.Millisecond
	executingMin    = 500 * time.Microsecond
)

// Span is a time from First to Last.
type Span struct{ First, Last time.Time }

// Executing are the spans in which the guest of samples executed: runs of
// neighbouring buckets (counted from origin, so that two guests' buckets
// are the same) with at least executingMin each, and whatever the
// buckets at either end used. A span starts and ends at the samples that saw
// the CPU time grow, not at the bucket's edges.
func Executing(samples []VCPUSample, origin time.Time) []Span {
	type bucket struct {
		ns   int64
		span Span
	}
	buckets := map[int64]*bucket{}
	for i := 1; i < len(samples); i++ {
		d := samples[i].NS - samples[i-1].NS
		if d <= 0 {
			continue
		}
		n := int64(samples[i].At.Sub(origin) / executingBucket)
		b := buckets[n]
		if b == nil {
			b = &bucket{span: Span{First: samples[i].At}}
			buckets[n] = b
		}
		b.ns += d
		b.span.Last = samples[i].At
	}
	var out []Span
	last := int64(-2)
	for _, n := range slices.Sorted(maps.Keys(buckets)) {
		b := buckets[n]
		if b.ns < int64(executingMin) {
			continue
		}
		if n == last+1 {
			out[len(out)-1].Last = b.span.Last
		} else {
			// What little it used right before counts too.
			if prev := buckets[n-1]; prev != nil {
				b.span.First = prev.span.First
			}
			out = append(out, b.span)
		}
		if next := buckets[n+1]; next != nil {
			out[len(out)-1].Last = next.span.Last
		}
		last = n
	}
	return out
}
