// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package bench is the live migration benchmark's result (e2e's
// TestLiveMigrationBenchmark writes it, cmd/e2e-bench-report reads it): one
// record per migration, and what a set of them says.
package bench

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// RunsFile, in a result directory, holds a Run per line.
const RunsFile = "runs.jsonl"

// Run is one migration.
type Run struct {
	Case  string `json:"case"`
	Round int    `json:"round"`

	Volumes                  int    `json:"volumes"`
	Load                     string `json:"load"`
	From                     string `json:"from"`
	To                       string `json:"to"`
	SourceEpoch, TargetEpoch int64  `json:",omitempty"`

	// The downtime as three observers saw it, in milliseconds:
	//   - PauseMS: the longest time the guest did not run, by a process in it
	//     that wakes every millisecond (the guest's clock). It is the
	//     downtime the targets are about;
	//   - WriteStallMS: the longest time without an acknowledged write, of
	//     the disk where it was longest (the guest's clock);
	//   - OutageMS: the longest time a peer VM on a third host, which does
	//     not move, got no answer to a datagram every 5 ms (the peer's clock);
	//   - HostPauseMS: from the last CPU time of the source's vCPU threads to
	//     the first of the target's, sampled every 10 ms (the host's clock).
	PauseMS      float64 `json:"pauseMS"`
	WriteStallMS float64 `json:"writeStallMS"`
	OutageMS     float64 `json:"outageMS"`
	HostPauseMS  float64 `json:"hostPauseMS"`
	// NoiseMS is the second longest pause the ticker saw.
	NoiseMS float64 `json:"noiseMS"`
	// TotalMS is from the request until the cell showed the Machine Running on its new host.
	TotalMS float64 `json:"totalMS"`

	// Timeline is when each step was seen, on the host's clock; Parts are
	// the times between them (PartNames).
	Timeline map[string]time.Time `json:"timeline"`
	Parts    map[string]float64   `json:"parts"`

	Writes []Writes `json:"writes"`

	// Blocklist: the OSD blocklist's entries before the request and after
	// the source was gone, and those the migration added and left.
	BlocklistBefore int              `json:"blocklistBefore"`
	BlocklistAfter  int              `json:"blocklistAfter"`
	BlocklistAdded  []BlocklistEntry `json:"blocklistAdded"`
	// Blocklisted are the clients the migration put on the blocklist at any
	// time, by Ceph's OSD maps.
	Blocklisted []BlocklistedClient `json:"blocklisted"`
	// Obligations are the provider's fence obligations of the source's
	// attachments that were left.
	Obligations int `json:"obligations"`

	Host HostLoad `json:"host"`
	// Environment names the environment the run was in, when results of
	// several are read together.
	Environment string `json:"environment,omitempty"`
	// CutOff are the Volumes that the source's host did not let go of in time, so that
	// the provider cut it off from them. It is one of the Problems.
	CutOff []string `json:"cutOff,omitempty"`
	// Problems are what makes the run a failure.
	Problems []string `json:"problems,omitempty"`
}

// SetCutOff notes the Volumes that the source was cut off from, as one Problem.
func (r *Run) SetCutOff(volumes []string) (problem string) {
	r.CutOff = volumes
	problem = fmt.Sprintf("the source did not let go of %d of %d volumes in time and was cut off from them: %s", len(volumes), r.Volumes, strings.Join(volumes, ", "))
	r.Problems = append(r.Problems, problem)
	return problem
}

// OnlyCutOff reports whether the run failed by a cut-off and by nothing else.
func (r *Run) OnlyCutOff() bool { return len(r.CutOff) > 0 && len(r.Problems) == 1 }

// Writes are one disk's.
type Writes struct {
	Device string `json:"device"`
	Volume string `json:"volume"`
	// Acked is how many records the disk acknowledged, AfterPause how many of
	// them after the longest stall; Lost how many are not on the disk.
	Acked      int     `json:"acked"`
	AfterPause int     `json:"afterPause"`
	Lost       int     `json:"lost"`
	StallMS    float64 `json:"stallMS"`
	PerSecond  float64 `json:"perSecond"`
}

// BlocklistEntry is one of Ceph's OSD blocklist.
type BlocklistEntry struct {
	Addr  string `json:"addr"`
	Until string `json:"until"`
}

