// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/guestload"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// benchDiskSize is the size of every disk of the benchmark's Machines: room
	// for what the heavy load writes across one migration.
	benchDiskSize = "4Gi"
	// benchLead and benchTail are how long the guest writes before the
	// request and after the cell showed the next run Running.
	benchLead, benchTail = 3 * time.Second, 3 * time.Second
	// benchMinAcked is how many writes each disk must have acknowledged
	// before and after the pause.
	benchMinAcked = 20
	// benchUnlist is how long after the provider owes no fence (any more) a
	// blocklist entry may still be there and not count as left.
	benchUnlist = 10 * time.Second
	benchPeer   = "vm-p"
)

// benchMachine is a Machine that moves, with that many volumes: vm-<volumes>.
type benchMachine struct {
	name    string
	volumes int
}

// data are the names of its volumes other than the boot volume.
func (m benchMachine) data() (names []string) {
	for i := 1; i < m.volumes; i++ {
		names = append(names, fmt.Sprintf("%s-data-%d", m.name, i))
	}
	return names
}

// benchMachines are the Machines that E2E_BENCH_VOLUMES names, by their numbers of volumes,
// and benchLoads the write loads of E2E_BENCH_LOADS.
func benchMachines(t *testing.T) (ms []benchMachine) {
	t.Helper()
	for _, f := range strings.Fields(os.Getenv("E2E_BENCH_VOLUMES")) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n >= machineDevices { // it has an interface too
			t.Fatalf("E2E_BENCH_VOLUMES: %q is no number of volumes from 1 to %d", f, machineDevices-1)
		}
		ms = append(ms, benchMachine{"vm-" + f, n})
	}
	if len(ms) == 0 {
		t.Fatal("E2E_BENCH_VOLUMES names no number of volumes")
	}
	return ms
}

func benchLoads(t *testing.T) []string {
	t.Helper()
	loads := strings.Fields(os.Getenv("E2E_BENCH_LOADS"))
	for _, l := range loads {
		if _, ok := guestload.Loads[l]; !ok {
			t.Fatalf("E2E_BENCH_LOADS: there is no load %q", l)
		}
	}
	if len(loads) == 0 {
		t.Fatal("E2E_BENCH_LOADS names no load")
	}
	return loads
}

// benchCase is a Machine and a write load.
type benchCase struct {
	name, machine, load string
	volumes             int
}

// benchCases are the cases of the Machine m.
func benchCases(m benchMachine, loads []string) []benchCase {
	var cs []benchCase
	for _, load := range loads {
		cs = append(cs, benchCase{name: fmt.Sprintf("%d-volume-%s", m.volumes, load), machine: m.name, load: load, volumes: m.volumes})
	}
	return cs
}

