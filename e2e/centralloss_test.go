// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// centralOutage is how long central is down at least, its external
	// endpoint and its ectobase API: longer than a heartbeat Lease and the
	// controller manager's cell-grace together.
	centralOutage = 5 * time.Minute
	// kubeAPIOutage is how long central's kube-apiserver is down at least, as the
	// first part of the outage: several times longer than any Lease, BGP hold time
	// or grace of the evpn provider.
	kubeAPIOutage = 2 * time.Minute
	// maxPingGap is how many of vm-b's pings, one a second, may stay unanswered in
	// a row: a busy machine, not a lost route.
	maxPingGap = 5
	// cellGrace is the controller manager's cell-grace
	// (values/ectobase-central.yaml).
	cellGrace = 90 * time.Second
	// frozenMargin is the time past central's Frozen window (see
	// testCentralLoss) before the scenario checks that no cell is Lost.
	frozenMargin = 20 * time.Second
	// centralAPI and centralControllers are central's ectobase API and its
	// controllers.
	centralAPI         = "deployment/ectobase-apiserver"
	centralControllers = "deployment/ectobase-controller-manager"
	// brokerPods and computeletPods select cell-a's broker and computelet pods.
	brokerPods     = harness.BrokerPods
	computeletPods = "app.kubernetes.io/instance=ectobase,app.kubernetes.io/component=computelet"
	// probeVolume is the Volume of the round trip after the restoration.
	probeVolume = vmB + "-probe"
	// evpnControllerPods selects evpn's controller.
	evpnControllerPods = "app.kubernetes.io/instance=evpn,app.kubernetes.io/component=controller"
)

// cellALease is cell-a's heartbeat Lease in central's harness.CellNamespace,
// which cell-a's broker renews as the cell's principal.
var cellALease = harness.CellLease(harness.CellA.Name)

// centralLossRecord is what the scenario records (spec §8.2): observations,
// never assertions. Durations are seconds; -1 means it did not happen.
type centralLossRecord struct {
	OutageSeconds     float64 `json:"outageSeconds"`
	PingsSent         int     `json:"pingsSent"`
	PingsAnswered     int     `json:"pingsAnswered"`
	LongestGapSeconds int     `json:"longestGapSeconds"`
	// KubeAPIOutageSeconds is how long central's kube-apiserver was down.
	KubeAPIOutageSeconds float64 `json:"kubeAPIOutageSeconds"`
	// EvpnLeadsAgainSeconds is when evpn's frozen controller led again, counted
	// from when the kube-apiserver was back, and EvpnReplacedSeconds when its
	// replaced pod led, counted from the deletion: both without the ectobase API.
	EvpnLeadsAgainSeconds float64 `json:"evpnLeadsAgainSeconds"`
	EvpnReplacedSeconds   float64 `json:"evpnReplacedSeconds"`
	PowerEditError        string  `json:"powerEditError"`
	// CellLeaseRenewTimes are cell-a's heartbeat Lease's renewTime before the
	// outage, at its end, and after central's Frozen window.
	CellLeaseRenewTimes []string `json:"cellLeaseRenewTimes"`
	// BrokerDeletedAt is when the deletion of cell-a's broker pod
	// returned; CellLeaseRenewedInOutage is whether the Lease's renewTime
	// at the end of the outage is later, that is whether the restarted
	// broker renewed it while central's ectobase API was down.
	BrokerDeletedAt            string  `json:"brokerDeletedAt"`
	CellLeaseRenewedInOutage   bool    `json:"cellLeaseRenewedInOutage"`
	ComputeletReadySeconds     float64 `json:"computeletReadySeconds"`
	BrokerReadyInOutageSeconds float64 `json:"brokerReadyInOutageSeconds"`
	APIBackSeconds             float64 `json:"apiBackSeconds"`
	BrokerReadyAfterSeconds    float64 `json:"brokerReadyAfterSeconds"`
	ProbeStagedSeconds         float64 `json:"probeStagedSeconds"`
	ProbeReleasedSeconds       float64 `json:"probeReleasedSeconds"`
	// AuthorityBefore, AuthorityInOutage and AuthorityAfter are each cell's
	// execution authority (its CellIdentity's) before the outage, once it
	// ran out in the outage, and once it was renewed after it;
	// AuthorityExpiredSeconds and AuthorityBackSeconds are when, counted
	// from the outage's start and from the restoration.
	AuthorityBefore         map[string]*harness.CellAuthority `json:"authorityBefore"`
	AuthorityInOutage       map[string]*harness.CellAuthority `json:"authorityInOutage"`
	AuthorityAfter          map[string]*harness.CellAuthority `json:"authorityAfter"`
	AuthorityExpiredSeconds float64                           `json:"authorityExpiredSeconds"`
	AuthorityBackSeconds    float64                           `json:"authorityBackSeconds"`
}

