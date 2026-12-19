// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CollectLogs writes what explains a failure into dir. Every part is best
// effort: an error goes into its file, and the rest goes on.
//   - Per cluster: the pods, the events, ectobase's objects (YAML; a
//     pool's runtime objects, its CellConfiguration, Leases, /readyz and
//     /metrics from its cell) and every pod's log in ectobase-system and
//     ectobase-evpn-system (the previous container's too): in a pool, the
//     broker's, the cell scheduler's and the cell controller manager's.
//   - Per host: the VM and relay units' journal and list, the network
//     devices, iptables (the partition).
//   - Ceph's status, blocklist, users, namespaces and log; the registry's
//     log; the host's krbd mappings.
func CollectLogs(ctx context.Context, e *Env, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	save := func(name, out string, err error) {
		if err != nil {
			out += "\nERROR: " + err.Error() + "\n"
		}
		_ = os.WriteFile(filepath.Join(dir, name), []byte(out), 0o644)
	}
	for _, c := range Clusters {
		if !exists(e.Kubeconfig(c)) || !containerRunning(ctx, ControlPlane(c)) {
			continue
		}
		out, err := e.Kubectl(ctx, c, "get", "pods", "-A", "-o", "wide")
		save(c+"-pods.txt", out, err)
		out, err = e.Kubectl(ctx, c, "get", "events", "-A", "--sort-by=.lastTimestamp")
		save(c+"-events.txt", out, err)
		for _, res := range []string{ResMachine, ResMachinePool, ResComputeCell, ResMachineInstance, ResNetworkAttachment, ResVolumeAttachment,
			ResFence, ResHost, ResVolume, ResVolumePool, ResNetwork, ResNetworkLease, ResFabricSubject} {
			// A pool's runtime objects are its cell's.
			out, err := e.RuntimeKubectl(ctx, c, "get", res, "-A", "-o", "yaml")
			if IsNotFound(err) {
				continue
			}
			save(c+"-"+res+".yaml", out, err)
		}
		if IsPool(c) {
			out, err := e.CellKubectl(ctx, c, "get", ResCellConfiguration, "-o", "yaml")
			save(c+"-cellconfiguration.yaml", out, err)
			out, err = e.CellKubectl(ctx, c, "get", ResLease, "-A", "-o", "yaml")
			save(c+"-cell-leases.yaml", out, err)
			out, err = e.CellKubectl(ctx, c, "get", "--raw", "/readyz?verbose")
			save(c+"-cell-readyz.txt", out, err)
			out, err = e.CellKubectl(ctx, c, "get", "--raw", "/metrics")
			save(c+"-cell-metrics.txt", out, err)
		}
		for _, ns := range []string{SystemNamespace, EvpnNamespace} {
			pods, err := e.Kubectl(ctx, c, "-n", ns, "get", "pods", "-o", "name")
			if err != nil {
				continue
			}
			for _, p := range strings.Fields(pods) {
				name := strings.TrimPrefix(p, "pod/")
				out, err := e.Kubectl(ctx, c, "-n", ns, "logs", p, "--all-containers", "--prefix", "--timestamps")
				save(c+"-"+name+".log", out, err)
				if prev, err := e.Kubectl(ctx, c, "-n", ns, "logs", p, "--all-containers", "--prefix", "--timestamps", "--previous"); err == nil {
					save(c+"-"+name+".previous.log", prev, nil)
				}
			}
		}
	}
	for _, node := range AllWorkers() {
		if !containerRunning(ctx, node) {
			continue
		}
		out, err := Run(ctx, "docker", "exec", node, "journalctl", "--no-pager", "-o", "short-iso", "-u", "ectobase-vm-*", "-u", "ectobase-vms.slice")
		save(node+"-vm-units.log", out, err)
		out, err = Run(ctx, "docker", "exec", node, "systemctl", "list-units", "--all", "--plain", "--no-legend", "ectobase-vm*")
		save(node+"-units.txt", out, err)
		out, err = Run(ctx, "docker", "exec", node, "ip", "-d", "link", "show")
		save(node+"-links.txt", out, err)
		out, err = Run(ctx, "docker", "exec", node, "iptables", "-S")
		save(node+"-iptables.txt", out, err)
	}
	if containerRunning(ctx, CephContainer) {
		var b strings.Builder
		for _, args := range [][]string{{"-s"}, {"osd", "blocklist", "ls"}, {"auth", "ls"}} {
			out, err := Ceph(ctx, args...)
			fmt.Fprintf(&b, "$ ceph %s\n%s%s\n", strings.Join(args, " "), out, errText(err))
		}
		out, err := RBD(ctx, "namespace", "ls", CephPool)
		fmt.Fprintf(&b, "$ rbd namespace ls %s\n%s%s\n", CephPool, out, errText(err))
		save("ceph.txt", b.String(), nil)
		out, err = Run(ctx, "sh", "-c", `docker logs --tail 500 "$0" 2>&1`, CephContainer)
		save("ceph-container.log", out, err)
	}
	if containerRunning(ctx, RegistryContainer) {
		out, err := Run(ctx, "sh", "-c", `docker logs --tail 500 "$0" 2>&1`, RegistryContainer)
		save("registry.log", out, err)
	}
	ms, err := ListRBDMappings("/sys")
	save("host-rbd.txt", fmt.Sprintf("%+v\n", ms), err)
	return nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return "ERROR: " + err.Error() + "\n"
}