// TestLiveMigrationBenchmark measures the downtime of live migrations
// (https://e2e.ectobase.dev/tests/benchmark/), inside a cell: round after round, one
// migration per case, the case's Machine moving to and fro between cell-a's two
// hosts. A drain of its host starts each one, and that moves every Machine there, so
// the Machines are measured one after the other, each alone in cell-a: one for each number of
// volumes in E2E_BENCH_VOLUMES, with the loads in E2E_BENCH_LOADS. A
// round reverses the order of the cases of the one before, so that each case
// moves in both directions. A Machine's turn ends after E2E_BENCH_ROUNDS rounds, or
// before the first round that would start after its equal share of E2E_BENCH_BUDGET.
// All ends at the first migration that has a problem, with the environment as it was
// then. Only after a source that was cut off, and nothing else, the next one follows
// (migrate), and the benchmark fails at its end.
func TestLiveMigrationBenchmark(t *testing.T) {
	if !env.LiveMigration {
		t.Fatalf("live migration is off in this environment; %s=1 makes one with it (make e2e-bench)", harness.LiveMigrationEnv)
	}
	rounds, err := strconv.Atoi(os.Getenv("E2E_BENCH_ROUNDS"))
	if err != nil {
		t.Fatalf("E2E_BENCH_ROUNDS: %v", err)
	}
	budget, err := time.ParseDuration(os.Getenv("E2E_BENCH_BUDGET"))
	if err != nil {
		t.Fatalf("E2E_BENCH_BUDGET: %v", err)
	}
	dir := os.Getenv("E2E_BENCH_DIR")
	if dir == "" {
		dir = filepath.Join(env.Repo, "artifacts", "bench", time.Now().UTC().Format("20060102T150405Z"))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Logf("results: %s", dir)

	moves, loads := benchMachines(t), benchLoads(t)
	// The limit is what this measures, so there is none. Of two flags of a name the last counts.
	manager := "deployment/ectobase-cell-controller-manager"
	kubectl(t, "-n", harness.CellA.Namespace, "patch", manager, "--type=json",
		"-p", `[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--live-migration-max-volumes=0"}]`)
	kubectl(t, "-n", harness.CellA.Namespace, "rollout", "status", manager, "--timeout=5m")
	apply(t, networkYAML())
	apply(t, volumeYAML(benchPeer))
	waitVolume(t, benchPeer+"-root")
	apply(t, pinnedMachineYAML(benchPeer, harness.CellB.Name))
	waitMachine(t, benchPeer, 10*time.Minute, benchPeer+" to run on cell-b", running(cellHosts(t, "cell-b")...))
	b := &benchmark{dir: dir, peer: guest(t, benchPeer), ip: map[string]string{}, boot: map[string]string{}, disks: map[string][]benchDisk{}}
	address(t, b.peer)
	b.conditions(t)

	start := time.Now()
	machines := []string{benchPeer}
	for i, m := range moves {
		machines = append(machines, m.name)
		b.place(t, m)
		cases, end := benchCases(m, loads), budget*time.Duration(i+1)/time.Duration(len(moves))
		for round := 1; round <= rounds && time.Since(start) < end && ctx.Err() == nil; round++ {
			for _, c := range cases {
				goOn := false
				if t.Run(fmt.Sprintf("%s/%d", c.name, round), failOnPanic(func(t *testing.T) { goOn = b.migrate(t, c, round) })) {
					continue
				}
				if !goOn {
					t.Fatalf("%s, round %d, failed, and to go on is not safe; the results so far are in %s", c.name, round, dir)
				}
				t.Logf("%s, round %d, failed by a cut-off only, and nothing of its source is left but the block: going on", c.name, round)
			}
			slices.Reverse(cases)
		}
		kubectl(t, "-n", ns, "delete", harness.ResMachine, m.name)
		waitMappings(t, 1) // the peer's
		// At once, so that what one wrote takes no room from the next.
		for _, d := range m.data() {
			deleteVolume(t, d)
		}
	}
	t.Logf("measured for %v", time.Since(start).Round(time.Second))
	runs, err := bench.Load(filepath.Join(dir, bench.RunsFile))
	if err != nil {
		t.Fatal(err)
	}
	var summary strings.Builder
	bench.Report(&summary, runs)
	if err := os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(summary.String()), 0o644); err != nil {
		t.Error(err)
	}
	t.Logf("\n%s", summary.String())

	cleanup(t, machines...)
}

// benchmark is what the migrations share.
type benchmark struct {
	dir  string
	peer harness.Guest
	// ip and boot are each Machine's address and boot id, and disks its disks.
	ip, boot map[string]string
	disks    map[string][]benchDisk
}

// benchDisk is a disk of a Machine: its Volume, that one's UID and the guest's device, which
// stays the same as long as the guest does not boot.
type benchDisk struct{ volume, uid, device string }

// place makes the Machine m with its volumes in cell-a, and notes what every migration
// must keep of it.
func (b *benchmark) place(t *testing.T, m benchMachine) {
	t.Helper()
	name, volumes := m.name, append([]string{m.name + "-root"}, m.data()...)
	manifest, machine := volumeYAML(name), pinnedMachineYAML(name, harness.CellA.Name)
	root := fmt.Sprintf("      volumeRef: {name: %s-root}\n", name)
	disks := root
	for _, v := range m.data() {
		manifest += "---\n" + dataVolumeYAML(v)
		disks += fmt.Sprintf("    - name: %s\n      volumeRef: {name: %s}\n", v, v)
	}
	apply(t, strings.ReplaceAll(manifest, "size: 1Gi", "size: "+benchDiskSize))
	for _, v := range volumes {
		waitVolume(t, v)
	}
	apply(t, strings.Replace(machine, root, disks, 1))
	waitMachine(t, name, 10*time.Minute, name+" to run on cell-a", running(cellHosts(t, "cell-a")...))
	g := guest(t, name)
	for _, v := range volumes {
		b.disks[name] = append(b.disks[name], benchDisk{volume: v, uid: volumeUID(t, v), device: diskOf(t, g, v)})
	}
	b.ip[name], _ = address(t, g)
	b.boot[name] = bootID(t, g)
	ping(t, b.peer, b.ip[name])
}

