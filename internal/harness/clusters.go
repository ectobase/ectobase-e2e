// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"
)

// CreateCluster creates the kind cluster from kind/e2e.yaml, with its
// kubeconfig in the state directory (the user's ~/.kube/config is never
// touched), and records the kind network's IPv4 subnet and every node's
// address. A subnet too small for the Ceph container's fixed address
// (CephIP) fails it before the cluster is made when the kind network
// already exists, else right after kind made it.
func CreateCluster(ctx context.Context, e *Env, _ *Nix) error {
	// No kind network yet is fine: kind creates it with the cluster.
	if out, err := inspectKindNetwork(ctx); err == nil {
		if _, err := kindSubnet(out); err != nil {
			return err
		}
	}
	cfg := filepath.Join(e.Repo, "kind", "e2e.yaml")
	if _, err := Run(ctx, "kind", kindCreateArgs(cfg, e.Kubeconfig())...); err != nil {
		return err
	}
	out, err := inspectKindNetwork(ctx)
	if err != nil {
		return err
	}
	if e.Subnet, err = kindSubnet(out); err != nil {
		return err
	}
	for _, node := range Nodes() {
		ip, err := containerIP(ctx, node)
		if err != nil {
			return err
		}
		e.NodeIPs[node] = ip
	}
	if err := e.Save(); err != nil {
		return err
	}
	// kind's entrypoint remounts /sys read-only ("systemd-in-a-container
	// should have read only /sys"); the ceph volumeplugin maps through
	// /sys/bus/rbd/add_single_major (its hostPath /sys is a bind of the
	// node's). The remount is idempotent.
	for _, h := range AllHosts() {
		if _, err := Run(ctx, "docker", sysRemountArgs(h)...); err != nil {
			return err
		}
		if _, err := Run(ctx, "docker", debugfsArgs(h)...); err != nil {
			return err
		}
	}
	return nil
}

// kindCreateArgs are kind's arguments that create the cluster from cfg with
// its kubeconfig at kubeconfig. They do not wait for Ready nodes: none is
// before InstallNetwork.
func kindCreateArgs(cfg, kubeconfig string) []string {
	return []string{"create", "cluster", "--name", Cluster, "--config", cfg, "--kubeconfig", kubeconfig}
}

// containerIP is the IPv4 address of the container name on the kind
// network.
func containerIP(ctx context.Context, name string) (string, error) {
	out, err := Run(ctx, "docker", "inspect", "--format", `{{with index .NetworkSettings.Networks "kind"}}{{.IPAddress}}{{end}}`, name)
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(out)
	if net.ParseIP(ip).To4() == nil {
		return "", fmt.Errorf("%s has no IPv4 address on the kind network: %q", name, ip)
	}
	return ip, nil
}

// StartCentralEndpoint runs central's external endpoint: a hostkit
// container on the kind network, CentralAlias, that relays TCP on
// CentralPort to the control plane's kube-apiserver (busybox tcpsvd, one
// nc per connection; TLS passes through, and central.e2e is a SAN of the
// kube-apiserver's certificate). The cells reach central there and only
// there (CentralServer): unlike the control plane's own address, which
// kubernetes.default.svc translates to, the relay's address is not the
// hosting Kubernetes' (cellEgressPolicy). It waits until central answers
// through it.
func StartCentralEndpoint(ctx context.Context, e *Env, n *Nix) error {
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return err
	}
	if _, err := Run(ctx, "docker", centralEndpointArgs(ref, e.NodeIPs[ControlPlane])...); err != nil {
		return err
	}
	if e.CentralIP, err = containerIP(ctx, CentralContainer); err != nil {
		return err
	}
	if err := e.Save(); err != nil {
		return err
	}
	return Wait(ctx, time.Minute, time.Second, "central's kube-apiserver through "+CentralServer, func(ctx context.Context) (bool, error) {
		if err := checkRunning(ctx, CentralContainer); err != nil {
			return false, err
		}
		_, err := Run(ctx, "docker", "exec", InfraNode, "curl", "-fsS", "--max-time", "5",
			"--resolve", CentralAlias+":"+CentralPort+":"+e.CentralIP, "--cacert", "/etc/kubernetes/pki/ca.crt", CentralServer+"/livez")
		return err == nil, err
	})
}

// StopCentralEndpoint stops central's external endpoint (a total central
// outage, as the cells see it): every cell's connection to central ends,
// and no new one is answered. RestartCentralEndpoint brings it back.
func StopCentralEndpoint(ctx context.Context) error {
	_, err := Run(ctx, "docker", "stop", "-t", "1", CentralContainer)
	return err
}

