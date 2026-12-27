// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// machineGrace bounds Down's wait for the Machines' deletion.
const machineGrace = 5 * time.Minute

// Down removes what the suite makes: after a run, after a failed or
// interrupted Up, and without a state directory (it then removes the
// suite's cluster and containers by name and label). In order:
//  1. on every running host: the suite's iptables rules (a partition),
//     so that the host reaches its control plane again (best effort);
//  2. the Machines, gracefully, while central answers (best effort);
//  3. on every running host: the VM and relay units (systemd stops
//     cloud-hypervisor's slice), the evpn agent's devices (best
//     effort);
//  4. the krbd mappings of the suite, forced, while the hosts' network
//     namespaces still reach Ceph (best effort);
//  5. the kind cluster;
//  6. the krbd mappings of the suite, forced, again (they are the host
//     kernel's and outlive the nodes);
//  7. the labelled containers (Ceph, the registry, central's endpoint);
//  8. the Docker images this run loaded;
//  9. the temporary directories of a killed LoadImages (best effort).
//
// Each step has a time limit of its own. Down succeeds when the host is
// clean afterwards (VerifyClean), and only then removes the state
// directory.
func Down(ctx context.Context, repo string) error {
	e, _, err := LoadEnv(repo)
	if err != nil {
		log.Printf("down: %v; going on without the state", err)
		e = &Env{Dir: StateDir(repo), Repo: repo}
		e.init()
	}
	images := slices.Clone(e.LoadedImages)
	var errs []error
	for _, s := range downSteps(e, NewNix(repo)) {
		log.Printf("down: %s", s.name)
		sctx, cancel := context.WithTimeout(ctx, s.limit)
		if err := s.run(sctx); err != nil {
			log.Printf("down: %s: %v", s.name, err)
			if s.mustWork {
				errs = append(errs, fmt.Errorf("%s: %w", s.name, err))
			}
		}
		cancel()
	}
	images = append(images, e.LoadedImages...)
	vctx, cancel := context.WithTimeout(ctx, verifyLimit)
	defer cancel()
	if err := VerifyClean(vctx, images); err != nil {
		return errors.Join(append(errs, err)...)
	}
	if err := os.RemoveAll(e.Dir); err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		log.Printf("down: the host is clean")
	}
	return errors.Join(errs...)
}

// DownTimeout is the time a caller gives Down: more than the sum of its
// steps' limits and the final check's (45 min), so that no step runs out
// of the caller's time before its own limit.
const DownTimeout = 60 * time.Minute

// verifyLimit bounds Down's final check (VerifyClean).
const verifyLimit = 2 * time.Minute

// downStep is one step of Down: a step that must work makes Down fail;
// the others are best effort.
type downStep struct {
	name     string
	mustWork bool
	limit    time.Duration
	run      func(context.Context) error
}

// downSteps are Down's steps, in order (see Down).
func downSteps(e *Env, n *Nix) []downStep {
	// First the device-mapper devices over the mappings (a migration
	// target's), if a run with live migration left any.
	unmap := func(ctx context.Context) error {
		return errors.Join(RemoveSuiteDM(ctx, e, n), UnmapSuiteRBD(ctx, e, n))
	}
	return []downStep{
		{"partitions", false, 2 * time.Minute, removeSuiteRules},
		{"machines", false, machineGrace + time.Minute, func(ctx context.Context) error { return deleteMachines(ctx, e) }},
		{"hosts", false, 5 * time.Minute, cleanHosts},
		{"krbd mappings (hosts up)", false, 10 * time.Minute, unmap},
		{"cluster", true, 5 * time.Minute, func(ctx context.Context) error { return deleteCluster(ctx, e) }},
		{"krbd mappings", true, 10 * time.Minute, unmap},
		{"containers", true, 2 * time.Minute, removeContainers},
		{"images", true, 2 * time.Minute, func(ctx context.Context) error { return removeImages(ctx, e) }},
		{"temporary files", false, time.Minute, func(context.Context) error {
			return removeImageTemps(imagesTempParent, os.TempDir())
		}},
	}
}

