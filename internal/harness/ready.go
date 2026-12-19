// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"
)

// WaitReady waits until the environment can run Machines. In central:
// the three APIServices are Available, every Deployment is Available, the
// ceph volumeprovider's pod is Ready (its readiness probe, ERI Identity
// Probe, does an OSD operation: central that cannot reach Ceph fails Up
// here, not in the first scenario), and the volumeprovider has made its
// VolumePool. In each pool cluster: the cell-apiserver answers its
// authenticated /readyz (cell-admin client), the Deployments are
// Available, every DaemonSet is rolled out, every host's Host is Ready
// (read through the cell; its computelet reaches all three providers),
// central's ComputeCell of the pool is Registered, Connected,
// HealthReported, SchedulingReady and RecoveryControllerReady, the cell's
// three processes are elected (by distinct holders) with both progress
// Leases fresh (cellProcessesNotReady), and central's MachinePool reports
// room for the class. Last, every pod of the suite's namespaces in all
// three clusters is Ready and none restarts for stableFor, and every Host stays Ready: the pool releases are not
// awaited, and their computelets and brokers crash-loop until the
// cell-apiserver is ready, so a first Ready is not enough.
func WaitReady(ctx context.Context, e *Env, _ *Nix) error {
	c := CentralCluster
	for _, g := range []string{"compute", "storage", "runtime"} {
		if _, err := e.Kubectl(ctx, c, "wait", "--for=condition=Available", "--timeout=5m", "apiservice/v1alpha1."+g+".ectobase.dev"); err != nil {
			return err
		}
	}
	for _, ns := range []string{SystemNamespace, EvpnNamespace} {
		if _, err := e.Kubectl(ctx, c, "-n", ns, "wait", "--for=condition=Available", "--timeout=5m", "deployment", "--all"); err != nil {
			return err
		}
	}
	// provider-ceph pkg/rbdruntime/identity.go: Ready is an OSD operation
	// (a blocklisted or unreachable cluster is not ready); the chart's
	// readinessProbe is `ectobase-ceph-volumeprovider probe` (not --live).
	if _, err := e.Kubectl(ctx, c, "-n", SystemNamespace, "wait", "--for=condition=Ready", "--timeout=5m", "pod",
		"-l", "app.kubernetes.io/instance=ceph,app.kubernetes.io/component=volumeprovider"); err != nil {
		return err
	}
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, "the VolumePool "+VolumePool, func(ctx context.Context) (bool, error) {
		var o Object
		err := e.Get(ctx, c, &o, ResVolumePool, VolumePool)
		return err == nil, err
	}); err != nil {
		return err
	}
	for _, pc := range PoolClusters {
		// The cell-apiserver is ready once its authenticated /readyz
		// answers (its revocation watch synced and keeping up, spec §3.5);
		// the computelets and the broker crash until it is.
		start := time.Now()
		if err := Wait(ctx, 5*time.Minute, 3*time.Second, pc+" cell-apiserver /readyz", func(c context.Context) (bool, error) {
			_, err := e.CellKubectl(c, pc, "get", "--raw", "/readyz")
			return err == nil, err
		}); err != nil {
			return err
		}
		log.Printf("ready: %s's cell-apiserver answers /readyz (after %s)", pc, time.Since(start).Round(time.Second))
		if _, err := e.Kubectl(ctx, pc, "-n", SystemNamespace, "wait", "--for=condition=Available", "--timeout=5m", "deployment", "--all"); err != nil {
			return err
		}
		for _, ns := range []string{SystemNamespace, EvpnNamespace} {
			if err := e.rolloutDaemonSets(ctx, pc, ns); err != nil {
				return err
			}
		}
		for _, w := range Workers(pc) {
			if err := Wait(ctx, 10*time.Minute, 5*time.Second, "the Host "+w+" Ready", func(ctx context.Context) (bool, error) {
				var h Host
				if err := e.CellGet(ctx, pc, &h, ResHost, w); err != nil {
					return false, err
				}
				// Not Ready is an error, so that a timeout says why.
				err := hostNotReady(h)
				return err == nil, err
			}); err != nil {
				return err
			}
		}
		// The cell: registered by its broker, its heartbeat renewed, its
		// health reported, and schedulable; central places nothing on its
		// pool before.
		cell := Cell(Pool(pc))
		start = time.Now()
		if err := Wait(ctx, 5*time.Minute, 3*time.Second, "the ComputeCell "+cell+" placeable", func(ctx context.Context) (bool, error) {
			var cc ComputeCell
			if err := e.Get(ctx, c, &cc, ResComputeCell, cell); err != nil {
				return false, err
			}
			err := cellNotReady(cc)
			return err == nil, err
		}); err != nil {
			return err
		}
		log.Printf("ready: %s is %s (after %s)", cell, strings.Join(cellConditions, ", "), time.Since(start).Round(time.Second))
		// The cell's three processes: each elected, by distinct holders, the
		// scheduler's and the controller manager's progress Leases held by
		// them and fresh.
		start = time.Now()
		if err := Wait(ctx, 3*time.Minute, 3*time.Second, pc+"'s cell processes elected and progressing", func(ctx context.Context) (bool, error) {
			var l List[Lease]
			if err := e.CellGet(ctx, pc, &l, "-n", ElectionNamespace, ResLease); err != nil {
				return false, err
			}
			err := cellProcessesNotReady(l.Items, time.Now())
			return err == nil, err
		}); err != nil {
			return err
		}
		log.Printf("ready: %s's broker, cell scheduler and cell controller manager elected, both progress Leases fresh (after %s)", pc, time.Since(start).Round(time.Second))
		pool := Pool(pc)
		var room int64
		if err := Wait(ctx, 5*time.Minute, 5*time.Second, fmt.Sprintf("the MachinePool %s to offer %s", pool, MachineClass), func(ctx context.Context) (bool, error) {
			var p MachinePool
			if err := e.Get(ctx, c, &p, ResMachinePool, pool); err != nil {
				return false, err
			}
			var err error
			room, err = poolRoom(p, MachineClass)
			return err == nil, err
		}); err != nil {
			return err
		}
		log.Printf("ready: %s offers %d × %s", pool, room, MachineClass)
	}
	return e.waitStable(ctx)
}

