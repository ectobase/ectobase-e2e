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
// ceph volumepoollet's pod is Ready (its readiness probe, ERI Identity
// Probe, does an OSD operation: central that cannot reach Ceph fails Up
// here, not in the first scenario), and the volumepoollet has made its
// VolumePool. In each pool cluster: the
// runtime APIService and the Deployments are Available, every DaemonSet
// is rolled out, every host's Host is Ready (its poollet reaches all
// three providers), and central's MachinePool reports room for the class.
// Last, every pod of the suite's namespaces in all three clusters is Ready
// and none restarts for stableFor, and every Host stays Ready: the pool
// releases are not awaited, and their poollets crash-loop until the pool
// apiserver serves runtime.ectobase.dev (Task 12), so a first Ready is not
// enough.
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
	// readinessProbe is `ectobase-ceph-volumepoollet probe` (not --live).
	if _, err := e.Kubectl(ctx, c, "-n", SystemNamespace, "wait", "--for=condition=Ready", "--timeout=5m", "pod",
		"-l", "app.kubernetes.io/instance=ceph,app.kubernetes.io/component=volumepoollet"); err != nil {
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
		if _, err := e.Kubectl(ctx, pc, "wait", "--for=condition=Available", "--timeout=5m", "apiservice/v1alpha1.runtime.ectobase.dev"); err != nil {
			return err
		}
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
				if err := e.Get(ctx, pc, &h, ResHost, w); err != nil {
					return false, err
				}
				return IsTrue(h.Status.Conditions, "Ready"), nil
			}); err != nil {
				return err
			}
		}
		pool := Pool(pc)
		var room int64
		if err := Wait(ctx, 5*time.Minute, 5*time.Second, fmt.Sprintf("the MachinePool %s to offer %s", pool, MachineClass), func(ctx context.Context) (bool, error) {
			var p MachinePool
			if err := e.Get(ctx, c, &p, ResMachinePool, pool); err != nil {
				return false, err
			}
			room = p.Allocatable(MachineClass)
			return room > 0, nil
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
// or replaced pod happened for stableFor.
func (e *Env) waitStable(ctx context.Context) error {
	s := stability{need: stableFor}
	var n int
	var notReady []string
	err := Wait(ctx, 5*time.Minute, 3*time.Second, fmt.Sprintf("the pods and Hosts to stay Ready for %s", stableFor), func(ctx context.Context) (bool, error) {
		snap, nr, err := e.readiness(ctx)
		if err != nil {
			s.observe(time.Now(), nil, []string{err.Error()})
			return false, err
		}
		n, notReady = len(snap), nr
		return s.observe(time.Now(), snap, nr), nil
	})
	if err != nil {
		if len(notReady) > 0 {
			return fmt.Errorf("%w; not Ready: %s", err, strings.Join(notReady, ", "))
		}
		return fmt.Errorf("%w (pods restarted or were replaced)", err)
	}
	log.Printf("ready: %d pods and %d Hosts Ready and unchanged for %s", n, len(AllWorkers()), stableFor)
	return nil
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
			if err := e.Get(ctx, pc, &h, ResHost, w); err != nil {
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
// unchanged.
type stability struct {
	need  time.Duration
	since time.Time
	last  map[string]string
}

// observe records the state at now and reports whether it has been Ready
// and the same for need. Anything not Ready, or a change, starts over.
func (s *stability) observe(now time.Time, snap map[string]string, notReady []string) bool {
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
