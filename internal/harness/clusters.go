// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
)

// CreateClusters creates the kind clusters from kind/<central|pool-a|
// pool-b>.yaml, each with its kubeconfig in the state directory (the
// user's ~/.kube/config is never touched), makes sure the control planes
// are untainted (kubeadm's taints: [] should already have), and records
// the kind network's IPv4 subnet and every node's address.
func CreateClusters(ctx context.Context, e *Env, _ *Nix) error {
	for _, c := range Clusters {
		cfg := filepath.Join(e.Repo, "kind", Pool(c)+".yaml")
		if _, err := Run(ctx, "kind", "create", "cluster", "--name", c, "--config", cfg, "--kubeconfig", e.Kubeconfig(c), "--wait", "3m"); err != nil {
			return err
		}
		if _, err := e.Kubectl(ctx, c, "taint", "nodes", ControlPlane(c), "node-role.kubernetes.io/control-plane:NoSchedule-"); err != nil && !taintAlreadyGone(Stderr(err)) {
			return err
		}
	}
	out, err := Run(ctx, "docker", "network", "inspect", KindNetwork, "--format", "{{range .IPAM.Config}}{{.Subnet}} {{end}}")
	if err != nil {
		return err
	}
	if e.Subnet, err = IPv4Subnet(out); err != nil {
		return err
	}
	for _, c := range Clusters {
		for _, node := range Nodes(c) {
			out, err := Run(ctx, "docker", "inspect", "--format", `{{with index .NetworkSettings.Networks "kind"}}{{.IPAddress}}{{end}}`, node)
			if err != nil {
				return err
			}
			ip := strings.TrimSpace(out)
			if net.ParseIP(ip).To4() == nil {
				return fmt.Errorf("node %s has no IPv4 address on the kind network: %q", node, ip)
			}
			e.NodeIPs[node] = ip
		}
	}
	return e.Save()
}

// IPv4Subnet is the IPv4 CIDR among space-separated subnets.
func IPv4Subnet(subnets string) (string, error) {
	for _, s := range strings.Fields(subnets) {
		if ip, _, err := net.ParseCIDR(s); err == nil && ip.To4() != nil {
			return s, nil
		}
	}
	return "", fmt.Errorf("no IPv4 subnet among %q", subnets)
}

// taintAlreadyGone reports whether kubectl taint's stderr says that the
// control-plane taint was not there to remove (kubeadm's taints: [], or
// kind's own removal on a single-node cluster), and nothing else: a node
// that is not found is an error.
func taintAlreadyGone(stderr string) bool {
	return strings.Contains(stderr, `taint "node-role.kubernetes.io/control-plane`) && strings.Contains(stderr, "not found")
}