// migrate runs one migration of case c and appends its record to the
// results, whether it had a problem or not.
//
// If the source was cut off from volumes, that is a problem, and goOn says whether the
// next migration may follow all the same. It may if this one is right in all else: the
// guest went on with its memory, no acknowledged write is lost, and the source's host
// has let go of the VMM, the mappings and the grants. What is left then are the blocks,
// for hours. They hit only clients that are gone: every attachment has its own.
func (b *benchmark) migrate(t *testing.T, c benchCase, round int) (goOn bool) {
	m := machine(t, c.machine)
	src := guest(t, c.machine)
	r := &bench.Run{Case: c.name, Round: round, Volumes: c.volumes, Load: c.load, From: src.Node, To: otherCellAHost(t, src.Node), SourceEpoch: src.Epoch, Timeline: map[string]time.Time{}}
	problem := func(format string, args ...any) {
		p := fmt.Sprintf(format, args...)
		r.Problems = append(r.Problems, p)
		t.Error(p)
	}
	finished := false
	defer func() {
		if !finished || t.Failed() && len(r.Problems) == 0 {
			r.Problems = append(r.Problems, "the run was given up (see the log)")
		}
		b.append(t, r)
	}()

	var devices, sources, grants []string
	volumes, uids := map[string]string{}, map[string]string{}
	volumeOf := map[string]string{} // by the source's attachment
	for _, d := range b.disks[c.machine] {
		g := runGrant(t, d.volume, src)
		att := g.attachment()
		devices, sources, grants = append(devices, d.device), append(sources, att), append(grants, g.Metadata.Name)
		volumes[d.device], uids[d.device], volumeOf[att] = d.volume, d.uid, d.volume
	}
	before, err := harness.ReadOSDMap(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.BlocklistBefore = len(before.Blocklist)

	id := uint64(time.Now().UnixNano())
	run(t, src, fmt.Sprintf("e2e-guest load %x %s %s", id, c.load, strings.Join(devices, " ")), time.Minute)
	run(t, b.peer, "e2e-guest probe "+b.ip[c.machine], time.Minute)
	w := watchGuests(t, c.machine, m.Metadata.UID, src, harness.CellA)
	defer w.finish(&moveRecord{}) // when the run is given up
	time.Sleep(benchLead)

	host := harness.ReadHostUsage()
	requested := time.Now()
	r.Timeline[bench.StepRequested] = requested
	looked := false
	checkCutOff := func() {
		if looked {
			return
		}
		looked = true
		owed, err := fenceObligations()
		if err != nil {
			problem("whether the source was cut off is not known: %v", err)
		}
		var log []string
		for _, l := range stampedLog(t, harness.ProvidersNamespace, "volumeprovider", "", requested) {
			log = append(log, l.text)
		}
		var cut []string
		for _, att := range harness.CutOff(sources, owed, log) {
			cut = append(cut, volumeOf[att])
		}
		if len(cut) > 0 {
			t.Error(r.SetCutOff(cut))
		}
	}
	defer checkCutOff() // also of a migration that did not get there
	undrain := drainHost(t, src.Node)
	b.waitArrived(t, c.machine, src.Epoch+1, w)
	undrain()
	r.Host = host.Until(harness.ReadHostUsage())
	time.Sleep(benchTail)

	dst := guest(t, c.machine)
	r.TargetEpoch = dst.Epoch
	var load guestload.LoadReport
	var probe guestload.ProbeReport
	stopLoad(t, dst, &load)
	stopLoad(t, b.peer, &probe)
	r.PauseMS, r.OutageMS = load.Ticks.Max(), probe.Replies.Max()
	if len(load.Ticks.Longest) > 1 {
		r.NoiseMS = load.Ticks.Longest[1].MS
	}
	if got := bootID(t, dst); got != b.boot[c.machine] {
		problem("the guest rebooted")
	}
	if dst.Node != r.To || dst.Epoch != src.Epoch+1 {
		problem("%s runs on %s at epoch %d; want %s at %d", c.machine, dst.Node, dst.Epoch, r.To, src.Epoch+1)
	}

	// The guest runs only once every volume is handed over: no cut-off comes later.
	checkCutOff()

	// The source is gone: its VMM, its mappings, its grants, and what the provider still
	// owed for them. The block of one that was cut off stays for hours.
	eventuallyFast(t, 2*time.Minute, "the source to be gone", func() (bool, string) {
		if harness.FindVMM("/proc", src.ID) != 0 {
			return false, "its VMM runs"
		}
		for _, d := range devices {
			if ms, err := mappingsOf(uids[d]); err != nil || len(ms) != 1 {
				return false, fmt.Sprintf("mappings %+v %v", ms, err)
			}
		}
		if len(r.CutOff) == 0 {
			if left, err := handoverFences(sources...); err != nil || len(left) > 0 {
				return false, fmt.Sprintf("fence obligations %+v %v", left, err)
			}
		} else {
			for _, g := range grants {
				if left, err := grantFinalizers(src.Cell, g); err != nil || left != "" {
					return false, fmt.Sprintf("grant %s %v", left, err)
				}
			}
		}
		_, err := env.CellKubectl(ctx, src.Cell, "-n", ns, "get", harness.ResMachineInstance, src.Run, "-o", "name")
		return harness.IsNotFound(err), fmt.Sprintf("its MachineInstance: %v", err)
	})
	r.Timeline[bench.StepSourceGone] = time.Now()
	// The provider drops an obligation before its entry, and the monitor
	// makes about one OSD map a second: an entry is left only if it is still
	// there after benchUnlist.
	for deadline := time.Now().Add(benchUnlist); ; time.Sleep(300 * time.Millisecond) {
		maps, err := harness.OSDMapsSince(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		r.BlocklistAfter = len(maps[len(maps)-1].Blocklist)
		r.Blocklisted = harness.Blocklisted(maps)
		r.BlocklistAdded = nil
		for _, c := range r.Blocklisted {
			if c.Removed.IsZero() {
				r.BlocklistAdded = append(r.BlocklistAdded, c.BlocklistEntry)
			}
		}
		if len(r.BlocklistAdded) == 0 || len(r.CutOff) > 0 || time.Now().After(deadline) {
			break
		}
	}
	left, err := handoverFences(sources...)
	if err != nil {
		t.Fatal(err)
	}
	r.Obligations = len(left)

	// Every write the disks acknowledged is in Ceph.
	if len(load.Writes) != c.volumes {
		problem("%d writers reported, want %d", len(load.Writes), c.volumes)
	}
	for _, wr := range load.Writes {
		x := bench.Writes{Device: wr.Device, Volume: uids[wr.Device], Acked: wr.Acked, AfterPause: wr.Acks.AfterLongest, StallMS: wr.Acks.Max()}
		if len(wr.Acks.Longest) > 0 {
			x.PerSecond = float64(wr.Acked-wr.Acks.AfterLongest) / wr.Acks.Longest[0].StartMS * 1000
		}
		r.WriteStallMS = max(r.WriteStallMS, x.StallMS)
		if wr.Error != "" || wr.Full {
			problem("the writer of %s ended early: %s (disk full: %v)", wr.Device, wr.Error, wr.Full)
		}
		if x.AfterPause < benchMinAcked || x.Acked-x.AfterPause < benchMinAcked {
			problem("%s acknowledged %d writes, %d of them after the pause; want at least %d on each side", wr.Device, x.Acked, x.AfterPause, benchMinAcked)
		}
		if x.Lost, err = checkRecords(x.Volume, id, wr.Acked); err != nil {
			problem("%s: %d of %d acknowledged writes are lost: %v", wr.Device, x.Lost, wr.Acked, err)
		}
		r.Writes = append(r.Writes, x)
	}

	rec := &moveRecord{}
	w.finish(rec)
	if len(rec.SourceRan) == 0 || len(rec.TargetRan) == 0 {
		problem("the vCPU samples show no execution on one side: source %+v, target %+v", rec.SourceRan, rec.TargetRan)
		finished = true
		return false
	}
	r.Timeline[bench.StepSourcePaused], r.Timeline[bench.StepTargetRan] = rec.SourceRan[len(rec.SourceRan)-1].Last, rec.TargetRan[0].First
	r.HostPauseMS = msBetween(r.Timeline[bench.StepSourcePaused], r.Timeline[bench.StepTargetRan])
	if r.HostPauseMS <= 0 {
		problem("two running guests: the source's vCPUs ran until %v, the target's from %v", r.Timeline[bench.StepSourcePaused], r.Timeline[bench.StepTargetRan])
	}
	if rec.LongestSampleGapSeconds > 0.2 {
		t.Logf("the vCPUs were not looked at for %.2f s", rec.LongestSampleGapSeconds)
	}
	var targets []string
	for _, d := range devices {
		targets = append(targets, attachmentOf(t, volumes[d], dst))
	}
	b.timeline(t, r, rec.Events, src.ID, sources, targets, requested)
	r.SetParts()
	t.Logf("%s: pause %.0f ms, write stall %.0f ms, outage %.0f ms, by the host %.0f ms; parts %v; blocklist +%d", r.Case, r.PauseMS, r.WriteStallMS, r.OutageMS, r.HostPauseMS, r.Parts, len(r.BlocklistAdded))
	finished = true
	return r.OnlyCutOff()
}

func msBetween(a, b time.Time) float64 { return float64(b.Sub(a).Microseconds()) / 1000 }

// eventuallyFast is eventually with a poll every 300 ms.
func eventuallyFast(t *testing.T, timeout time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	for deadline := time.Now().Add(timeout); ; time.Sleep(300 * time.Millisecond) {
		done, state := cond()
		if done {
			return
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("waited %v for %s; last state: %s", timeout, what, state)
		}
	}
}

// waitArrived waits until w saw Machine name's run of epoch Running in its cell. The
// watch costs nothing while the clock runs, unlike a poll.
func (b *benchmark) waitArrived(t *testing.T, name string, epoch int64, w *moveWatch) {
	t.Helper()
	eventuallyFast(t, 5*time.Minute, name+" to migrate", func() (bool, string) {
		w.mu.Lock()
		defer w.mu.Unlock()
		state := "no attempt"
		for _, e := range w.events {
			if e.runs(epoch) {
				return true, ""
			}
			if x := e.Execution; x != nil {
				if x.RollingBack != "" || x.Epoch > epoch {
					t.Fatalf("the migration of %s to epoch %d did not get there: %+v", name, epoch, x)
				}
				state = fmt.Sprintf("%+v", *x)
			}
		}
		return false, state
	})
}

// stopLoad stops g's e2e-guest and reads its report.
func stopLoad(t *testing.T, g harness.Guest, into any) {
	t.Helper()
	out := run(t, g, "e2e-guest stop", 2*time.Minute)
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), into); err != nil {
		t.Fatalf("the report of %s: %v\n%s", g.ID, err, out)
	}
}