// testCentralLoss (spec §8.2; M2 plan §5): central is down as a whole for
// at least centralOutage: its external endpoint, the cells' only way to
// central, is stopped, and its ectobase apiserver and controller manager
// are scaled to 0. For the first kubeAPIOutage its kube-apiserver is down too,
// where the evpn provider keeps its state; it is back for the restarts of pods,
// as the suite's cells are hosted there. evpn's controller, which froze, leads again
// before the ectobase API is back, and so does its replacement when its pod is
// deleted: each announces the fabric without it. Meanwhile vm-b keeps pinging vm-a on
// the other host and never misses more than maxPingGap answers in a row, vm-a
// writes its disk, and cell-a's broker and vm-a's computelet are
// restarted: the guests keep their boot ids and their units (one
// execution each), no Host goes Lost. Every cell's execution authority
// runs out (no broker can renew it), and nothing revokes it. Whether an
// activation is then refused is core's envtest (E1): central delivers
// nothing during the outage.
// The computelet's pod is deleted without waiting, so that its replacement
// starts while it terminates; whether the replacement waited for the host
// lock is recorded (cell-apiserver spec §5, §8.3).
// After the restoration, reconciliation is proven fresh by a round trip
// through the restarted broker (a probe Volume added to vm-b, staged on
// its host, removed and released), and nothing moved: the same boot ids,
// units, epochs, instance and grant UIDs, no Fence before or after,
// vm-a's write reads back. Every cell's authority comes back without an
// operator. No cell is Lost once central's Frozen window has passed: after
// it starts, the controller manager declares nothing Lost until a whole
// Lease duration plus cell-grace has passed (core
// internal/controllers/cell: a cell is Lost when its heartbeat Lease
// expires), so an earlier check would pass whatever the broker did. Last,
// vm-b's power cycle, a gated power-on, completes.
func testCentralLoss(t *testing.T) {
	rec := &centralLossRecord{
		OutageSeconds: -1, KubeAPIOutageSeconds: -1, EvpnLeadsAgainSeconds: -1, EvpnReplacedSeconds: -1, PingsSent: -1, PingsAnswered: -1, LongestGapSeconds: -1,
		ComputeletReadySeconds: -1, BrokerReadyInOutageSeconds: -1, APIBackSeconds: -1,
		BrokerReadyAfterSeconds: -1, ProbeStagedSeconds: -1, ProbeReleasedSeconds: -1,
		AuthorityExpiredSeconds: -1, AuthorityBackSeconds: -1,
		AuthorityBefore: map[string]*harness.CellAuthority{}, AuthorityInOutage: map[string]*harness.CellAuthority{},
		AuthorityAfter: map[string]*harness.CellAuthority{},
	}
	t.Cleanup(func() { record(t, "central-loss.json", rec) })

	// Everything that needs central, before the outage.
	a, b := machine(t, vmA), machine(t, vmB)
	hostA, hostB := a.Status.Host, b.Status.Host
	if hostA == hostB {
		t.Fatalf("vm-a and vm-b share %s: their pings would not cross the network", hostA)
	}
	gA, gB := guest(t, vmA), guest(t, vmB)
	bootA, bootB := bootID(t, gA), bootID(t, gB)
	unitsA, unitsB := vmUnits(t, hostA, gA.ID), vmUnits(t, hostB, gB.ID)
	oneExecution(t, vmA, gA, unitsA)
	oneExecution(t, vmB, gB, unitsB)
	ids := identities(t)
	for _, c := range []*harness.Cell{central, harness.CellA} {
		for name, epoch := range map[string]int64{vmA: a.Status.Epoch, vmB: b.Status.Epoch} {
			if key := instanceKey(c, name, epoch); ids[key] == "" {
				t.Fatalf("no live %s before the outage: %v", key, ids)
			}
		}
	}
	fences := fenceNames(t)
	if len(fences) != 0 {
		t.Fatalf("the Fences %v before the outage: no host or cell was lost yet, and nothing else is fenced", fences)
	}
	rec.CellLeaseRenewTimes = append(rec.CellLeaseRenewTimes, cellLeaseRenewTime(t))
	for _, c := range harness.Cells {
		rec.AuthorityBefore[c.Name] = waitAuthority(t, c, time.Minute)
	}

	leader := evpnLeader(t)

	run(t, gB, "ping -i 1 "+s.ipA+" >/tmp/central-loss.ping 2>&1 & echo $! >/tmp/central-loss.pid", time.Minute)
	pinging := true
	t.Cleanup(func() {
		if !pinging {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, _, err := env.Console(c, gB, "kill -INT $(cat /tmp/central-loss.pid)", time.Minute); err != nil {
			t.Logf("stopping vm-b's pings: %v", err)
		}
	})
	restored := false
	t.Cleanup(func() {
		if !restored {
			restoreCentral(t)
		}
	})
	if err := harness.StopCentralEndpoint(ctx); err != nil {
		t.Fatalf("stopping central's endpoint: %v", err)
	}
	kubectl(t, "-n", harness.SystemNamespace, "scale", centralAPI, centralControllers, "--replicas=0")
	eventually(t, 3*time.Minute, "central's ectobase API to be down", func() (bool, string, error) {
		_, err := env.Kubectl(ctx, "-n", ns, "get", harness.ResMachine, "-o", "name")
		return err != nil, fmt.Sprint(err), nil
	})
	down := time.Now()
	t.Logf("central is down: its endpoint stopped, its ectobase API and controllers scaled to 0")

	// During the outage: no central reads; the console and the cell only.
	_, err := env.Kubectl(ctx, "-n", ns, "patch", harness.ResMachine, vmB, "--type", "merge", "-p", `{"spec":{"power":"On"}}`)
	if err == nil {
		t.Fatal("central accepted a Machine edit while its ectobase API is down")
	}
	rec.PowerEditError = strings.TrimSpace(harness.Stderr(err))
	kubeAPIDown := time.Now()
	if err := harness.StopCentralKubeAPI(ctx); err != nil {
		t.Fatalf("stopping central's kube-apiserver: %v", err)
	}
	if out, err := env.Kubectl(ctx, "get", "--raw", "/livez", "--request-timeout=5s"); err == nil {
		t.Fatalf("central's kube-apiserver answers though it was stopped: %s", out)
	}
	t.Logf("central's kube-apiserver is down too")
	s.dataHash = writeData(t, gA)
	// No broker renews its cell's authority: each runs out within a Lease
	// duration, unrevoked (central declares no loss).
	for _, c := range harness.Cells {
		rec.AuthorityInOutage[c.Name] = authorityExpired(t, c, 2*time.Minute)
	}
	rec.AuthorityExpiredSeconds = time.Since(down).Seconds()
	sleepUntil(t, kubeAPIDown.Add(kubeAPIOutage), "the outage of central's kube-apiserver to last "+kubeAPIOutage.String())
	ping(t, gB, s.ipA)
	rec.KubeAPIOutageSeconds = time.Since(kubeAPIDown).Seconds()
	if err := harness.StartCentralKubeAPI(ctx, env); err != nil {
		t.Fatal(err)
	}
	leader, rec.EvpnLeadsAgainSeconds = nextEvpnLeader(t, leader, "after its freeze")
	kubectl(t, "-n", harness.ProvidersNamespace, "delete", "pod", "-l", evpnControllerPods, "--wait=false")
	_, rec.EvpnReplacedSeconds = nextEvpnLeader(t, leader, "in a new pod")

	// The computelet's readiness is mandatory: whether it adopted vm-a's
	// running VM (no second unit, the same boot id) can only be judged
	// once it runs again.
	// The pod is deleted without waiting: its Deployment replaces it at
	// once, and the replacement must wait for the host lock while its
	// predecessor terminates (cell-apiserver spec §5).
	hostAPods := computeletPods + ",ectobase.dev/computelet-host=" + hostA
	predecessor := strings.TrimSpace(kubectl(t, "-n", harness.CellA.Namespace, "get", "pod", "-l", hostAPods, "-o", "jsonpath={.items[*].metadata.name}"))
	if predecessor == "" || strings.Contains(predecessor, " ") {
		t.Fatalf("vm-a's host %s has the computelet pods %q, want one", hostA, predecessor)
	}
	start := time.Now()
	kubectl(t, "-n", harness.CellA.Namespace, "delete", "pod", predecessor, "--wait=false")
	replacement, err := waitReplacementReady(hostAPods, predecessor, 5*time.Minute)
	if err != nil {
		t.Fatalf("vm-a's computelet after its restart: %v", err)
	}
	rec.ComputeletReadySeconds = time.Since(start).Seconds()
	hostLock(t, hostA, predecessor, replacement)
	kubectl(t, "-n", harness.CellA.Namespace, "delete", "pod", "-l", brokerPods, "--wait=true")
	brokerDeleted := time.Now()
	rec.BrokerDeletedAt = brokerDeleted.UTC().Format(time.RFC3339Nano)
	if waitPodReady(brokerPods, "", max(centralOutage-time.Since(down), 30*time.Second)) == nil {
		rec.BrokerReadyInOutageSeconds = time.Since(brokerDeleted).Seconds()
	}
	sleepUntil(t, down.Add(centralOutage), "the outage to last "+centralOutage.String())
	for _, c := range harness.Cells {
		if a := authority(t, c); a.Valid(time.Now()) || a.RevokedLoss != "" {
			t.Errorf("%s's authority at the end of the outage: %s; want it run out, unrevoked", c.Name, a)
		}
	}

	sameRun := func(when string) {
		t.Helper()
		if id := bootID(t, gA); id != bootA {
			t.Errorf("vm-a's boot id went from %s to %s %s", bootA, id, when)
		}
		if id := bootID(t, gB); id != bootB {
			t.Errorf("vm-b's boot id went from %s to %s %s", bootB, id, when)
		}
		if u := vmUnits(t, hostA, gA.ID); !slices.Equal(u, unitsA) {
			t.Errorf("vm-a's units on %s went from %v to %v %s", hostA, unitsA, u, when)
		}
		if u := vmUnits(t, hostB, gB.ID); !slices.Equal(u, unitsB) {
			t.Errorf("vm-b's units on %s went from %v to %v %s", hostB, unitsB, u, when)
		}
		noUnitsElsewhere(t, vmA, gA)
		noUnitsElsewhere(t, vmB, gB)
	}
	sameRun("during the outage")
	noHostLost(t)
	out := run(t, gB, "kill -INT $(cat /tmp/central-loss.pid); sleep 1; cat /tmp/central-loss.ping", 2*time.Minute)
	pinging = false
	tx, rx, ok := harness.PingCount(out)
	if !ok {
		t.Fatalf("vm-b's pings during the outage: %q", out)
	}
	rec.PingsSent, rec.PingsAnswered, rec.LongestGapSeconds = tx, rx, harness.LongestGap(out, tx)
	if rec.LongestGapSeconds > maxPingGap {
		t.Errorf("vm-b missed %d of vm-a's answers in a row while central was down (%d of %d answered); want at most %d", rec.LongestGapSeconds, rx, tx, maxPingGap)
	}
	ping(t, gB, s.ipA)
	renewed := cellLeaseRenewTime(t)
	rec.CellLeaseRenewTimes = append(rec.CellLeaseRenewTimes, renewed)
	if at, err := time.Parse(time.RFC3339Nano, renewed); err == nil {
		rec.CellLeaseRenewedInOutage = at.After(brokerDeleted)
	} else {
		t.Logf("cell-a's heartbeat Lease's renewTime %q: %v", renewed, err)
	}
	leaseDuration := cellLeaseDuration(t)
	rec.OutageSeconds = time.Since(down).Seconds()

	// The restoration: the endpoint first, so that the brokers renew their
	// heartbeats before the controller manager's Frozen window ends.
	back := time.Now()
	if err := harness.RestartCentralEndpoint(ctx, env); err != nil {
		t.Fatalf("restarting central's endpoint: %v", err)
	}
	kubectl(t, "-n", harness.SystemNamespace, "scale", centralAPI, centralControllers, "--replicas=1")
	restored = true
	for _, d := range []string{centralAPI, centralControllers} {
		kubectl(t, "-n", harness.SystemNamespace, "rollout", "status", d, "--timeout=5m")
	}
	// The controller manager runs again from here at the latest: its
	// Frozen window starts no earlier.
	controllersUp := time.Now()
	eventually(t, 5*time.Minute, "central's ectobase API to be back", func() (bool, string, error) {
		_, err := env.Kubectl(ctx, "-n", ns, "get", harness.ResMachine, "-o", "name")
		return err == nil, fmt.Sprint(err), nil
	})
	rec.APIBackSeconds = time.Since(back).Seconds()
	if err := waitPodReady(brokerPods, "", 5*time.Minute); err != nil {
		t.Fatalf("cell-a's broker after the restoration: %v", err)
	}
	rec.BrokerReadyAfterSeconds = time.Since(back).Seconds()
	waitMachine(t, vmA, 5*time.Minute, "vm-a to be Running on "+hostA, running(hostA))
	waitMachine(t, vmB, 5*time.Minute, "vm-b to be Running on "+hostB, running(hostB))
	// Every cell's authority comes back on its own once its broker renews
	// its heartbeat after a central synchronization: no operator acts.
	for _, c := range harness.Cells {
		rec.AuthorityAfter[c.Name] = waitAuthority(t, c, 5*time.Minute)
	}
	rec.AuthorityBackSeconds = time.Since(back).Seconds()
	if got := identities(t); !maps.Equal(got, ids) {
		t.Errorf("the instances' and grants' identities changed across the outage:\nbefore %v\nafter  %v", ids, got)
	}

	// Fresh evidence: a round trip through the restarted broker.
	waitUser(t, centralProbe(t, hostB, rec, back), false)

	// After the reconciliation the probe proves.
	sameRun("across the reconciliation after the outage")
	if got := identities(t); !maps.Equal(got, ids) {
		t.Errorf("the instances' and grants' identities changed across the reconciliation:\nbefore %v\nafter  %v", ids, got)
	}
	if got := fenceNames(t); !slices.Equal(got, fences) {
		t.Errorf("the Fences went from %v to %v across the outage", fences, got)
	}
	for name, want := range map[string]int64{vmA: a.Status.Epoch, vmB: b.Status.Epoch} {
		if e := machine(t, name).Status.Epoch; e != want {
			t.Errorf("%s's epoch went from %d to %d across the outage", name, want, e)
		}
	}
	if got := readData(t, gA); got != s.dataHash {
		t.Errorf("vm-a's write during the outage hashes to %s after it, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)

	// No cell Lost, judged only once central's Frozen window has passed.
	sleepUntil(t, controllersUp.Add(leaseDuration+cellGrace+frozenMargin), "central's Frozen window to pass")
	rec.CellLeaseRenewTimes = append(rec.CellLeaseRenewTimes, cellLeaseRenewTime(t))
	for _, c := range harness.Cells {
		var cc harness.ComputeCell
		if err := env.Get(ctx, &cc, harness.ResComputeCell, c.Name); err != nil {
			t.Fatal(err)
		}
		if harness.IsTrue(cc.Status.Conditions, "Lost") {
			t.Errorf("the ComputeCell %s is Lost after the outage: %+v", c.Name, cc.Status.Conditions)
		}
		if l := cellHeartbeat(t, c); l.Metadata.Annotations[harness.CellLostMarker] != "" {
			t.Errorf("%s's heartbeat Lease carries a loss marker after the outage: %v", c.Name, l.Metadata.Annotations)
		}
		if a := authority(t, c); !a.Valid(time.Now()) {
			t.Errorf("%s's authority after central's Frozen window: %s", c.Name, a)
		}
	}
	noHostLost(t)
	if got := fenceNames(t); !slices.Equal(got, fences) {
		t.Errorf("the Fences went from %v to %v after central's Frozen window", fences, got)
	}
	sameRun("after central's Frozen window")

	// A gated operation works again: vm-b's power-on after its stop.
	powerCycle(t, vmB, hostB)
}

// restoreCentral starts central's kube-apiserver and its endpoint when they are
// stopped, scales central's ectobase API and controllers back up and waits for
// them, under a context of its own: it runs as a cleanup, also after the
// suite's context ended. It never stops the test.
func restoreCentral(t *testing.T) {
	c, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	if err := harness.StartCentralKubeAPI(c, env); err != nil {
		t.Errorf("starting central's kube-apiserver: %v", err)
	}
	if !harness.CentralEndpointRunning(c) {
		if err := harness.RestartCentralEndpoint(c, env); err != nil {
			t.Errorf("restarting central's endpoint: %v", err)
		}
	}
	if _, err := env.Kubectl(c, "-n", harness.SystemNamespace, "scale", centralAPI, centralControllers, "--replicas=1"); err != nil {
		t.Errorf("scaling central's ectobase API back up: %v", err)
		return
	}
	for _, d := range []string{centralAPI, centralControllers} {
		if _, err := env.Kubectl(c, "-n", harness.SystemNamespace, "rollout", "status", d, "--timeout=5m"); err != nil {
			t.Errorf("waiting for %s after the outage: %v", d, err)
		}
	}
}

// vmUnit is the CH provider's unit of instance id's VM (its launcher's
// <prefix><id>.service); its relay units share the prefix.
func vmUnit(id string) string { return "ectobase-vm-" + id + ".service" }

// oneExecution fails the test unless units, Machine name's instance g's
// units on its host, hold its VM unit, and no other cell-a host runs a
// unit of it.
func oneExecution(t *testing.T, name string, g harness.Guest, units []string) {
	t.Helper()
	if !slices.Contains(units, vmUnit(g.ID)) {
		t.Fatalf("%s's units on %s are %v, without its VM unit %s", name, g.Node, units, vmUnit(g.ID))
	}
	noUnitsElsewhere(t, name, g)
}

// noUnitsElsewhere fails unless no cell-a host but g's runs a unit of
// Machine name's instance g.
func noUnitsElsewhere(t *testing.T, name string, g harness.Guest) {
	t.Helper()
	for _, h := range harness.CellA.Hosts {
		if h == g.Node {
			continue
		}
		if u := vmUnits(t, h, g.ID); len(u) > 0 {
			t.Errorf("%s's instance runs units on %s too: %v", name, h, u)
		}
	}
}

// centralProbe adds an empty Volume to vm-b and removes it again: the
// central's controllers make its grant, ceph publishes it, cell-a's broker
// brings it down, vm-b's computelet stages it on host (one more mapping
// there); on removal the computelet unstages it, the broker reflects the
// dropped hold, and the grant and its cephx user go. It returns that
// grant's UID. If it stops early, a cleanup takes the Volume off vm-b and
// deletes it.
func centralProbe(t *testing.T, host string, rec *centralLossRecord, since time.Time) string {
	t.Helper()
	done := false
	t.Cleanup(func() {
		if done {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		root, err := json.Marshal(map[string]any{"spec": map[string]any{"volumes": []map[string]any{
			{"name": "root", "volumeRef": map[string]any{"name": vmB + "-root"}},
		}}})
		if err == nil {
			_, err = env.Kubectl(c, "-n", ns, "patch", harness.ResMachine, vmB, "--type", "merge", "-p", string(root))
		}
		if err != nil {
			t.Logf("taking the probe Volume off vm-b: %v", err)
		}
		if _, err := env.Kubectl(c, "-n", ns, "delete", harness.ResVolume, probeVolume, "--ignore-not-found", "--wait=false"); err != nil {
			t.Logf("deleting the probe Volume: %v", err)
		}
	})
	mapped, err := mappingsOn(host)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, dataVolumeYAML(probeVolume))
	waitVolume(t, probeVolume)
	setVolumes(t, vmB, probeVolume)
	att := readyGrant(t, probeVolume)
	waitMappingsOn(t, host, len(mapped)+1)
	waitUser(t, att, true)
	rec.ProbeStagedSeconds = time.Since(since).Seconds()
	setVolumes(t, vmB, "")
	grantGone(t, probeVolume, att, harness.CellA)
	waitMappingsOn(t, host, len(mapped))
	rec.ProbeReleasedSeconds = time.Since(since).Seconds()
	deleteVolume(t, probeVolume)
	done = true
	return att
}

// instanceKey is the identities key of Machine name's instance at epoch
// in cell c (central when nil).
func instanceKey(c *harness.Cell, name string, epoch int64) string {
	return fmt.Sprintf("%s/%s/%s.e%d", c, harness.ResMachineInstance, name, epoch)
}

// identities maps "<central|cell>/<resource>/<name>" to the UID of every live
// MachineInstance and grant in central and the cells.
func identities(t *testing.T) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for _, c := range harness.RuntimeScopes() {
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment} {
			var l harness.List[harness.Object]
			if err := env.RuntimeGet(ctx, c, &l, "-n", ns, res); err != nil {
				t.Fatal(err)
			}
			for _, o := range l.Items {
				if o.Metadata.DeletionTimestamp == "" {
					ids[c.String()+"/"+res+"/"+o.Metadata.Name] = o.Metadata.UID
				}
			}
		}
	}
	return ids
}

// fenceNames are the names of the Fences in central, sorted.
func fenceNames(t *testing.T) []string {
	t.Helper()
	var l harness.List[harness.Object]
	if err := env.Get(ctx, &l, "-n", ns, harness.ResFence); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range l.Items {
		names = append(names, o.Metadata.Name)
	}
	slices.Sort(names)
	return names
}

// cellLeaseRenewTime is cell-a's heartbeat Lease's renewTime in central (its
// kube-apiserver, which is up again by the end of the outage).
func cellLeaseRenewTime(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(kubectl(t, "-n", harness.CellNamespace, "get", "lease", cellALease, "-o", "jsonpath={.spec.renewTime}"))
}

// cellLeaseDuration is cell-a's heartbeat Lease's duration.
func cellLeaseDuration(t *testing.T) time.Duration {
	t.Helper()
	out := strings.TrimSpace(kubectl(t, "-n", harness.CellNamespace, "get", "lease", cellALease, "-o", "jsonpath={.spec.leaseDurationSeconds}"))
	secs, err := strconv.Atoi(out)
	if err != nil || secs <= 0 {
		t.Fatalf("cell-a's heartbeat Lease's duration: %q (%v)", out, err)
	}
	return time.Duration(secs) * time.Second
}

// waitPodReady waits up to timeout until a pod in cell-a's namespace that
// matches selector (and runs on node, when node is set) is Ready. It polls: right
// after a pod's deletion its replacement may not exist yet, and kubectl
// wait fails at once when nothing matches.
func waitPodReady(selector, node string, timeout time.Duration) error {
	args := []string{"-n", harness.CellA.Namespace, "wait", "pod", "-l", selector, "--for=condition=Ready", "--timeout=5s"}
	if node != "" {
		args = append(args, "--field-selector", "spec.nodeName="+node)
	}
	return harness.Wait(ctx, timeout, 3*time.Second, "a Ready pod "+selector+" "+node, func(c context.Context) (bool, error) {
		_, err := env.Kubectl(c, args...)
		return err == nil, nil
	})
}

// evpnLeader is the number of evpn's present leader (its FabricEpoch, which the
// kube-apiserver serves): each new one draws a higher one before it announces.
func evpnLeader(t *testing.T) int {
	t.Helper()
	out := kubectl(t, "-n", harness.EvpnNamespace, "get", "fabricepochs.evpn.ectobase.dev", "leader", "-o", "jsonpath={.spec.epoch}")
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("evpn's FabricEpoch: %q: %v", out, err)
	}
	return n
}