// RestartCentralEndpoint starts the stopped central endpoint again at its
// address e.CentralIP, which the cells' egress policies allow: a stopped
// container gives its address up, and docker start alone may hand it
// another. It reattaches the container to the kind network at that
// address and alias first, then waits until central answers through it.
func RestartCentralEndpoint(ctx context.Context, e *Env) error {
	for i, args := range restartCentralEndpointArgs(e.CentralIP) {
		// The disconnect fails when an earlier attempt did it already; the
		// connect after it says what is wrong.
		if _, err := Run(ctx, "docker", args...); err != nil && i > 0 {
			return err
		}
	}
	if ip, err := containerIP(ctx, CentralContainer); err != nil {
		return err
	} else if ip != e.CentralIP {
		return fmt.Errorf("central's endpoint came back at %s, not at %s", ip, e.CentralIP)
	}
	return Wait(ctx, time.Minute, time.Second, "central's kube-apiserver through "+CentralServer, func(ctx context.Context) (bool, error) {
		_, err := Run(ctx, "docker", "exec", InfraNode, "curl", "-fsS", "--max-time", "5",
			"--resolve", CentralAlias+":"+CentralPort+":"+e.CentralIP, "--cacert", "/etc/kubernetes/pki/ca.crt", CentralServer+"/livez")
		return err == nil, err
	})
}

// stopKubeAPI stops the kube-apiserver of the node that it runs on, and first the
// kubelet, which would start it again.
const stopKubeAPI = `systemctl stop kubelet
id=$(crictl ps -q --name '^kube-apiserver$')
test -n "$id"
crictl stop -t 5 "$id"`

// StopCentralKubeAPI stops central's kube-apiserver, and with it the cluster's
// controller manager and scheduler, which end without it: the state that the
// evpn provider keeps in central is gone, and kubectl too. What runs on the other
// nodes runs on. StartCentralKubeAPI brings it back.
func StopCentralKubeAPI(ctx context.Context) error {
	_, err := Run(ctx, "docker", "exec", ControlPlane, "sh", "-ec", stopKubeAPI)
	return err
}

// StartCentralKubeAPI starts the control plane's kubelet again, which starts the
// rest, and waits until the kube-apiserver is ready. It does nothing if all runs.
func StartCentralKubeAPI(ctx context.Context, e *Env) error {
	if _, err := Run(ctx, "docker", "exec", ControlPlane, "systemctl", "start", "kubelet"); err != nil {
		return err
	}
	return Wait(ctx, 3*time.Minute, time.Second, "central's kube-apiserver to be ready again", func(ctx context.Context) (bool, error) {
		_, err := e.Kubectl(ctx, "get", "--raw", "/readyz", "--request-timeout=5s")
		return err == nil, err
	})
}

// restartCentralEndpointArgs are the docker commands that start the
// stopped central endpoint again at ip.
func restartCentralEndpointArgs(ip string) [][]string {
	return [][]string{
		{"network", "disconnect", KindNetwork, CentralContainer},
		{"network", "connect", "--ip", ip, "--alias", CentralAlias, KindNetwork, CentralContainer},
		{"start", CentralContainer},
	}
}

// centralEndpointArgs is docker run's command line for central's external
// endpoint, relaying to the control plane at cp.
func centralEndpointArgs(ref, cp string) []string {
	return []string{"run", "-d", "--name", CentralContainer, "--label", ContainerLabel + "=1",
		"--network", KindNetwork, "--network-alias", CentralAlias, ref,
		"-c", "exec busybox tcpsvd -c 200 0.0.0.0 " + CentralPort + " busybox nc " + cp + " " + CentralPort}
}

// sysRemountArgs are docker's arguments that make node's /sys read-write.
func sysRemountArgs(node string) []string {
	return []string{"exec", node, "mount", "-o", "remount,rw", "/sys"}
}

// inspectKindNetwork lists the kind network's subnets, space-separated.
func inspectKindNetwork(ctx context.Context) (string, error) {
	return Run(ctx, "docker", "network", "inspect", KindNetwork, "--format", "{{range .IPAM.Config}}{{.Subnet}} {{end}}")
}

// kindSubnet is the IPv4 subnet among the kind network's subnets, which
// must have room for the Ceph container's fixed address (CephIP).
func kindSubnet(subnets string) (string, error) {
	s, err := IPv4Subnet(subnets)
	if err != nil {
		return "", err
	}
	if _, err := CephIP(s); err != nil {
		return "", fmt.Errorf("the kind network: %w", err)
	}
	return s, nil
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

// CentralEndpointRunning reports whether central's external endpoint runs.
func CentralEndpointRunning(ctx context.Context) bool {
	return containerRunning(ctx, CentralContainer)
}