// checkRecords reads the first n records of run from volume uid's image in
// Ceph itself, past every host's mapping, and returns how many are lost.
func checkRecords(uid string, run uint64, n int) (lost int, err error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", harness.CephContainer, "sh", "-c",
		`rbd -c /out/ceph.conf -k /out/ceph.client.admin.keyring --no-progress export "$0" - 2>/dev/null | tail -c +"$1" | head -c "$2"`,
		harness.CephPool+"/"+uid+"/disk", strconv.Itoa(guestload.Offset+1), strconv.Itoa((n+1)*guestload.BlockSize))
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	lost, err = guestload.CheckStream(out, run, n)
	_ = cmd.Wait() // a short read is CheckStream's error
	return lost, err
}

// timeline fills r.Timeline from what the watches and the storage provider's
// logs show. sources and targets are the attachments of the two runs.
func (b *benchmark) timeline(t *testing.T, r *bench.Run, events []moveEvent, srcUID string, sources, targets []string, requested time.Time) {
	t.Helper()
	first := func(step string, at time.Time) {
		if r.Timeline[step].IsZero() {
			r.Timeline[step] = at
		}
	}
	for _, e := range events {
		if e.At.Before(requested) {
			continue
		}
		if x := e.Execution; x != nil {
			if step := map[string]string{cellPreparing: bench.StepPreparing, cellMigrating: bench.StepMigrating, cellArrived: bench.StepSwitching}[x.step(r.TargetEpoch)]; step != "" {
				first(step, e.At)
			}
		}
		switch {
		case e.runs(r.TargetEpoch):
			first(bench.StepSucceeded, e.At)
		case e.Kind == "MachineInstance" && e.CentralUID == srcUID && e.Report != nil && e.Report.Phase == "Succeeded":
			first(bench.StepSourceReported, e.At)
		case e.Kind == "NetworkAttachment" && e.Epoch == r.TargetEpoch && e.PromotedEpoch == r.TargetEpoch:
			first(bench.StepNetPromoted, e.At)
		}
	}
	r.TotalMS = msBetween(requested, r.Timeline[bench.StepSucceeded])

	provider := stampedLog(t, harness.ProvidersNamespace, "volumeprovider", "", requested)
	plugin := stampedLog(t, harness.CellOf(r.To).Namespace, "volumeplugin", r.To, requested)
	// The provider that takes the source's word names the source's attachment.
	show := func(s bench.LogStep, lines []stamped, atts []string) {
		n := 0
		for _, l := range lines {
			if !s.Shows(l.text) || !slices.ContainsFunc(atts, func(att string) bool { return strings.Contains(l.text, att) }) {
				continue
			}
			n++
			if at := r.Timeline[s.Step]; at.IsZero() || s.Last == l.at.After(at) {
				r.Timeline[s.Step] = l.at
			}
		}
		if n < r.Volumes {
			t.Logf("%d log lines %q for %d volumes: the step %s may be incomplete", n, s.Texts, r.Volumes, s.Step)
		}
	}
	for _, s := range bench.ProviderSteps {
		show(s, provider, slices.Concat(targets, sources))
	}
	for _, s := range bench.PluginSteps {
		show(s, plugin, targets)
	}
}

