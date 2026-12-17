// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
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
	// outage is how long the region's IaaS API is down at least: longer
	// than the controller manager's pool-grace (90s).
	outage = 3 * time.Minute
	// centralAPI and centralControllers are the region's IaaS API and its
	// controllers.
	centralAPI         = "deployment/ectobase-apiserver"
	centralControllers = "deployment/ectobase-controller-manager"
	// brokerPods and poolletPods select pool-a's broker and poollet pods.
	brokerPods  = "app.kubernetes.io/instance=ectobase,app.kubernetes.io/component=broker"
	poolletPods = "app.kubernetes.io/instance=ectobase,app.kubernetes.io/component=poollet"
	// probeVolume is the Volume of the round trip after the restoration.
	probeVolume = vmB + "-probe"
)

// regionalRecord is what the scenario records (spec §8.2): observations,
// never assertions. Durations are seconds; -1 means it did not happen.
type regionalRecord struct {
	OutageSeconds              float64  `json:"outageSeconds"`
	PingsSent                  int      `json:"pingsSent"`
	PingsAnswered              int      `json:"pingsAnswered"`
	LongestGapSeconds          int      `json:"longestGapSeconds"`
	PowerEditError             string   `json:"powerEditError"`
	PoolLeaseRenewTimes        []string `json:"poolLeaseRenewTimes"`
	PoolLeaseRenewedInOutage   bool     `json:"poolLeaseRenewedInOutage"`
	PoolletReadySeconds        float64  `json:"poolletReadySeconds"`
	BrokerReadyInOutageSeconds float64  `json:"brokerReadyInOutageSeconds"`
	APIBackSeconds             float64  `json:"apiBackSeconds"`
	BrokerReadyAfterSeconds    float64  `json:"brokerReadyAfterSeconds"`
	ProbeStagedSeconds         float64  `json:"probeStagedSeconds"`
	ProbeReleasedSeconds       float64  `json:"probeReleasedSeconds"`
}