// stableFor is how long the pods and Hosts must stay Ready and unchanged.
const stableFor = 30 * time.Second

// waitStable waits until every pod in the suite's namespaces of every
// cluster is Ready, every Host is Ready, and neither a restart nor a new
// or replaced pod happened for stableFor. On a timeout the error names
// what was not Ready and the last change between two reads.
func (e *Env) waitStable(ctx context.Context) error {
	s := stability{need: stableFor}
	var n int
	var notReady []string
	readOK := false
	err := Wait(ctx, 5*time.Minute, 3*time.Second, fmt.Sprintf("the pods and Hosts to stay Ready for %s", stableFor), func(ctx context.Context) (bool, error) {
		snap, nr, err := e.readiness(ctx)
		if err != nil {
			readOK = false
			s.observe(time.Now(), nil, []string{err.Error()})
			return false, err
		}
		n, notReady, readOK = len(snap), nr, true
		return s.observe(time.Now(), snap, nr), nil
	})
	if err != nil {
		return stableError(err, notReady, readOK, s.change)
	}
	log.Printf("ready: %d pods and %d Hosts Ready and unchanged for %s", n, len(AllWorkers()), stableFor)
	return nil
}

// stableError adds to waitStable's timeout what was not Ready at the last
// successful read (said so when a later read failed: the wait's error
// carries that read's error) and the last change between two reads.
func stableError(err error, notReady []string, readOK bool, change []string) error {
	if len(notReady) > 0 {
		at := ""
		if !readOK {
			at = " at the last successful read"
		}
		err = fmt.Errorf("%w; not Ready%s: %s", err, at, strings.Join(notReady, ", "))
	}
	if len(change) > 0 {
		err = fmt.Errorf("%w; the last change: %s", err, strings.Join(change, ", "))
	}
	return err
}

// hostNotReady is nil when h is Ready, else an error with its Ready
// condition's reason and message.
func hostNotReady(h Host) error {
	c := ConditionOf(h.Status.Conditions, "Ready")
	switch {
	case c == nil:
		return fmt.Errorf("the Host %s has no Ready condition", h.Metadata.Name)
	case c.Status != "True":
		return fmt.Errorf("the Host %s is not Ready (%s): %s: %s", h.Metadata.Name, c.Status, c.Reason, c.Message)
	}
	return nil
}

// poolRoom is how many Machines of class p can still place; when it is
// none, the error lists the pool's classes as allocatable/allocated.
func poolRoom(p MachinePool, class string) (int64, error) {
	if n := p.Allocatable(class); n > 0 {
		return n, nil
	}
	if len(p.Status.Classes) == 0 {
		return 0, fmt.Errorf("the MachinePool %s reports no classes", p.Metadata.Name)
	}
	var cs []string
	for _, c := range p.Status.Classes {
		cs = append(cs, fmt.Sprintf("%s %d/%d", c.Name, c.Allocatable, c.Allocated))
	}
	return 0, fmt.Errorf("the MachinePool %s has no room for %s; classes (allocatable/allocated): %s", p.Metadata.Name, class, strings.Join(cs, ", "))
}

