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

// WaitReady waits until the environment can run Machines. Central: the
// four APIServices are Available, every Deployment (each host's ceph
// volumeplugin among them) is Available and every
// DaemonSet (the hosts' evpn agents) rolled out, the
// ceph volumeprovider's pod is Ready (its readiness probe, ERI Identity
// Probe, does an OSD operation: central that cannot reach Ceph fails Up
// here, not in the first scenario), and every central provider is
// registered and Ready (waitCentralProviders). Each cell: the
// cell-apiserver answers its authenticated
// /readyz (cell-admin client), the Deployments of its namespace (each host's
// computelet and cloud-hypervisor among them) are
// Available, its DaemonSet (the bridge agent) rolled out, every host's
// Host is Ready (read through the cell; its computelet reaches the machine
// runtime), has every plugin and is reported Ready by every provider
// (WaitHostProviders), central's ComputeCell is Registered, Connected,
// HealthReported, SchedulingReady, Trusted and RecoveryControllerReady, the cell's
// three processes are elected (by distinct holders) with both progress
// Leases fresh (cellProcessesNotReady), its broker recorded its execution
// authority (CellAuthority), and central's ComputeCell reports
// room for the class. Last, every pod of the suite's namespaces is Ready
// and none restarts for stableFor, and every Host stays Ready: the cell
// releases are not awaited, and their computelets and brokers crash-loop
// until the cell-apiserver is ready, so a first Ready is not enough.
func WaitReady(ctx context.Context, e *Env, _ *Nix) error {
	for _, g := range []string{"compute", "storage", "networking", "runtime"} {
		if _, err := e.Kubectl(ctx, "wait", "--for=condition=Available", "--timeout=5m", "apiservice/v1alpha1."+g+".ectobase.dev"); err != nil {
			return err
		}
	}
	for _, ns := range []string{SystemNamespace, EvpnNamespace, ProvidersNamespace} {
		if _, err := e.Kubectl(ctx, "-n", ns, "wait", "--for=condition=Available", "--timeout=5m", "deployment", "--all"); err != nil {
			return err
		}
		if err := e.rolloutDaemonSets(ctx, ns); err != nil {
			return err
		}
	}
	// provider-ceph pkg/rbdruntime/identity.go: Ready is an OSD operation
	// (a blocklisted or unreachable cluster is not ready); the chart's
	// readinessProbe is `ectobase-ceph-volumeprovider probe` (not --live).
	if _, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "wait", "--for=condition=Ready", "--timeout=5m", "pod",
		"-l", "app.kubernetes.io/instance=ceph,app.kubernetes.io/component=volumeprovider"); err != nil {
		return err
	}
	if err := e.waitCentralProviders(ctx); err != nil {
		return err
	}
	for _, c := range Cells {
		if err := e.waitCellReady(ctx, c); err != nil {
			return err
		}
	}
	if e.LiveMigration {
		if err := e.waitLiveMigration(ctx); err != nil {
			return err
		}
	}
	if e.Delegation {
		if err := e.waitDelegation(ctx); err != nil {
			return err
		}
	}
	return e.waitStable(ctx)
}

