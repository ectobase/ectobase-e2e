// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// CollectLogs writes what explains a failure into dir. Every part is best
// effort: an error goes into its file, and the rest goes on.
//   - The cluster's pods, events and Certificates; ectobase's objects (YAML)
//     where they live, central and each cell (a cell's runtime objects, its
//     CellConfiguration, Leases, /readyz and /metrics); the cells' heartbeat Leases in
//     central, with their loss markers; the cells' egress
//     NetworkPolicies (a partition); every pod's log in the suite's
//     namespaces (the previous container's too): in a cell's, its
//     agent's, cell scheduler's and cell controller manager's.
//   - Per host: the VM and relay units' journal and list, the network
//     devices, iptables (the partition).
//   - Ceph's status, blocklist, users, namespaces and log; the registry's
//     and central's external endpoint's logs; the host's krbd mappings.
//
// Scrub known credential forms before saving: CI publishes these diagnostics.
func CollectLogs(ctx context.Context, e *Env, dir string) error {
	if err := secureLogDir(dir); err != nil {
		return err
	}
	save := func(name, out string, err error) {
		_ = saveLog(dir, name, out, err)
	}
	if exists(e.Kubeconfig()) && containerRunning(ctx, ControlPlane) {
		out, err := e.Kubectl(ctx, "get", "pods", "-A", "-o", "wide")
		save("pods.txt", out, err)
		out, err = e.Kubectl(ctx, "get", "events", "-A", "--sort-by=.lastTimestamp")
		save("events.txt", out, err)
		out, err = e.Kubectl(ctx, "get", "certificates", "-A", "-o", "wide")
		save("certificates.txt", out, err)
		out, err = e.Kubectl(ctx, "get", "networkpolicies", "-A", "-o", "yaml")
		save("networkpolicies.yaml", out, err)
		// The cells' heartbeat Leases, with central's loss markers and
		// readmissions on them.
		out, err = e.Kubectl(ctx, "-n", CellNamespace, "get", ResLease, "-o", "yaml")
		save("central-cell-leases.yaml", out, err)
		// The providers' Leases, with their assessment sequences.
		out, err = e.Kubectl(ctx, "-n", SystemNamespace, "get", ResLease, "-o", "yaml")
		save("central-provider-leases.yaml", out, err)
		for _, ns := range SuiteNamespaces() {
			pods, err := e.Kubectl(ctx, "-n", ns, "get", "pods", "-o", "name")
			if err != nil {
				continue
			}
			for _, p := range strings.Fields(pods) {
				name := ns + "-" + strings.TrimPrefix(p, "pod/")
				out, err := e.Kubectl(ctx, "-n", ns, "logs", p, "--all-containers", "--prefix", "--timestamps")
				save(name+".log", out, err)
				if prev, err := e.Kubectl(ctx, "-n", ns, "logs", p, "--all-containers", "--prefix", "--timestamps", "--previous"); err == nil {
					save(name+".previous.log", prev, nil)
				}
			}
		}
	}
	// A cell answers without the control plane; central's objects need it.
	for _, c := range RuntimeScopes() {
		if c == nil && (!exists(e.Kubeconfig()) || !containerRunning(ctx, ControlPlane)) {
			continue
		}
		if c != nil && !exists(e.CellAdminKubeconfig(c)) {
			continue
		}
		for _, res := range []string{ResMachine, ResComputeCell, ResMachineInstance, ResNetworkAttachment, ResVolumeAttachment,
			ResFence, ResHost, ResHostProviderStatus, ResVolume, ResVolumePool, ResNetworkPlugin, ResNetwork, ResNetworkLease, ResFabricSubject,
			ResVPC, ResSubnet, ResSecurityGroup, ResLoadBalancer, ResNetworkInterface} {
			out, err := e.RuntimeKubectl(ctx, c, "get", res, "-A", "-o", "yaml")
			if IsNotFound(err) {
				continue
			}
			save(c.String()+"-"+res+".yaml", out, err)
		}
		if c == nil {
			continue
		}
		out, err := e.CellKubectl(ctx, c, "get", ResCellConfiguration, "-o", "yaml")
		save(c.Name+"-cellconfiguration.yaml", out, err)
		out, err = e.CellKubectl(ctx, c, "get", ResLease, "-A", "-o", "yaml")
		save(c.Name+"-cell-leases.yaml", out, err)
		out, err = e.CellKubectl(ctx, c, "get", "--raw", "/readyz?verbose")
		save(c.Name+"-cell-readyz.txt", out, err)
		out, err = e.CellKubectl(ctx, c, "get", "--raw", "/metrics")
		save(c.Name+"-cell-metrics.txt", out, err)
	}
	for _, node := range AllHosts() {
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
	if containerRunning(ctx, CentralContainer) {
		out, err := Run(ctx, "sh", "-c", `docker logs --tail 500 "$0" 2>&1`, CentralContainer)
		save("central-endpoint.log", out, err)
	}
	ms, err := ListRBDMappings("/sys")
	save("host-rbd.txt", fmt.Sprintf("%+v\n", ms), err)
	return nil
}

// secureLogDir also restricts an existing directory: a caller may collect
// diagnostics twice under the same name.
func secureLogDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// saveLog replaces an existing diagnostic atomically with a private file.
// Scrub after appending the error, whose text may contain the same credentials.
func saveLog(dir, name, out string, runErr error) error {
	if runErr != nil {
		out += "\nERROR: " + runErr.Error() + "\n"
	}
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // it is gone after the rename
	if _, err := f.WriteString(withoutCredentials(out)); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// credentials are the forms in which collected output has a cephx key, a
// grant credential, or a Cloud Hypervisor one-time migration endpoint token.
var credentials = []*regexp.Regexp{
	regexp.MustCompile(`(\bkey(?:: | = |=))[A-Za-z0-9+/]{30,}={0,2}`),
	regexp.MustCompile(`("?\bcredential"?: ?)"?[A-Za-z0-9+/=]+"?`),
	regexp.MustCompile(`()\bAQ[A-Za-z0-9+/]{30,}={0,2}`),
	regexp.MustCompile(`(ch-migrate://[^/\s"',}]+/)[A-Za-z0-9_-]+`),
}

// withoutCredentials is out with "(removed)" in place of every credential.
func withoutCredentials(out string) string {
	for _, re := range credentials {
		out = re.ReplaceAllString(out, "${1}(removed)")
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return "ERROR: " + err.Error() + "\n"
}