// BlocklistedClient is an entry with the times of the first OSD map that has
// it and of the first one after that has it no more (zero: none yet).
type BlocklistedClient struct {
	BlocklistEntry
	From    time.Time `json:"from"`
	Removed time.Time `json:"removed"`
}

// HostLoad is the machine's load from the request to Running.
type HostLoad struct {
	Load1 float64 `json:"load1"`
	// CPUBusy is the share of all CPUs' time that was not idle, in percent;
	// the pressures are the share of time some task waited (PSI "some").
	CPUBusy     float64 `json:"cpuBusy"`
	CPUPressure float64 `json:"cpuPressure"`
	IOPressure  float64 `json:"ioPressure"`
	AvailMiB    int64   `json:"availMiB"`
}

// Step names of a Timeline.
const (
	StepRequested      = "requested"
	StepPreparing      = "preparing"
	StepMigrating      = "migrating"
	StepSourcePaused   = "sourcePaused"
	StepSourceReported = "sourceReported"
	StepSwitching      = "switchingOver"
	StepNetPromoted    = "networkPromoted"
	StepHandoff        = "handoffStarted"
	StepHandoffDone    = "handoffDone"
	StepMapped         = "targetMapped"
	StepDevice         = "targetDevicePromoted"
	StepTargetRan      = "targetResumed"
	StepSucceeded      = "succeeded"
	StepSourceGone     = "sourceGone"
)

// LogStep is a step that a line of the storage provider's log shows, by any of
// Texts: those of the provider that cuts a migration's source off, and of the one
// whose source lets go. With Last it ends with the last volume's line, else it
// starts with the first one's.
type LogStep struct {
	Step  string
	Texts []string
	Last  bool
}

// Shows reports whether the log line is one of the step's.
func (s LogStep) Shows(line string) bool {
	return slices.ContainsFunc(s.Texts, func(t string) bool { return strings.Contains(line, t) })
}

// ProviderSteps are in the volumeprovider's log, PluginSteps in the volumeplugin's
// on the target's host. The handoff is what the volumeprovider does in between:
// it blocklists the source, or takes its host's word. So where the source lets
// go, the time its host takes for that is in the part before, switch-to-handoff.
var (
	ProviderSteps = []LogStep{
		{StepHandoff, []string{`"msg":"writer handoff"`, `"msg":"the host let go"`}, false},
		{StepHandoffDone, []string{`"msg":"writer handoff done`, `"msg":"promoted: the target may write"`}, true},
	}
	PluginSteps = []LogStep{
		{StepMapped, []string{"mapped the target read-write"}, true},
		{StepDevice, []string{"promoted the migration target"}, true},
	}
)

// PartNames are the parts of the downtime the control plane sees, in order,
// each from one step to another. With several volumes a step starts with the
// first and ends with the last.
var PartNames = []struct{ Name, From, To string }{
	{"pause-to-switch", StepSourcePaused, StepSwitching},
	{"switch-to-handoff", StepSwitching, StepHandoff},
	{"handoff", StepHandoff, StepHandoffDone},
	{"handoff-to-mapped", StepHandoffDone, StepMapped},
	{"mapped-to-device", StepMapped, StepDevice},
	{"device-to-resume", StepDevice, StepTargetRan},
}

// SetParts fills Parts from Timeline.
func (r *Run) SetParts() {
	r.Parts = map[string]float64{}
	for _, p := range PartNames {
		from, to := r.Timeline[p.From], r.Timeline[p.To]
		if !from.IsZero() && !to.IsZero() {
			r.Parts[p.Name] = float64(to.Sub(from).Microseconds()) / 1000
		}
	}
}

// Load reads path, a RunsFile.
func Load(path string) ([]Run, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var runs []Run
	in := bufio.NewScanner(f)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var r Run
		if err := json.Unmarshal(in.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: run %d: %w", path, len(runs)+1, err)
		}
		runs = append(runs, r)
	}
	return runs, in.Err()
}

// Quantile is the q-quantile of xs, interpolated between the two nearest;
// NaN without any.
func Quantile(xs []float64, q float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := slices.Sorted(slices.Values(xs))
	at := q * float64(len(s)-1)
	i := int(at)
	if i+1 == len(s) {
		return s[i]
	}
	return s[i] + (at-float64(i))*(s[i+1]-s[i])
}