// removeImageTemps removes the directories imagesTempPrefix* under each
// of parents: what a LoadImages killed before its deferred removal left
// (decompressed image archives, up to a few GB of tmpfs). The run lock
// keeps another run's LoadImages from using one meanwhile.
func removeImageTemps(parents ...string) error {
	var errs []error
	seen := map[string]bool{}
	for _, p := range parents {
		if seen[p] {
			continue
		}
		seen[p] = true
		dirs, err := filepath.Glob(filepath.Join(p, imagesTempPrefix+"*"))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, d := range dirs {
			if err := os.RemoveAll(d); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// SuiteRuleTag starts the comment of every iptables rule the suite adds
// (-m comment --comment ectobase-e2e-…); Down deletes them all. A tag has
// no spaces, so iptables -S prints it unquoted.
const SuiteRuleTag = "ectobase-e2e"

// suiteRuleDeletes returns, for `iptables -S` output, the arguments that
// delete each of the suite's rules (SuiteRuleTag).
func suiteRuleDeletes(out string) [][]string {
	var dels [][]string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "-A" {
			continue
		}
		for i := 1; i+1 < len(f); i++ {
			if f[i] == "--comment" && strings.HasPrefix(f[i+1], SuiteRuleTag) {
				dels = append(dels, append([]string{"-D"}, f[1:]...))
				break
			}
		}
	}
	return dels
}

// removeSuiteRules deletes the suite's iptables rules on each running
// host.
func removeSuiteRules(ctx context.Context) error {
	var errs []error
	for _, node := range AllHosts() {
		if !containerRunning(ctx, node) {
			continue
		}
		out, err := Run(ctx, "docker", "exec", node, "iptables", "-S")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, d := range suiteRuleDeletes(out) {
			if _, err := Run(ctx, "docker", append([]string{"exec", node, "iptables"}, d...)...); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// deleteMachines deletes the tenant's Machines and waits until they are
// gone: their hosts unstage their volumes and detach their interfaces.
func deleteMachines(ctx context.Context, e *Env) error {
	if !exists(e.Kubeconfig()) || !containerRunning(ctx, ControlPlane) {
		return nil
	}
	if _, err := e.Kubectl(ctx, "-n", TenantNamespace, "delete", "machines.compute.ectobase.dev", "--all", "--wait=false"); err != nil {
		if IsNotFound(err) {
			return nil
		}
		return err
	}
	return Wait(ctx, machineGrace, 5*time.Second, "the Machines' deletion", func(ctx context.Context) (bool, error) {
		out, err := e.Kubectl(ctx, "-n", TenantNamespace, "get", "machines.compute.ectobase.dev", "-o", "name")
		if IsNotFound(err) {
			return true, nil // the resource type went with its CRD
		}
		return err == nil && strings.TrimSpace(out) == "", err
	})
}

// cleanHosts stops every VM and relay unit (cloud-hypervisor's slice) and
// deletes the evpn agent's devices on each running host.
func cleanHosts(ctx context.Context) error {
	var errs []error
	for _, node := range AllHosts() {
		if !containerRunning(ctx, node) {
			continue
		}
		if _, err := Run(ctx, "docker", "exec", node, "systemctl", "stop", "ectobase-vms.slice"); err != nil && !strings.Contains(Stderr(err), "not loaded") {
			errs = append(errs, err)
		}
		out, err := Run(ctx, "docker", "exec", node, "ip", "-o", "link", "show")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, l := range ParseLinkNames(out) {
			if !IsEctobaseLink(l) {
				continue
			}
			if _, err := Run(ctx, "docker", "exec", node, "ip", "link", "del", l); err != nil && !strings.Contains(Stderr(err), "Cannot find device") {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func deleteCluster(ctx context.Context, e *Env) error {
	args := []string{"delete", "cluster", "--name", Cluster}
	if exists(e.Kubeconfig()) {
		args = append(args, "--kubeconfig", e.Kubeconfig())
	}
	_, err := Run(ctx, "kind", args...)
	return err
}

func removeContainers(ctx context.Context) error {
	out, err := Run(ctx, "docker", "ps", "-aq", "--filter", "label="+ContainerLabel)
	if err != nil {
		return err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return nil
	}
	_, err = Run(ctx, "docker", append([]string{"rm", "-f", "-v"}, ids...)...)
	return err
}

func removeImages(ctx context.Context, e *Env) error {
	var errs []error
	var left []string
	for _, ref := range e.LoadedImages {
		if _, err := Run(ctx, "docker", "image", "rm", ref); err != nil && !strings.Contains(Stderr(err), "No such image") {
			errs = append(errs, err)
			left = append(left, ref)
		}
	}
	e.LoadedImages = left
	if exists(e.Dir) {
		if err := e.Save(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// containerRunning reports whether Docker runs a container of that name.
func containerRunning(ctx context.Context, name string) bool {
	out, err := Run(ctx, "docker", "inspect", "--format", "{{.State.Running}}", name)
	return err == nil && strings.TrimSpace(out) == "true"
}

// VerifyClean checks that nothing of the suite is left: no cluster of the
// suite, no labelled container, no krbd mapping of the suite's pool, no
// device-mapper device of provider-ceph, no loop device of a host's local disks, no
// evpn-named device in the host's network namespace, none of images.
func VerifyClean(ctx context.Context, images []string) error {
	var p []string
	out, err := Run(ctx, "kind", "get", "clusters")
	if err != nil {
		p = append(p, fmt.Sprintf("kind get clusters: %v", err))
	}
	if slices.Contains(strings.Fields(out), Cluster) {
		p = append(p, "kind cluster "+Cluster)
	}
	if out, err := Run(ctx, "docker", "ps", "-a", "--filter", "label="+ContainerLabel, "--format", "{{.Names}}"); err != nil {
		p = append(p, fmt.Sprintf("docker ps: %v", err))
	} else if names := strings.Fields(out); len(names) > 0 {
		p = append(p, "containers "+strings.Join(names, ", "))
	}
	if ms, err := ListRBDMappings("/sys"); err != nil {
		p = append(p, fmt.Sprintf("krbd mappings: %v", err))
	} else {
		for _, m := range SuiteMappings(ms) {
			p = append(p, fmt.Sprintf("krbd mapping rbd%s (pool %s, image %s)", m.ID, m.Pool, m.Image))
		}
	}
	if devs, err := ListDMDevices("/sys"); err != nil {
		p = append(p, fmt.Sprintf("device-mapper devices: %v", err))
	} else if len(devs) > 0 {
		p = append(p, fmt.Sprintf("device-mapper devices of provider-ceph: %+v", devs))
	}
	if loops, err := ListLocalDiskLoops("/sys"); err != nil {
		p = append(p, fmt.Sprintf("loop devices: %v", err))
	} else if len(loops) > 0 {
		p = append(p, "loop devices of the hosts' local disks: "+strings.Join(loops, ", "))
	}
	if links, err := HostLinks("/sys"); err != nil {
		p = append(p, fmt.Sprintf("network devices: %v", err))
	} else if len(links) > 0 {
		p = append(p, "network devices "+strings.Join(links, ", "))
	}
	for _, ref := range images {
		if _, err := Run(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", ref); err == nil {
			p = append(p, "Docker image "+ref)
		}
	}
	if len(p) > 0 {
		return fmt.Errorf("the host is not clean; hack/cleanup-host.sh removes what is left:\n  - %s", strings.Join(p, "\n  - "))
	}
	return nil
}
