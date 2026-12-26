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
// exactly the fresh Machines that need it. Two Machines per outage, each
// outage on its own and then ended:
//
//	Workload                Ceph unavailable   EVPN unavailable
//	Ceph, no network        blocked, names     runs
//	                        the VolumePool
//	Ceph + evpn             blocked, names     blocked, names
//	                        the VolumePool     the plugin
//
// Every Machine has a disk and Ceph is the only storage, so there is none yet that an
// outage of Ceph must not block. That column comes back with a second storage provider.
//
// Ceph unavailable: the volumeprovider is cut off the cluster
// (harness.CutVolumeProvider), so it reports its pool and every host not ready.
// Central gives no cell a Machine that needs the pool, and the Machine says so, naming
// it (waitPoolOut). EVPN unavailable: the node agents leave every host, so no cell
// offers the plugin, and central places nothing that needs it (Unschedulable). Between
// the two the volumeprovider is scaled to 0: its reports go stale with its Lease, and a
// Machine that needs it is blocked (NoProvider). During the EVPN outage cell-b's host
// also loses its Ceph volumeplugin, for a Machine that selects cell-b only. Only healthy
// hosts count for a place, and central does not see that a volumeplugin fails: it gives
// the Machine to cell-b, where no host fits (NoFit), and cell-b gives it back. From then on
// central has it and asks cell-b again after a wait (BackingOff), as no other cell is
// allowed (waitGivenBack). The table's Machines select cell-a, so that this concerns none
// of them.
//
// After each end of an outage every blocked Machine runs, with nobody
// doing anything to it. vm-a and vm-b, on both cell-a hosts, run on
// throughout: the same boot, units and epochs, vm-b's pings to vm-a are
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
	eventually(t, 2*time.Minute, "the VolumePool "+harness.VolumePool+" not to be Ready", func() (bool, string, error) {
		var p harness.ProviderObject
		err := env.Get(ctx, &p, harness.ResVolumePool, harness.VolumePool)
		c := harness.ConditionOf(p.Status.Conditions, "Ready")
		return c != nil && c.Status == "False", fmt.Sprintf("%+v", p.Status.Conditions), err
	})
	cephOut.apply(t)
	for _, m := range cephOut.all() {
		rec.Blocked[m] = waitPoolOut(t, m, "ProviderUnavailable")
	}
	time.Sleep(staysBlocked)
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
	apply(t, machineManifest(stale, harness.CellA.Name))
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
	inB := watchStates[moveObject](t, harness.CellB, harness.ResMachineInstance)
	apply(t, machineManifest(noFit, harness.CellB.Name))
	waitMachine(t, evpnOut.ceph, 5*time.Minute, evpnOut.ceph+" to run without evpn", running(cellHosts(t, "cell-a")...))
	// evpn is the only network of the hosts, so without its agents a cell reports none.
	rec.Blocked[evpnOut.both] = []string{waitUnplaced(t, evpnOut.both, "it reports no network profile")}
	rec.Blocked[noFit] = waitGivenBack(t, noFit, inB, harness.VolumeDriver)
	time.Sleep(staysBlocked)
	notPlaced(t, evpnOut.both, noFit)
	neverPlaced(t, noFit, inB)
	w.check(t, "while the hosts had no evpn agent")
	since = time.Now()
	agents()
	waitRunning(t, "after the agents' return", evpnOut.both, noFit)
	rec.RestoredSeconds["agents"] = time.Since(since).Seconds()
	isDelegatedTo(t, noFit, harness.CellB)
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

// table is the two Machines of one outage, by what they need.
type table struct{ ceph, both string }

func tableOf(prefix string) table { return table{prefix + "-ceph", prefix + "-both"} }

func (r table) all() []string { return []string{r.ceph, r.both} }

