// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// Tools are the programs the harness runs (the dev shell has them all).
var Tools = []string{"docker", "kind", "kubectl", "helm", "nix", "go", "oras", "skopeo", "ectoctl"}

// MinFreeGiB is the free space the preflight wants on the filesystems of
// Docker's root and /nix/store: E2E_MIN_FREE_GIB, 32 when unset (an
// environment was seen to take 23). A value
// that is not a whole number of GiB is an error, not the default.
func MinFreeGiB() (uint64, error) {
	v := os.Getenv("E2E_MIN_FREE_GIB")
	if v == "" {
		return 32, nil
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("E2E_MIN_FREE_GIB=%q is not a whole number of GiB", v)
	}
	return n, nil
}

// Preflight checks the host and refuses stale state. It reports every
// problem at once.
func Preflight(ctx context.Context, repo string) error {
	var problems []string
	for _, tool := range Tools {
		if _, err := exec.LookPath(tool); err != nil {
			problems = append(problems, fmt.Sprintf("%s is not on PATH (run inside nix develop)", tool))
		}
	}
	for _, dev := range []string{"/dev/kvm", "/dev/net/tun"} {
		f, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%v (cloud-hypervisor's VMs need it read-write)", err))
			continue
		}
		_ = f.Close()
	}
	out, err := Run(ctx, "docker", "info", "--format", "{{.CgroupVersion}}|{{json .SecurityOptions}}|{{.DockerRootDir}}")
	if err != nil {
		problems = append(problems, fmt.Sprintf("docker info: %v", err))
	} else {
		root, ps := CheckDockerInfo(strings.TrimSpace(out))
		problems = append(problems, ps...)
		if minGiB, err := MinFreeGiB(); err != nil {
			problems = append(problems, err.Error())
		} else if root != "" {
			problems = append(problems, FreeSpace(minGiB, root, "/nix/store")...)
		}
	}
	problems = append(problems, StaleState(ctx, repo)...)
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("preflight failed:\n  - %s", strings.Join(problems, "\n  - "))
}

// CheckDockerInfo checks `docker info`'s "<cgroup version>|<security
// options as JSON>|<root dir>": rootful Docker without user-namespace
// remapping (privileged containers with the host's root: modules, krbd;
// a remapped root is not the host's) on cgroup v2
// (cloud-hypervisor's freezer). It returns the root dir.
func CheckDockerInfo(info string) (string, []string) {
	parts := strings.SplitN(info, "|", 3)
	if len(parts) != 3 {
		return "", []string{fmt.Sprintf("docker info: unexpected output %q", info)}
	}
	var problems []string
	if parts[0] != "2" {
		problems = append(problems, fmt.Sprintf("docker uses cgroup v%s; cloud-hypervisor's freezer needs cgroup v2", parts[0]))
	}
	if strings.Contains(parts[1], "rootless") {
		problems = append(problems, "docker is rootless; the suite needs privileged containers with the host's root (kernel modules, krbd)")
	}
	if strings.Contains(parts[1], "name=userns") {
		problems = append(problems, "docker remaps user namespaces (userns-remap); the suite needs privileged containers with the host's root (kernel modules, krbd)")
	}
	return parts[2], problems
}

// FreeSpace reports each filesystem of paths with less than minGiB free,
// once: a filesystem is known by its type, block size and block count,
// not by its fsid, because btrfs subvolumes (such as /var/lib/docker and
// /nix/store here) have fsids of their own but share one pool of space.
// The limitation: two distinct filesystems of the same type and exactly
// the same size count as one, and only the first path's is checked.
func FreeSpace(minGiB uint64, paths ...string) []string {
	var problems []string
	seen := map[[3]uint64]bool{}
	for _, p := range paths {
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err != nil {
			problems = append(problems, fmt.Sprintf("statfs %s: %v", p, err))
			continue
		}
		key := [3]uint64{uint64(st.Type), uint64(st.Bsize), st.Blocks}
		if seen[key] {
			continue
		}
		seen[key] = true
		free := st.Bavail * uint64(st.Bsize)
		if free < minGiB<<30 {
			problems = append(problems, fmt.Sprintf("%s: %.1f GiB free; the suite needs %d GiB (E2E_MIN_FREE_GIB)", p, float64(free)/(1<<30), minGiB))
		}
	}
	return problems
}

// StaleState lists what a previous run (or another ectobase run) left:
// the state directory, ectobase kind clusters, labelled containers, krbd
// mappings of the suite's pool, evpn-named devices in the host's network
// namespace. Each line says how to remove it.
func StaleState(ctx context.Context, repo string) []string {
	var p []string
	if exists(StateDir(repo)) {
		p = append(p, StateDir(repo)+" exists: a previous run's environment (make e2e-down)")
	}
	if out, err := Run(ctx, "kind", "get", "clusters"); err != nil {
		p = append(p, fmt.Sprintf("kind get clusters: %v", err))
	} else if cs := StaleClusters(out); len(cs) > 0 {
		p = append(p, "kind clusters exist: "+strings.Join(cs, ", ")+" (make e2e-down removes the suite's, "+Cluster+"; others: kind delete cluster --name …)")
	}
	if out, err := Run(ctx, "docker", "ps", "-a", "--filter", "label="+ContainerLabel, "--format", "{{.Names}}"); err != nil {
		p = append(p, fmt.Sprintf("docker ps: %v", err))
	} else if names := strings.Fields(out); len(names) > 0 {
		p = append(p, "containers of a previous run exist: "+strings.Join(names, ", ")+" (make e2e-down)")
	}
	if ms, err := ListRBDMappings("/sys"); err != nil {
		p = append(p, fmt.Sprintf("listing krbd mappings: %v", err))
	} else if suite := SuiteMappings(ms); len(suite) > 0 {
		ids := make([]string, len(suite))
		for i, m := range suite {
			ids[i] = "rbd" + m.ID
		}
		p = append(p, fmt.Sprintf("krbd mappings of pool %s exist: %s (make e2e-down)", CephPool, strings.Join(ids, ", ")))
	}
	if devs, err := ListDMDevices("/sys"); err != nil {
		p = append(p, fmt.Sprintf("listing device-mapper devices: %v", err))
	} else if len(devs) > 0 {
		p = append(p, fmt.Sprintf("device-mapper devices of provider-ceph exist: %+v (make e2e-down)", devs))
	}
	if links, err := HostLinks("/sys"); err != nil {
		p = append(p, fmt.Sprintf("listing network devices: %v", err))
	} else if len(links) > 0 {
		p = append(p, "network agents' devices in the host's network namespace: "+strings.Join(links, ", ")+" (hack/cleanup-host.sh)")
	}
	return p
}