// resamples is how many bootstrap samples an interval is taken from.
const resamples = 5000

// Interval is the bootstrap 95 % confidence interval of f over samples drawn
// from each of sets. The same input gives the same interval.
func Interval(f func(sets ...[]float64) float64, sets ...[]float64) (lo, hi float64) {
	rnd := rand.New(rand.NewPCG(1, 2))
	got := make([]float64, resamples)
	drawn := make([][]float64, len(sets))
	for i := range got {
		for j, s := range sets {
			drawn[j] = make([]float64, len(s))
			for k := range drawn[j] {
				drawn[j][k] = s[rnd.IntN(len(s))]
			}
		}
		got[i] = f(drawn...)
	}
	return Quantile(got, 0.025), Quantile(got, 0.975)
}

// Stats describe a set of values.
type Stats struct {
	N                                int
	Median, P95, Min, Max            float64
	SD                               float64
	MedianLo, MedianHi, P95Lo, P95Hi float64
}

// StatsOf are xs's.
func StatsOf(xs []float64) Stats {
	if len(xs) == 0 {
		return Stats{}
	}
	at := func(q float64) func(...[]float64) float64 {
		return func(s ...[]float64) float64 { return Quantile(s[0], q) }
	}
	st := Stats{N: len(xs), Median: Quantile(xs, 0.5), P95: Quantile(xs, 0.95), Min: slices.Min(xs), Max: slices.Max(xs)}
	st.MedianLo, st.MedianHi = Interval(at(0.5), xs)
	st.P95Lo, st.P95Hi = Interval(at(0.95), xs)
	var sum, sq float64
	for _, x := range xs {
		sum += x
	}
	for _, x := range xs {
		sq += (x - sum/float64(len(xs))) * (x - sum/float64(len(xs)))
	}
	if len(xs) > 1 {
		st.SD = math.Sqrt(sq / float64(len(xs)-1))
	}
	return st
}

// measures are the values Report describes, in order.
var measures = []struct {
	name string
	of   func(Run) (float64, bool)
}{
	{"guest pause", func(r Run) (float64, bool) { return r.PauseMS, true }},
	{"write stall", func(r Run) (float64, bool) { return r.WriteStallMS, true }},
	{"network outage", func(r Run) (float64, bool) { return r.OutageMS, true }},
	{"pause seen by the host", func(r Run) (float64, bool) { return r.HostPauseMS, true }},
	{"request to Running", func(r Run) (float64, bool) { return r.TotalMS, true }},
}

func values(runs []Run, of func(Run) (float64, bool)) []float64 {
	var xs []float64
	for _, r := range runs {
		if x, ok := of(r); ok && len(r.Problems) == 0 {
			xs = append(xs, x)
		}
	}
	return xs
}

func byCase(runs []Run) (names []string, by map[string][]Run) {
	by = map[string][]Run{}
	for _, r := range runs {
		if by[r.Case] == nil {
			names = append(names, r.Case)
		}
		by[r.Case] = append(by[r.Case], r)
	}
	// By the number of volumes: 16 come after 2.
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(by[a][0].Volumes, by[b][0].Volumes), strings.Compare(a, b))
	})
	return names, by
}

// Report writes what runs say, per case. Runs with Problems are counted and
// left out of the statistics.
func Report(out io.Writer, runs []Run) {
	names, by := byCase(runs)
	for _, name := range names {
		rs := by[name]
		var acked, lost, added, listed, obligations, failed int
		perRun := map[int]int{}
		for _, r := range rs {
			for _, w := range r.Writes {
				acked, lost = acked+w.Acked, lost+w.Lost
			}
			added, listed = added+len(r.BlocklistAdded), listed+len(r.Blocklisted)
			perRun[len(r.BlocklistAdded)]++
			obligations += r.Obligations
			if len(r.Problems) > 0 {
				failed++
			}
		}
		_, _ = fmt.Fprintf(out, "%s: %d migrations, %d with problems; %d acknowledged writes, %d lost; %d clients blocklisted, %d entries left (left per migration: %v), %d fence obligations left\n",
			name, len(rs), failed, acked, lost, listed, added, perRun, obligations)
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', tabwriter.AlignRight)
		_, _ = fmt.Fprintln(w, "ms\tn\tmedian\t95 % CI\tp95\t95 % CI\tmin\tmax\tsd\t")
		row := func(what string, xs []float64) {
			if len(xs) == 0 {
				return
			}
			s := StatsOf(xs)
			_, _ = fmt.Fprintf(w, "%s\t%d\t%.0f\t%.0f–%.0f\t%.0f\t%.0f–%.0f\t%.0f\t%.0f\t%.0f\t\n", what, s.N, s.Median, s.MedianLo, s.MedianHi, s.P95, s.P95Lo, s.P95Hi, s.Min, s.Max, s.SD)
		}
		for _, m := range measures {
			row(m.name, values(rs, m.of))
		}
		for _, p := range PartNames {
			row("  "+p.Name, values(rs, func(r Run) (float64, bool) { x, ok := r.Parts[p.Name]; return x, ok }))
		}
		_ = w.Flush()
		_, _ = fmt.Fprintln(out)
	}
}