// apply makes the Machines, for cell-a.
func (r table) apply(t *testing.T) {
	t.Helper()
	apply(t, machineManifest(r.ceph, harness.CellA.Name)+"---\n"+
		machineManifest(r.both, harness.CellA.Name, nic{harness.NetworkClass, evpnRef}))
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

// grantConditions is the phase and the False conditions of the VolumeAttachments of
// Machine name's boot volume, in central and in every cell.
func grantConditions(t *testing.T, name string) []string {
	t.Helper()
	uid := volumeUID(t, name+"-root")
	var out []string
	for _, scope := range harness.RuntimeScopes() {
		gs, err := grantsOfVolume(scope, uid)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range gs {
			out = append(out, fmt.Sprintf("%s's %s phase %q", scope, g.Metadata.Name, g.Status.Phase))
			for _, c := range g.Status.Conditions {
				if c.Status == "False" {
					out = append(out, fmt.Sprintf("%s's %s %s=False/%s: %s", scope, g.Metadata.Name, c.Type, c.Reason, c.Message))
				}
			}
		}
	}
	return out
}

// waitPoolOut waits until Machine name says that its boot volume waits for the
// VolumePool, with reason and naming the pool, and returns what the Machine, its
// instance and its grants say then. Central asks for the pool before it gives the
// Machine to a cell, and then the Machine is not delegated (DelegationReady). If central
// did not know of the outage yet, the grant waits (VolumesReady): right after its start
// central takes a provider for alive until its Lease, timed from there, ran out.
func waitPoolOut(t *testing.T, name, reason string) []string {
	t.Helper()
	waitMachine(t, name, 2*time.Minute, name+" to wait for "+harness.VolumePool+" with "+reason, func(m harness.Machine) (bool, error) {
		return slices.ContainsFunc(m.Status.Conditions, func(c harness.Condition) bool {
			return (c.Type == "DelegationReady" || c.Type == "VolumesReady") && c.Status == "False" && c.Reason == reason && strings.Contains(c.Message, harness.VolumePool)
		}), nil
	})
	return append(falseConditions(t, name), grantConditions(t, name)...)
}

// waitGivenBack waits until central has Machine name again, as its cell gave it back
// (NoRoom), and waits before it asks for a place once more (BackingOff). That comes
// with the third refusal: central begins the first new round of the cells at once. runs are
// the states of the cell's instances: one of the Machine's must have said that no host fits,
// naming why. It returns that and what the Machine says then.
func waitGivenBack(t *testing.T, name string, runs *stateWatch[moveObject], why string) []string {
	t.Helper()
	waitMachine(t, name, 3*time.Minute, name+" to be given back by "+runs.where+", and to wait in central", func(m harness.Machine) (bool, error) {
		c := harness.ConditionOf(m.Status.Conditions, "Recovery")
		return c != nil && c.Status == "False" && c.Reason == "BackingOff" && strings.Contains(c.Message, "NoRoom") &&
			m.Status.Responsible.String() == "central", nil
	})
	var said []string
	for _, x := range runs.states() {
		c := harness.ConditionOf(x.Status.Conditions, "HostScheduled")
		if strings.HasPrefix(x.Metadata.Name, name+".e") && c != nil && c.Status == "False" && c.Reason == "NoFit" && strings.Contains(c.Message, why) {
			said = append(said, fmt.Sprintf("%s's %s HostScheduled=False/NoFit: %s", runs.where, x.Metadata.Name, c.Message))
		}
	}
	if said = slices.Compact(said); len(said) == 0 {
		t.Errorf("%s gave %s back, and none of its instances said NoFit for %s", runs.where, name, why)
	}
	return append(said, falseConditions(t, name)...)
}

// neverPlaced fails if any instance of Machine name had a host, by the states runs, or if
// it has a Fence: nothing of it ran, so there is nothing to cut off.
func neverPlaced(t *testing.T, name string, runs *stateWatch[moveObject]) {
	t.Helper()
	for _, x := range runs.states() {
		if strings.HasPrefix(x.Metadata.Name, name+".e") && x.Status.Host != "" {
			t.Errorf("%s's %s had the host %s; it must have none", runs.where, x.Metadata.Name, x.Status.Host)
		}
	}
	if fs := fencesOf(t, name); len(fs) != 0 {
		t.Errorf("%s has the Fences %v, and nothing of it ran", name, fs)
	}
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
			left, err := heldBy(uids[n])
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
	m     harness.MachineStatus
	boot  string
	units []string
}

const steadyPings = "/tmp/steady.ping"

func watchSteady(t *testing.T) *steady {
	t.Helper()
	w := &steady{}
	for _, n := range []string{vmA, vmB} {
		m, g := machine(t, n), guest(t, n)
		w.vms = append(w.vms, steadyVM{name: n, g: g, m: m.Status, boot: bootID(t, g), units: vmUnits(t, m.Status.Host, g.ID)})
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
		if m := machine(t, v.name); m.Status.Epoch != v.m.Epoch || m.Status.ExecutionEpoch != v.g.Epoch || m.Status.Host != v.g.Node || m.Status.State != "Running" {
			t.Errorf("%s: %s was Running on %s at epoch %d of %d, now it is %s", when, v.name, v.g.Node, v.g.Epoch, v.m.Epoch, statusOf(m))
		}
		if id := bootID(t, v.g); id != v.boot {
			t.Errorf("%s: %s's boot id went from %s to %s", when, v.name, v.boot, id)
		}
		if u := vmUnits(t, v.g.Node, v.g.ID); !slices.Equal(u, v.units) {
			t.Errorf("%s: %s's units on %s went from %v to %v", when, v.name, v.g.Node, v.units, u)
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