// stamped is a log line and when the container wrote it: the runtime's
// timestamp, which is finer than the provider's own.
type stamped struct {
	at   time.Time
	text string
}

// stampedLog is podLog with the lines' times, from since on.
func stampedLog(t *testing.T, namespace, component, node string, since time.Time) []stamped {
	t.Helper()
	args := []string{"-n", namespace, "get", "pods", "-l", "app.kubernetes.io/component=" + component, "-o", "name"}
	if node != "" {
		args = append(args, "--field-selector", "spec.nodeName="+node)
	}
	var lines []stamped
	for _, pod := range strings.Fields(kubectl(t, args...)) {
		in := bufio.NewScanner(strings.NewReader(kubectl(t, "-n", namespace, "logs", pod, "--timestamps", "--since-time", since.UTC().Format(time.RFC3339))))
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			stamp, text, _ := strings.Cut(in.Text(), " ")
			if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil && !at.Before(since) {
				lines = append(lines, stamped{at, text})
			}
		}
	}
	return lines
}

// append adds r to the results.
func (b *benchmark) append(t *testing.T, r *bench.Run) {
	t.Helper()
	line, err := json.Marshal(r)
	if err != nil {
		t.Error(err)
		return
	}
	f, err := os.OpenFile(filepath.Join(b.dir, bench.RunsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Error(err)
		return
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Error(err)
	}
}

// conditions records what the results were measured on.
func (b *benchmark) conditions(t *testing.T) {
	t.Helper()
	ceph, err := harness.Ceph(ctx, "version")
	if err != nil {
		t.Fatal(err)
	}
	c := map[string]any{
		"at": time.Now().UTC(), "revisions": env.Tags, "ceph": strings.TrimSpace(ceph),
		"cpus": runtime.NumCPU(), "cpu": procField("/proc/cpuinfo", "model name"), "kernel": strings.TrimSpace(readFile("/proc/sys/kernel/osrelease")),
		"memTotal": procField("/proc/meminfo", "MemTotal"), "memAvailable": procField("/proc/meminfo", "MemAvailable"),
		"machineClass": harness.MachineClass + ": 1 vCPU, 512Mi", "diskSize": benchDiskSize, "recordBytes": guestload.BlockSize, "loads": guestload.Loads,
		"lead": benchLead.String(), "tail": benchTail.String(),
	}
	out, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(b.dir, "conditions-"+time.Now().UTC().Format("20060102T150405Z")+".json"), append(out, '\n'), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// procField is the value of the first "key : value" line of file.
func procField(file, key string) string {
	for line := range strings.Lines(readFile(file)) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
