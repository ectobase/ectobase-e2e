// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// staleWithin bounds how long after the end of a provider's process its
	// reports are stale: its Lease's 40 s, and central's reaction.
	staleWithin = 60 * time.Second
	// staysBlocked is how long a Machine that no host takes is watched
	// after its reason showed.
	staysBlocked = 15 * time.Second
	// providerPing is the interval of the running VMs' pings, and
	// providerOutage the longest time without an answer they may show.
	providerPing   = 500 * time.Millisecond
	providerOutage = 3 * time.Second
)

// independenceRecord is artifacts/record/provider-independence.json:
// observations, never assertions. Durations are seconds.
type independenceRecord struct {
	// CephNotReady is from the cut to the reports' ProviderUnavailable;
	// CephStale from the end of the provider's process to stale reports.
	CephNotReadySeconds float64 `json:"cephNotReadySeconds"`
	CephStaleSeconds    float64 `json:"cephStaleSeconds"`
	// Blocked is what named the reason each Machine waited for, by Machine.
	Blocked map[string][]string `json:"blocked"`
	// RestoredSeconds is from each restore to the last blocked Machine
	// Running, by outage.
	RestoredSeconds map[string]float64 `json:"restoredSeconds"`
	// PingSilenceSeconds is the longest time vm-b had no answer from vm-a.
	PingSilenceSeconds float64 `json:"pingSilenceSeconds"`
}