// testRegionalLoss (spec §8.2): the region's ectobase apiserver and
// controller manager are scaled to 0 for at least outage. Meanwhile vm-a
// and vm-b keep pinging each other, vm-a writes its disk, and pool-a's
// broker and vm-a's poollet are restarted: the guests keep their boot ids
// and their units (one execution each), no Host goes Lost. After the
// restoration, reconciliation is proven fresh by a round trip through the
// restarted broker (a probe Volume added to vm-b, staged on its host,
// removed and released), and nothing moved: the same epochs, instance and
// grant UIDs, no Fence beyond those before, no pool Lost, vm-a's write
// reads back.
func testRegionalLoss(t *testing.T) {
	rec := &regionalRecord{BrokerReadyInOutageSeconds: -1, BrokerReadyAfterSeconds: -1, ProbeStagedSeconds: -1, ProbeReleasedSeconds: -1}
	t.Cleanup(func() { record(t, "regional-loss.json", rec) })

	// Everything that needs central, before the outage.
	a, b := machine(t, vmA), machine(t, vmB)
	hostA, hostB := a.Status.Host, b.Status.Host
	gA, gB := guest(t, vmA), guest(t, vmB)
	bootA, bootB := bootID(t, gA), bootID(t, gB)
	unitsA, unitsB := vmUnits(t, hostA, gA.ID), vmUnits(t, hostB, gB.ID)
	if len(unitsA) == 0 || len(unitsB) == 0 {
		t.Fatalf("vm-a's units on %s: %v; vm-b's on %s: %v", hostA, unitsA, hostB, unitsB)
	}
	ids := identities(t)
	fences := fenceNames(t)
	rec.PoolLeaseRenewTimes = append(rec.PoolLeaseRenewTimes, poolLeaseRenewTime(t))

	run(t, gB, "ping -i 1 "+s.ipA+" >/tmp/regional.ping 2>&1 & echo $! >/tmp/regional.pid", time.Minute)
	restored := false
	scale := func(n int) {
		kubectl(t, central, "-n", harness.SystemNamespace, "scale", centralAPI, centralControllers, "--replicas="+strconv.Itoa(n))
	}
	t.Cleanup(func() {
		if !restored {
			scale(1)
		}
	})
	scale(0)
	eventually(t, 3*time.Minute, "the region's IaaS API to be down", func() (bool, string, error) {
		_, err := env.Kubectl(ctx, central, "-n", ns, "get", harness.ResMachine, "-o", "name")
		return err != nil, fmt.Sprint(err), nil
	})
	down := time.Now()
	t.Logf("the region's IaaS API is down")

	// During the outage: no central reads; the console and the pool only.
	_, err := env.Kubectl(ctx, central, "-n", ns, "patch", harness.ResMachine, vmB, "--type", "merge", "-p", `{"spec":{"power":"On"}}`)
	if err == nil {
		t.Fatal("central accepted a Machine edit while its IaaS API is down")
	}
	rec.PowerEditError = strings.TrimSpace(harness.Stderr(err))
	s.dataHash = writeData(t, gA)

	kubectl(t, harness.PoolACluster, "-n", harness.SystemNamespace, "delete", "pod", "-l", poolletPods, "--field-selector", "spec.nodeName="+hostA, "--wait=true")
	start := time.Now()
	if err := waitPodReady(poolletPods, hostA, 5*time.Minute); err != nil {
		t.Fatalf("vm-a's poollet after its restart: %v", err)
	}
	rec.PoolletReadySeconds = time.Since(start).Seconds()
	kubectl(t, harness.PoolACluster, "-n", harness.SystemNamespace, "delete", "pod", "-l", brokerPods, "--wait=true")
	start = time.Now()
	if waitPodReady(brokerPods, "", max(outage-time.Since(down), 30*time.Second)) == nil {
		rec.BrokerReadyInOutageSeconds = time.Since(start).Seconds()
	}
	sleepUntil(t, down.Add(outage))

	if id := bootID(t, gA); id != bootA {
		t.Errorf("vm-a's boot id went from %s to %s during the outage", bootA, id)
	}
	if id := bootID(t, gB); id != bootB {
		t.Errorf("vm-b's boot id went from %s to %s during the outage", bootB, id)
	}
	if u := vmUnits(t, hostA, gA.ID); !slices.Equal(u, unitsA) {
		t.Errorf("vm-a's units on %s went from %v to %v after the poollet's restart", hostA, unitsA, u)
	}
	if u := vmUnits(t, hostB, gB.ID); !slices.Equal(u, unitsB) {
		t.Errorf("vm-b's units on %s went from %v to %v", hostB, unitsB, u)
	}
	noHostLost(t)
	out := run(t, gB, "kill -INT $(cat /tmp/regional.pid); sleep 1; cat /tmp/regional.ping", 2*time.Minute)
	tx, rx, ok := harness.PingCount(out)
	if !ok {
		t.Fatalf("vm-b's pings during the outage: %q", out)
	}
	rec.PingsSent, rec.PingsAnswered, rec.LongestGapSeconds = tx, rx, harness.LongestGap(out, tx)
	ping(t, gB, s.ipA)
	rec.PoolLeaseRenewTimes = append(rec.PoolLeaseRenewTimes, poolLeaseRenewTime(t))
	rec.PoolLeaseRenewedInOutage = rec.PoolLeaseRenewTimes[0] != rec.PoolLeaseRenewTimes[1]
	rec.OutageSeconds = time.Since(down).Seconds()

	// The restoration.
	scale(1)
	restored = true
	back := time.Now()
	for _, d := range []string{centralAPI, centralControllers} {
		kubectl(t, central, "-n", harness.SystemNamespace, "rollout", "status", d, "--timeout=5m")
	}
	eventually(t, 5*time.Minute, "the region's IaaS API to be back", func() (bool, string, error) {
		_, err := env.Kubectl(ctx, central, "-n", ns, "get", harness.ResMachine, "-o", "name")
		return err == nil, fmt.Sprint(err), nil
	})
	rec.APIBackSeconds = time.Since(back).Seconds()
	if err := waitPodReady(brokerPods, "", 5*time.Minute); err != nil {
		t.Fatalf("pool-a's broker after the restoration: %v", err)
	}
	rec.BrokerReadyAfterSeconds = time.Since(back).Seconds()
	waitMachine(t, vmA, 5*time.Minute, "vm-a to be Running on "+hostA, running(hostA))
	waitMachine(t, vmB, 5*time.Minute, "vm-b to be Running on "+hostB, running(hostB))
	if got := identities(t); !maps.Equal(got, ids) {
		t.Errorf("the instances' and grants' identities changed across the outage:\nbefore %v\nafter  %v", ids, got)
	}

	// Fresh evidence: a round trip through the restarted broker.
	user := probe(t, hostB, rec, back)
	waitUser(t, user, false)

	if got := fenceNames(t); !slices.Equal(got, fences) {
		t.Errorf("the Fences went from %v to %v across the outage", fences, got)
	}
	for name, want := range map[string]int64{vmA: a.Status.Epoch, vmB: b.Status.Epoch} {
		if e := machine(t, name).Status.Epoch; e != want {
			t.Errorf("%s's epoch went from %d to %d across the outage", name, want, e)
		}
	}
	for _, pool := range []string{"pool-a", "pool-b"} {
		var p harness.MachinePool
		if err := env.Get(ctx, central, &p, harness.ResMachinePool, pool); err != nil {
			t.Fatal(err)
		}
		if harness.IsTrue(p.Status.Conditions, "Lost") {
			t.Errorf("the MachinePool %s is Lost after the outage: %+v", pool, p.Status.Conditions)
		}
	}
	noHostLost(t)
	if id := bootID(t, gB); id != bootB {
		t.Errorf("vm-b's boot id went from %s to %s across the probe", bootB, id)
	}
	if got := readData(t, gA); got != s.dataHash {
		t.Errorf("vm-a's write during the outage hashes to %s after it, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)
}

// probe adds an empty Volume to vm-b and removes it again: the region's
// controllers make its grant, ceph publishes it, pool-a's broker brings
// it down, vm-b's poollet stages it on host (one more mapping there); on
// removal the poollet unstages it, the broker reflects the dropped hold,
// and the grant and its cephx user go. It returns that user's name.
func probe(t *testing.T, host string, rec *regionalRecord, since time.Time) string {
	t.Helper()
	n, _, err := mappingsOn(host)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, dataVolumeYAML(probeVolume))
	waitVolume(t, probeVolume)
	setVolumes(t, vmB, probeVolume)
	att := readyGrant(t, probeVolume)
	user := "client.ecto-" + att
	waitMappingsOn(t, host, n+1)
	waitUser(t, user, true)
	rec.ProbeStagedSeconds = time.Since(since).Seconds()
	setVolumes(t, vmB, "")
	grantGone(t, probeVolume, att, harness.PoolACluster)
	waitMappingsOn(t, host, n)
	rec.ProbeReleasedSeconds = time.Since(since).Seconds()
	deleteVolume(t, probeVolume)
	return user
}

// identities maps "<cluster>/<resource>/<name>" to the UID of every live
// MachineInstance and grant in central and pool-a.
func identities(t *testing.T) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for _, c := range []string{central, harness.PoolACluster} {
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment} {
			var l harness.List[harness.Object]
			if err := env.Get(ctx, c, &l, "-n", ns, res); err != nil {
				t.Fatal(err)
			}
			for _, o := range l.Items {
				if o.Metadata.DeletionTimestamp == "" {
					ids[c+"/"+res+"/"+o.Metadata.Name] = o.Metadata.UID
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
	if err := env.Get(ctx, central, &l, "-n", ns, harness.ResFence); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range l.Items {
		names = append(names, o.Metadata.Name)
	}
	slices.Sort(names)
	return names
}

// poolLeaseRenewTime is pool-a's Lease's renewTime in central (its
// kube-apiserver, which the outage leaves up).
func poolLeaseRenewTime(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(kubectl(t, central, "-n", harness.SystemNamespace, "get", "lease", "pool-pool-a", "-o", "jsonpath={.spec.renewTime}"))
}

// waitPodReady waits up to timeout until a pod of pool-a's that matches
// selector (and runs on node, when node is set) is Ready. It polls: right
// after a pod's deletion its replacement may not exist yet, and kubectl
// wait fails at once when nothing matches.
func waitPodReady(selector, node string, timeout time.Duration) error {
	args := []string{"-n", harness.SystemNamespace, "wait", "pod", "-l", selector, "--for=condition=Ready", "--timeout=5s"}
	if node != "" {
		args = append(args, "--field-selector", "spec.nodeName="+node)
	}
	return harness.Wait(ctx, timeout, 3*time.Second, "a Ready pod "+selector+" "+node, func(c context.Context) (bool, error) {
		_, err := env.Kubectl(c, harness.PoolACluster, args...)
		return err == nil, nil
	})
}

// noHostLost fails unless every pool-a Host is not Lost.
func noHostLost(t *testing.T) {
	t.Helper()
	var hs harness.List[harness.Host]
	if err := env.Get(ctx, harness.PoolACluster, &hs, harness.ResHost); err != nil {
		t.Fatal(err)
	}
	for _, h := range hs.Items {
		if harness.IsTrue(h.Status.Conditions, "Lost") {
			t.Errorf("the Host %s is Lost: %+v", h.Metadata.Name, h.Status.Conditions)
		}
	}
}

// sleepUntil sleeps until when, or fails when ctx ends first.
func sleepUntil(t *testing.T, when time.Time) {
	t.Helper()
	select {
	case <-time.After(time.Until(when)):
	case <-ctx.Done():
		t.Fatalf("stopped waiting for the outage to last %v: %v", outage, context.Cause(ctx))
	}
}