// The approved targets: how much more downtime a new implementation may have.
const (
	MaxMedianRatio = 1.10
	MaxP95Ratio    = 1.20
)

// Compare writes, per case, how now's guest pause compares with base's, and
// whether it meets the targets. A target is met when the ratio is at most
// its limit, and shown when the ratio's whole interval is.
func Compare(out io.Writer, base, now []Run) {
	names, by := byCase(now)
	_, old := byCase(base)
	pause := func(r Run) (float64, bool) { return r.PauseMS, true }
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "case\tn base\tn new\tquantile\tbase ms\tnew ms\tratio\t95 % CI\tlimit\tverdict")
	for _, name := range names {
		b, n := values(old[name], pause), values(by[name], pause)
		if len(b) == 0 || len(n) == 0 {
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d\tnothing to compare\n", name, len(b), len(n))
			continue
		}
		for _, q := range []struct {
			name     string
			q, limit float64
		}{{"median", 0.5, MaxMedianRatio}, {"p95", 0.95, MaxP95Ratio}} {
			ratio := func(s ...[]float64) float64 { return Quantile(s[1], q.q) / Quantile(s[0], q.q) }
			got := ratio(b, n)
			lo, hi := Interval(ratio, b, n)
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%s\t%.0f\t%.0f\t%.3f\t%.3f–%.3f\t%.2f\t%s\n", name, len(b), len(n), q.name, Quantile(b, q.q), Quantile(n, q.q), got, lo, hi, q.limit, verdict(got, lo, hi, q.limit))
		}
	}
	_ = w.Flush()
	for _, r := range now {
		var why []string
		for _, x := range r.Writes {
			if x.Lost > 0 {
				why = append(why, fmt.Sprintf("%d lost writes on %s", x.Lost, x.Device))
			}
		}
		if n := len(r.BlocklistAdded); n > 0 {
			why = append(why, fmt.Sprintf("%d blocklist entries left", n))
		}
		why = append(why, r.Problems...)
		if len(why) > 0 {
			_, _ = fmt.Fprintf(out, "%s round %d misses a target: %s\n", r.Case, r.Round, strings.Join(why, "; "))
		}
	}
}

// Environments writes the guest pause per case and environment: two of the
// same code that differ as much as old and new do say that the difference is
// not the code's.
func Environments(out io.Writer, runs []Run) {
	names, by := byCase(runs)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "case\tenvironment\tn\tmedian ms\t95 % CI\tp95 ms")
	for _, name := range names {
		var envs []string
		pauses := map[string][]float64{}
		for _, r := range by[name] {
			if len(r.Problems) > 0 {
				continue
			}
			if !slices.Contains(envs, r.Environment) {
				envs = append(envs, r.Environment)
			}
			pauses[r.Environment] = append(pauses[r.Environment], r.PauseMS)
		}
		slices.Sort(envs)
		for _, e := range envs {
			s := StatsOf(pauses[e])
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%.0f\t%.0f–%.0f\t%.0f\n", name, e, s.N, s.Median, s.MedianLo, s.MedianHi, s.P95)
		}
	}
	_ = w.Flush()
}

func verdict(got, lo, hi, limit float64) string {
	switch {
	case hi <= limit:
		return "met"
	case lo > limit:
		return "missed"
	case got <= limit:
		return "met, not certain"
	default:
		return "missed, not certain"
	}
}