// waitCellReady is WaitReady's part for cell c.
func (e *Env) waitCellReady(ctx context.Context, c *Cell) error {
	// The cell-apiserver is ready once its authenticated /readyz answers
	// (its revocation watch synced and keeping up, spec §3.5); the
	// computelets and the broker crash until it is.
	start := time.Now()
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, c.Name+" cell-apiserver /readyz", func(ctx context.Context) (bool, error) {
		_, err := e.CellKubectl(ctx, c, "get", "--raw", "/readyz")
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("ready: %s's cell-apiserver answers /readyz (after %s)", c.Name, time.Since(start).Round(time.Second))
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "wait", "--for=condition=Available", "--timeout=5m", "deployment", "--all"); err != nil {
		return err
	}
	if err := e.rolloutDaemonSets(ctx, c.Namespace); err != nil {
		return err
	}
	for _, h := range c.Hosts {
		if err := Wait(ctx, 10*time.Minute, 5*time.Second, "the Host "+h+" Ready", func(ctx context.Context) (bool, error) {
			var host Host
			if err := e.CellGet(ctx, c, &host, ResHost, h); err != nil {
				return false, err
			}
			// Not Ready is an error, so that a timeout says why.
			err := hostNotReady(host)
			return err == nil, err
		}); err != nil {
			return err
		}
	}
	start = time.Now()
	if err := e.WaitHostProviders(ctx, c, 5*time.Minute); err != nil {
		return err
	}
	log.Printf("ready: %s's hosts have every plugin, and every provider reports them Ready (after %s)", c.Name, time.Since(start).Round(time.Second))
	// The cell: registered by its broker, its heartbeat renewed, its
	// health reported, and schedulable; central places nothing on it
	// before.
	start = time.Now()
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, "the ComputeCell "+c.Name+" placeable", func(ctx context.Context) (bool, error) {
		var cc ComputeCell
		if err := e.Get(ctx, &cc, ResComputeCell, c.Name); err != nil {
			return false, err
		}
		err := cellNotReady(cc)
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("ready: %s is %s (after %s)", c.Name, strings.Join(cellConditions, ", "), time.Since(start).Round(time.Second))
	// The cell's three processes: each elected, by distinct holders, the
	// scheduler's and the controller manager's progress Leases held by
	// them and fresh.
	start = time.Now()
	if err := Wait(ctx, 3*time.Minute, 3*time.Second, c.Name+"'s cell processes elected and progressing", func(ctx context.Context) (bool, error) {
		var l List[Lease]
		if err := e.CellGet(ctx, c, &l, "-n", ElectionNamespace, ResLease); err != nil {
			return false, err
		}
		err := cellProcessesNotReady(l.Items, time.Now())
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("ready: %s's broker, cell scheduler and cell controller manager elected, both progress Leases fresh (after %s)", c.Name, time.Since(start).Round(time.Second))
	// The cell's execution authority: without it the cell binds and
	// starts nothing (core docs/deployment.md, "Execution authority").
	start = time.Now()
	if err := Wait(ctx, 3*time.Minute, 3*time.Second, c.Name+"'s execution authority", func(ctx context.Context) (bool, error) {
		a, err := e.CellAuthorityOf(ctx, c)
		if err != nil {
			return false, err
		}
		if !a.Valid(time.Now()) {
			return false, fmt.Errorf("%s's authority: %s", c.Name, a)
		}
		return true, nil
	}); err != nil {
		return err
	}
	log.Printf("ready: %s holds its execution authority (after %s)", c.Name, time.Since(start).Round(time.Second))
	var room int64
	if err := Wait(ctx, 5*time.Minute, 5*time.Second, fmt.Sprintf("the ComputeCell %s to offer %s", c.Name, MachineClass), func(ctx context.Context) (bool, error) {
		var cc ComputeCell
		if err := e.Get(ctx, &cc, ResComputeCell, c.Name); err != nil {
			return false, err
		}
		var err error
		room, err = cellRoom(cc, MachineClass)
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("ready: %s offers %d × %s", c.Name, room, MachineClass)
	return nil
}

// SuiteNamespaces are the namespaces of the suite's pods: central's and
// every cell's.
func SuiteNamespaces() []string {
	ns := []string{SystemNamespace, EvpnNamespace, BridgeNamespace, ProvidersNamespace}
	for _, c := range Cells {
		ns = append(ns, c.Namespace)
	}
	return ns
}

// stableFor is how long the pods and Hosts must stay Ready and unchanged.
const stableFor = 30 * time.Second

// waitStable waits until every pod in the suite's namespaces is Ready, every Host is Ready, and neither a restart nor a new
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
	log.Printf("ready: %d pods and %d Hosts Ready and unchanged for %s", n, len(AllHosts()), stableFor)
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

// cellRoom is how many Machines of class cc can still place; when it is
// none, the error lists the cell's classes as allocatable/allocated.
func cellRoom(cc ComputeCell, class string) (int64, error) {
	if n := cc.Allocatable(class); n > 0 {
		return n, nil
	}
	if len(cc.Status.Classes) == 0 {
		return 0, fmt.Errorf("the ComputeCell %s reports no classes", cc.Metadata.Name)
	}
	var cs []string
	for _, c := range cc.Status.Classes {
		cs = append(cs, fmt.Sprintf("%s %d/%d", c.Name, c.Allocatable, c.Allocated))
	}
	return 0, fmt.Errorf("the ComputeCell %s has no room for %s; classes (allocatable/allocated): %s", cc.Metadata.Name, class, strings.Join(cs, ", "))
}

// readiness reads every pod of the suite's namespaces and every Host: the
// pods' identities with their restarts, and what is not Ready.
func (e *Env) readiness(ctx context.Context) (map[string]string, []string, error) {
	snap := map[string]string{}
	var notReady []string
	for _, ns := range SuiteNamespaces() {
		var l List[Pod]
		if err := e.Get(ctx, &l, "-n", ns, "pods"); err != nil {
			return nil, nil, err
		}
		s, nr := podStates(ns, l.Items)
		maps.Copy(snap, s)
		notReady = append(notReady, nr...)
	}
	for _, c := range Cells {
		for _, h := range c.Hosts {
			var host Host
			if err := e.CellGet(ctx, c, &host, ResHost, h); err != nil {
				return nil, nil, err
			}
			if !IsTrue(host.Status.Conditions, "Ready") {
				notReady = append(notReady, "Host "+h)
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
func (e *Env) rolloutDaemonSets(ctx context.Context, ns string) error {
	out, err := e.Kubectl(ctx, "-n", ns, "get", "daemonsets", "-o", "name")
	if err != nil {
		return err
	}
	for _, ds := range strings.Fields(out) {
		if _, err := e.Kubectl(ctx, "-n", ns, "rollout", "status", ds, "--timeout=10m"); err != nil {
			return err
		}
	}
	return nil
}