// readiness reads every pod of the suite's namespaces and every Host: the
// pods' identities with their restarts, and what is not Ready.
func (e *Env) readiness(ctx context.Context) (map[string]string, []string, error) {
	snap := map[string]string{}
	var notReady []string
	for _, c := range Clusters {
		for _, ns := range []string{SystemNamespace, EvpnNamespace} {
			var l List[Pod]
			if err := e.Get(ctx, c, &l, "-n", ns, "pods"); err != nil {
				return nil, nil, err
			}
			s, nr := podStates(c+"/"+ns, l.Items)
			maps.Copy(snap, s)
			notReady = append(notReady, nr...)
		}
	}
	for _, pc := range PoolClusters {
		for _, w := range Workers(pc) {
			var h Host
			if err := e.CellGet(ctx, pc, &h, ResHost, w); err != nil {
				return nil, nil, err
			}
			if !IsTrue(h.Status.Conditions, "Ready") {
				notReady = append(notReady, "Host "+w)
			}
		}
	}
	return snap, notReady, nil
}

// podStates maps each pod, by prefix/name, to its UID and the restarts of
// all its containers, and lists the pods that are not Ready or are being
// deleted. Pods that ran to completion are left out.
func podStates(prefix string, pods []Pod) (map[string]string, []string) {
	snap := map[string]string{}
	var notReady []string
	for _, p := range pods {
		if p.Status.Phase == "Succeeded" {
			continue
		}
		name := prefix + "/" + p.Metadata.Name
		var restarts int32
		for _, cs := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
			restarts += cs.RestartCount
		}
		snap[name] = fmt.Sprintf("%s/%d", p.Metadata.UID, restarts)
		switch {
		case p.Metadata.DeletionTimestamp != "":
			notReady = append(notReady, name+" (deleting)")
		case !IsTrue(p.Status.Conditions, "Ready"):
			notReady = append(notReady, name)
		}
	}
	slices.Sort(notReady)
	return snap, notReady
}

// stability tracks how long the observed state has been Ready and
// unchanged, and the last change between two snapshots.
type stability struct {
	need  time.Duration
	since time.Time
	last  map[string]string
	// prev is the last snapshot read, Ready or not; change is how the
	// last snapshot that differed from its predecessor differed.
	prev   map[string]string
	change []string
}

// observe records the state at now and reports whether it has been Ready
// and the same for need. Anything not Ready, or a change, starts over.
func (s *stability) observe(now time.Time, snap map[string]string, notReady []string) bool {
	if snap != nil {
		if s.prev != nil && !maps.Equal(s.prev, snap) {
			s.change = snapshotDiff(s.prev, snap)
		}
		s.prev = snap
	}
	if len(notReady) > 0 || snap == nil {
		s.since, s.last = time.Time{}, nil
		return false
	}
	if s.last == nil || !maps.Equal(s.last, snap) {
		s.since, s.last = now, snap
		return false
	}
	return now.Sub(s.since) >= s.need
}

// snapshotDiff lists, sorted, the pods added, removed or changed
// (UID/restarts) from old to cur.
func snapshotDiff(old, cur map[string]string) []string {
	var d []string
	for k, v := range cur {
		switch o, ok := old[k]; {
		case !ok:
			d = append(d, fmt.Sprintf("%s added (%s)", k, v))
		case o != v:
			d = append(d, fmt.Sprintf("%s %s -> %s", k, o, v))
		}
	}
	for k, v := range old {
		if _, ok := cur[k]; !ok {
			d = append(d, fmt.Sprintf("%s removed (was %s)", k, v))
		}
	}
	slices.Sort(d)
	return d
}

// rolloutDaemonSets waits until every DaemonSet in ns is rolled out.
func (e *Env) rolloutDaemonSets(ctx context.Context, c, ns string) error {
	out, err := e.Kubectl(ctx, c, "-n", ns, "get", "daemonsets", "-o", "name")
	if err != nil {
		return err
	}
	for _, ds := range strings.Fields(out) {
		if _, err := e.Kubectl(ctx, c, "-n", ns, "rollout", "status", ds, "--timeout=10m"); err != nil {
			return err
		}
	}
	return nil
}