// nextEvpnLeader waits for a leader after the one numbered last, and returns its
// number and how many seconds that took. Central's ectobase API is still down then.
func nextEvpnLeader(t *testing.T, last int, what string) (int, float64) {
	t.Helper()
	start, n := time.Now(), last
	eventually(t, 2*time.Minute, "evpn's controller to lead again "+what, func() (bool, string, error) {
		n = evpnLeader(t)
		return n > last, fmt.Sprintf("leader %d", n), nil
	})
	took := time.Since(start).Seconds()
	if out, err := env.Kubectl(ctx, "-n", ns, "get", harness.ResMachine, "-o", "name"); err == nil {
		t.Fatalf("central's ectobase API answers already: %s", out)
	}
	return n, took
}

// waitReplacementReady waits up to timeout until a pod in cell-a's
// namespace that matches selector, other than predecessor, is Ready, and
// returns its name.
func waitReplacementReady(selector, predecessor string, timeout time.Duration) (string, error) {
	var name string
	err := harness.Wait(ctx, timeout, 2*time.Second, "a Ready pod "+selector+" replacing "+predecessor, func(c context.Context) (bool, error) {
		var pods harness.List[harness.Pod]
		if err := env.Get(c, &pods, "-n", harness.CellA.Namespace, "pods", "-l", selector); err != nil {
			return false, err
		}
		for _, p := range pods.Items {
			if p.Metadata.Name != predecessor && p.Metadata.DeletionTimestamp == "" && harness.IsTrue(p.Status.Conditions, "Ready") {
				name = p.Metadata.Name
				return true, nil
			}
		}
		return false, nil
	})
	return name, err
}