// testProviderIndependence (M4 plan §6): an outage of one provider blocks
// exactly the fresh Machines that need it. Four Machines per outage, each
// outage on its own and then ended:
//
//	Workload                Ceph unavailable   EVPN unavailable
//	diskless, networkless   runs               runs
//	diskless + evpn         runs               blocked, names the plugin
//	Ceph, no network        blocked, names     runs
//	                        the VolumePool
//	Ceph + evpn             blocked            blocked
//
// Ceph unavailable: the volumeprovider is cut off the cluster
// (harness.CutVolumeProvider), so it reports every host not ready
// (ProviderUnavailable), and so say the grants (Ready=False) and the
// Machines that wait for it (VolumesReady=False), naming the pool; they are
// placed nowhere. EVPN unavailable: the node agents leave every
// host, so no cell offers the plugin, and central places nothing that
// needs it (Unschedulable). Between the two the volumeprovider is scaled to
// 0: its reports go stale with its Lease, and a Machine that needs it is
// blocked (VolumesReady=False/NoProvider). During the EVPN outage cell-b's host also loses its Ceph
// volumeplugin, for a Machine that selects cell-b only: central places it
// (Ceph itself serves), and no host fits (HostScheduled=False/NoFit). The
// table's Machines select cell-a, so that this concerns none of them.
//
// After each end of an outage every blocked Machine runs, with nobody
// doing anything to it. vm-a and vm-b, on both cell-a hosts, run on
// throughout: the same boot, units and epoch, vm-b's pings to vm-a are
// answered, and vm-a's disk takes writes. Afterwards nothing of the
// scenario is left.
func testProviderIndependence(t *testing.T) {
	rec := &independenceRecord{Blocked: map[string][]string{}, RestoredSeconds: map[string]float64{}}
	t.Cleanup(func() { record(t, "provider-independence.json", rec) })
	const stale, noFit = "pi-stale", "pi-nofit"
	cephOut, evpnOut := tableOf("pi-c"), tableOf("pi-e")

	// The boot volumes first: an import needs Ceph.
	withDisk := []string{stale, noFit, cephOut.ceph, cephOut.both, evpnOut.ceph, evpnOut.both}
	var vols []string
	for _, m := range withDisk {
		vols = append(vols, volumeYAML(m))
	}
	apply(t, strings.Join(vols, "---\n"))
	for _, m := range withDisk {
		waitVolume(t, m+"-root")
	}
	w := watchSteady(t)

	// Ceph unavailable.
	heal := restoring(t, "the volumeprovider's network", env.HealVolumeProvider)
	since := time.Now()
	if err := env.CutVolumeProvider(ctx); err != nil {
		t.Fatal(err)
	}
	waitPoolReports(t, 2*time.Minute, "not ready, ProviderUnavailable", func(r harness.HostProviderStatus) bool {
		c := harness.ConditionOf(r.Status.Conditions, "Ready")
		return c != nil && c.Status == "False" && c.Reason == "ProviderUnavailable"
	})
	rec.CephNotReadySeconds = time.Since(since).Seconds()
	cephOut.apply(t)
	for _, m := range []string{cephOut.bare, cephOut.evpn} {
		waitMachine(t, m, 5*time.Minute, m+" to run without Ceph", running(cellHosts(t, "cell-a")...))
	}
	for _, m := range []string{cephOut.ceph, cephOut.both} {
		rec.Blocked[m] = waitPoolOut(t, m, "ProviderUnavailable")
		if !slices.ContainsFunc(rec.Blocked[m], func(c string) bool {
			return strings.HasPrefix(c, "VolumeAttachment Ready=False/ProviderUnavailable: ") && strings.Contains(c, harness.VolumePool)
		}) {
			t.Fatalf("%s's volume grant does not say Ready=False/ProviderUnavailable naming %s: %v", m, harness.VolumePool, rec.Blocked[m])
		}
	}
	notPlaced(t, cephOut.ceph, cephOut.both)
	w.check(t, "while Ceph was cut off its provider")
	since = time.Now()
	heal()
	waitRunning(t, "after Ceph's return", cephOut.ceph, cephOut.both)
	rec.RestoredSeconds["ceph"] = time.Since(since).Seconds()
	deleteMachines(t, cephOut.all()...)

	// The volumeprovider gone.
	if err := env.WaitHostProviders(ctx, harness.CellA, 3*time.Minute); err != nil {
		t.Fatal(err)
	}
	scaleUp := restoring(t, "the volumeprovider", func(c context.Context) error { return env.ScaleVolumeProvider(c, 1) })
	if err := env.ScaleVolumeProvider(ctx, 0); err != nil {
		t.Fatal(err)
	}
	since = time.Now()
	waitPoolReports(t, staleWithin, "stale", func(r harness.HostProviderStatus) bool {
		return r.Status.ObservedGeneration != r.Metadata.Generation
	})
	rec.CephStaleSeconds = time.Since(since).Seconds()
	apply(t, machineManifest(stale, harness.CellA.Name, true))
	rec.Blocked[stale] = waitPoolOut(t, stale, "NoProvider")
	time.Sleep(staysBlocked)
	notPlaced(t, stale)
	w.check(t, "while the volumeprovider was gone")
	since = time.Now()
	scaleUp()
	waitRunning(t, "after the volumeprovider's return", stale)
	rec.RestoredSeconds["volumeprovider"] = time.Since(since).Seconds()

	// EVPN unavailable, and cell-b's host without its volumeplugin.
	for _, c := range harness.Cells {
		if err := env.WaitHostProviders(ctx, c, 3*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	agents := restoring(t, "the hosts' agents", func(c context.Context) error {
		return errors.Join(env.RestoreAgent(c, harness.EvpnAgent), env.RestoreAgent(c, harness.CephAgent))
	})
	hostB := cellHosts(t, harness.CellB.Name)[0]
	if err := env.RemoveAgent(ctx, harness.EvpnAgent, harness.AllHosts()...); err != nil {
		t.Fatal(err)
	}
	if err := env.RemoveAgent(ctx, harness.CephAgent, hostB); err != nil {
		t.Fatal(err)
	}
	eventually(t, 2*time.Minute, "no cell to offer "+harness.NetworkPlugin+", nor "+hostB+" "+harness.VolumeDriver, func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, harness.CellB, &h, harness.ResHost, hostB); err != nil {
			return false, "", err
		}
		a, b := computeCell(t, harness.CellA), computeCell(t, harness.CellB)
		return !a.OffersNetwork(harness.NetworkPlugin) && !b.OffersNetwork(harness.NetworkPlugin) && !h.ServesVolumes(harness.VolumeDriver),
			fmt.Sprintf("cell-a %+v, cell-b %+v, %s %+v", a.Status.NetworkProfiles, b.Status.NetworkProfiles, hostB, h.Status.VolumePlugins), nil
	})
	evpnOut.apply(t)
	apply(t, machineManifest(noFit, harness.CellB.Name, true))
	for _, m := range []string{evpnOut.bare, evpnOut.ceph} {
		waitMachine(t, m, 5*time.Minute, m+" to run without evpn", running(cellHosts(t, "cell-a")...))
	}
	for _, m := range []string{evpnOut.evpn, evpnOut.both} {
		rec.Blocked[m] = []string{waitUnplaced(t, m, harness.NetworkPlugin)}
	}
	waitMachine(t, noFit, 3*time.Minute, noFit+" to fit no host for want of a volumeplugin", func(m harness.Machine) (bool, error) {
		c := harness.ConditionOf(m.Status.Conditions, "HostScheduled")
		return c != nil && c.Status == "False" && c.Reason == "NoFit" && strings.Contains(c.Message, harness.VolumeDriver), nil
	})
	rec.Blocked[noFit] = falseConditions(t, noFit)
	notPlaced(t, evpnOut.evpn, evpnOut.both, noFit)
	w.check(t, "while the hosts had no evpn agent")
	since = time.Now()
	agents()
	waitRunning(t, "after the agents' return", evpnOut.evpn, evpnOut.both, noFit)
	rec.RestoredSeconds["agents"] = time.Since(since).Seconds()
	g := guest(t, evpnOut.both)
	address(t, g)
	ping(t, g, s.ipA)
	rec.PingSilenceSeconds = w.finish(t)

	deleteMachines(t, append(evpnOut.all(), stale, noFit)...)
	kubectl(t, "-n", ns, "delete", harness.ResVolume, stale+"-root", noFit+"-root", cephOut.ceph+"-root", cephOut.both+"-root",
		evpnOut.ceph+"-root", evpnOut.both+"-root", "--wait=false")
	for _, m := range withDisk {
		volumeGone(t, m+"-root")
	}
	waitMappings(t, 2)
	hostIsEmpty(t, hostB)
	for _, c := range harness.Cells {
		if err := env.WaitHostProviders(ctx, c, 3*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
}

// table is the four Machines of one outage, by what they need.
type table struct{ bare, evpn, ceph, both string }

func tableOf(prefix string) table {
	return table{prefix + "-bare", prefix + "-evpn", prefix + "-ceph", prefix + "-both"}
}

func (r table) all() []string { return []string{r.bare, r.evpn, r.ceph, r.both} }

// apply makes the Machines, for cell-a.
func (r table) apply(t *testing.T) {
	t.Helper()
	evpn := nic{harness.NetworkClass, evpnRef}
	apply(t, strings.Join([]string{
		machineManifest(r.bare, harness.CellA.Name, false),
		machineManifest(r.evpn, harness.CellA.Name, false, evpn),
		machineManifest(r.ceph, harness.CellA.Name, true),
		machineManifest(r.both, harness.CellA.Name, true, evpn),
	}, "---\n"))
}

// restoring returns undo as a function that runs it once, failing the test
// if it fails, and makes a cleanup of it for a scenario that stops early.
func restoring(t *testing.T, what string, undo func(context.Context) error) func() {
	done := false
	restore := func() {
		if done {
			return
		}
		done = true
		c, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		if err := undo(c); err != nil {
			t.Errorf("restoring %s: %v", what, err)
		}
	}
	t.Cleanup(restore)
	return restore
}

// waitPoolReports waits until ok accepts the VolumePool's report on every
// host, as its cell sees it.
func waitPoolReports(t *testing.T, timeout time.Duration, what string, ok func(harness.HostProviderStatus) bool) {
	t.Helper()
	eventually(t, timeout, "the VolumePool's report on every host to be "+what, func() (bool, string, error) {
		done, state := true, []string{}
		for _, c := range harness.Cells {
			var reports harness.List[harness.HostProviderStatus]
			if err := env.CellGet(ctx, c, &reports, harness.ResHostProviderStatus); err != nil {
				return false, "", err
			}
			for _, h := range c.Hosts {
				uid := hostUID(t, c, h)
				i := slices.IndexFunc(reports.Items, func(r harness.HostProviderStatus) bool {
					return r.Spec.HostRef.UID == uid && r.Spec.ProviderRef.Kind == harness.KindVolumePool && r.Spec.ProviderRef.Name == harness.VolumePool
				})
				if i < 0 {
					return false, "no report on " + h, nil
				}
				done = done && ok(reports.Items[i])
				state = append(state, fmt.Sprintf("%s: %v", h, reports.Items[i].NotReady()))
			}
		}
		return done, strings.Join(state, "; "), nil
	})
}

// falseConditions are the False conditions of Machine name and of its
// central instances, each with its reason and message.
func falseConditions(t *testing.T, name string) []string {
	t.Helper()
	var out []string
	add := func(of string, cs []harness.Condition) {
		for _, c := range cs {
			if c.Status == "False" {
				out = append(out, fmt.Sprintf("%s %s=False/%s: %s", of, c.Type, c.Reason, c.Message))
			}
		}
	}
	add("Machine", machine(t, name).Status.Conditions)
	var l harness.List[instance]
	if err := env.Get(ctx, &l, "-n", ns, harness.ResMachineInstance); err != nil {
		t.Fatal(err)
	}
	for _, i := range l.Items {
		if strings.HasPrefix(i.Metadata.Name, name+".e") {
			add("MachineInstance", i.Status.Conditions)
		}
	}
	return out
}

// grantConditions is the phase and the False conditions of the
// VolumeAttachments of Machine name's boot volume.
func grantConditions(t *testing.T, name string) []string {
	t.Helper()
	var v harness.Volume
	if err := env.Get(ctx, &v, "-n", ns, harness.ResVolume, name+"-root"); err != nil {
		t.Fatal(err)
	}
	gs, err := grantsOf(central, "storage.ectobase.dev/volume-uid="+v.Metadata.UID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range gs {
		out = append(out, fmt.Sprintf("VolumeAttachment phase %q", g.Status.Phase))
		for _, c := range g.Status.Conditions {
			if c.Status == "False" {
				out = append(out, fmt.Sprintf("VolumeAttachment %s=False/%s: %s", c.Type, c.Reason, c.Message))
			}
		}
	}
	return out
}

// waitPoolOut waits until Machine name says that its boot volume waits for
// the VolumePool: VolumesReady=False with reason, naming the pool. It
// returns what the Machine, its instance and its grant say then.
func waitPoolOut(t *testing.T, name, reason string) []string {
	t.Helper()
	waitMachine(t, name, 2*time.Minute, name+" to show VolumesReady=False/"+reason+" naming "+harness.VolumePool, func(m harness.Machine) (bool, error) {
		c := harness.ConditionOf(m.Status.Conditions, "VolumesReady")
		return c != nil && c.Status == "False" && c.Reason == reason && strings.Contains(c.Message, harness.VolumePool), nil
	})
	return append(falseConditions(t, name), grantConditions(t, name)...)
}

// notPlaced fails for each Machine that has a host or runs.
func notPlaced(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if m := machine(t, n); m.Status.Host != "" || m.Status.State == "Running" {
			t.Errorf("%s is %s on the host %q; it must have none", n, m.Status.State, m.Status.Host)
		}
	}
}

// waitRunning waits until every Machine runs.
func waitRunning(t *testing.T, when string, names ...string) {
	t.Helper()
	for _, n := range names {
		waitMachine(t, n, 8*time.Minute, n+" to run "+when, running())
	}
}

// deleteMachines deletes the Machines and waits until nothing of them is
// left.
func deleteMachines(t *testing.T, names ...string) {
	t.Helper()
	uids := map[string]string{}
	for _, n := range names {
		uids[n] = machine(t, n).Metadata.UID
	}
	kubectl(t, append([]string{"-n", ns, "delete", harness.ResMachine, "--wait=false"}, names...)...)
	for _, n := range names {
		eventually(t, 10*time.Minute, n+" and its runtime objects to be gone", func() (bool, string, error) {
			left, err := heldBy(n, uids[n])
			return err == nil && len(left) == 0, fmt.Sprint(left), err
		})
	}
}

// steady watches that vm-a and vm-b run on undisturbed: vm-b pings vm-a
// from watchSteady to finish.
type steady struct {
	vms []steadyVM
	b   harness.Guest
}

type steadyVM struct {
	name  string
	g     harness.Guest
	epoch int64
	host  string
	boot  string
	units []string
}

const steadyPings = "/tmp/steady.ping"

func watchSteady(t *testing.T) *steady {
	t.Helper()
	w := &steady{}
	for _, n := range []string{vmA, vmB} {
		m, g := machine(t, n), guest(t, n)
		w.vms = append(w.vms, steadyVM{name: n, g: g, epoch: m.Status.Epoch, host: m.Status.Host, boot: bootID(t, g), units: vmUnits(t, m.Status.Host, g.ID)})
		w.b = g
	}
	ping(t, w.b, s.ipA)
	run(t, w.b, fmt.Sprintf("ping -i %.1f %s >%s 2>&1 & echo $! >/tmp/steady.pid", providerPing.Seconds(), s.ipA, steadyPings), time.Minute)
	return w
}

// check fails unless both VMs are what they were, and writes to vm-a's
// disk.
func (w *steady) check(t *testing.T, when string) {
	t.Helper()
	for _, v := range w.vms {
		if m := machine(t, v.name); m.Status.Epoch != v.epoch || m.Status.Host != v.host || m.Status.State != "Running" {
			t.Errorf("%s: %s was Running on %s at epoch %d, now it is %s", when, v.name, v.host, v.epoch, statusOf(m))
		}
		if id := bootID(t, v.g); id != v.boot {
			t.Errorf("%s: %s's boot id went from %s to %s", when, v.name, v.boot, id)
		}
		if u := vmUnits(t, v.host, v.g.ID); !slices.Equal(u, v.units) {
			t.Errorf("%s: %s's units on %s went from %v to %v", when, v.name, v.host, v.units, u)
		}
	}
	s.dataHash = writeData(t, w.vms[0].g)
	if got := readData(t, w.vms[0].g); got != s.dataHash {
		t.Errorf("%s: what vm-a wrote does not read back", when)
	}
}

// finish checks the VMs a last time, ends the pings, fails if vm-a was
// silent for longer than providerOutage, and returns the longest silence.
func (w *steady) finish(t *testing.T) float64 {
	t.Helper()
	w.check(t, "after the outages")
	out := run(t, w.b, "kill -INT $(cat /tmp/steady.pid); sleep 1; tail -n 3 "+steadyPings+"; "+
		harness.PingGapsScript(steadyPings, providerPing.Seconds())+"; rm -f "+steadyPings, time.Minute)
	tx, rx, ok := harness.PingCount(out)
	lost, silence, _, found := harness.ParsePingGaps(out)
	if !ok || !found || rx == 0 {
		t.Fatalf("vm-b's pings across the outages: %q", out)
	}
	t.Logf("vm-b's pings across the outages: %d of %d answered, at most %d lost in a row, %.1f s of silence", rx, tx, lost, silence)
	if silence > providerOutage.Seconds() {
		t.Errorf("vm-b could not reach vm-a for %.1f s, more than %v", silence, providerOutage)
	}
	return silence
}