// hostLockRecord is artifacts/record/central-host-lock.json: whether the
// replacement computelet of host had to wait for the host lock its
// predecessor held (cell-apiserver spec §5, §8.3). Whether it waited
// depends on termination timing; pkg/computelet's host lock spec proves
// the exclusion deterministically.
type hostLockRecord struct {
	Host              string `json:"host"`
	Predecessor       string `json:"predecessor"`
	Replacement       string `json:"replacement"`
	ReplacementWaited bool   `json:"replacementWaited"`
	ReplacementTook   bool   `json:"replacementTookTheLock"`
	// PredecessorGoneSeconds is how long after the replacement was Ready
	// the predecessor pod was gone; -1 when it was gone by then.
	PredecessorGoneSeconds float64 `json:"predecessorGoneSeconds"`
	WaitLines              string  `json:"waitLines"`
}

// hostLock records whether host's replacement computelet waited for the
// host lock, and fails if it waited and never took it.
func hostLock(t *testing.T, host, predecessor, replacement string) {
	t.Helper()
	rec := &hostLockRecord{Host: host, Predecessor: predecessor, Replacement: replacement, PredecessorGoneSeconds: -1}
	t.Cleanup(func() { record(t, "central-host-lock.json", rec) })
	ready := time.Now()
	if _, err := env.Kubectl(ctx, "-n", harness.CellA.Namespace, "get", "pod", predecessor, "-o", "name"); !harness.IsNotFound(err) {
		eventually(t, 2*time.Minute, "the predecessor computelet "+predecessor+" to be gone", func() (bool, string, error) {
			_, err := env.Kubectl(ctx, "-n", harness.CellA.Namespace, "get", "pod", predecessor, "-o", "name")
			if harness.IsNotFound(err) {
				return true, "", nil
			}
			return false, "still there", err
		})
		rec.PredecessorGoneSeconds = time.Since(ready).Seconds()
	}
	var logs string
	eventually(t, 2*time.Minute, "the replacement computelet "+replacement+" to hold the host lock", func() (bool, string, error) {
		out, err := env.Kubectl(ctx, "-n", harness.CellA.Namespace, "logs", replacement, "--tail=-1")
		if err != nil {
			return false, "", err
		}
		logs = out
		rec.ReplacementWaited = strings.Contains(logs, "waiting for the host lock")
		rec.ReplacementTook = strings.Contains(logs, "took the host lock")
		// The lock is taken silently when it was free at once.
		return !rec.ReplacementWaited || rec.ReplacementTook, "waited, not yet taken", nil
	})
	var lines []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, "host lock") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	rec.WaitLines = strings.Join(lines, "\n")
}

// noHostLost fails unless cell-a has a Host for each of its workers and
// none is Lost.
func noHostLost(t *testing.T) {
	t.Helper()
	var hs harness.List[harness.Host]
	if err := env.CellGet(ctx, harness.CellA, &hs, harness.ResHost); err != nil {
		t.Fatal(err)
	}
	if want := len(harness.CellA.Hosts); len(hs.Items) != want {
		t.Errorf("cell-a has %d Hosts, want %d", len(hs.Items), want)
	}
	for _, h := range hs.Items {
		if harness.IsTrue(h.Status.Conditions, "Lost") {
			t.Errorf("the Host %s is Lost: %+v", h.Metadata.Name, h.Status.Conditions)
		}
	}
}

// sleepUntil sleeps until when, or fails when ctx ends first.
func sleepUntil(t *testing.T, when time.Time, what string) {
	t.Helper()
	select {
	case <-time.After(time.Until(when)):
	case <-ctx.Done():
		t.Fatalf("stopped waiting for %s: %v", what, context.Cause(ctx))
	}
}
