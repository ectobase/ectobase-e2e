// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// partitionRules are the chain and match of each rule that cuts a host
// off the cell-apiserver at ip:port: TCP to it, and TCP from it.
func partitionRules(ip string, port int) [][]string {
	p := strconv.Itoa(port)
	return [][]string{
		{"OUTPUT", "-d", ip, "-p", "tcp", "--dport", p},
		{"INPUT", "-s", ip, "-p", "tcp", "--sport", p},
	}
}

// PartitionHost cuts host off its cell's API and nothing else: iptables in
// the node's network namespace drops what goes to its cell-apiserver's
// endpoint (the NodePort of cell.server on the infra node) and what comes
// back from it. The infra node also runs central, the evpn reflector and
// the other cell's cell-apiserver, and the control plane the node's
// kubelet talks to: all of them stay reachable. Its computelet can neither
// heartbeat nor read; its VMs, krbd and VXLAN traffic and its BGP session go on.
// HealHost undoes it, and so does Down.
func (e *Env) PartitionHost(ctx context.Context, host string) error {
	c := CellOf(host)
	if c == nil {
		return fmt.Errorf("%q is no cell's host", host)
	}
	if err := HealHost(ctx, host); err != nil { // no rule twice
		return err
	}
	for _, r := range partitionRules(e.NodeIPs[InfraNode], c.NodePort) {
		if _, err := Run(ctx, "docker", slices.Concat([]string{"exec", host, "iptables", "-I"}, r,
			[]string{"-m", "comment", "--comment", SuiteRuleTag + "-partition", "-j", "DROP"})...); err != nil {
			return err
		}
	}
	return nil
}

// HealHost deletes the suite's iptables rules on host, PartitionHost's.
func HealHost(ctx context.Context, host string) error {
	out, err := Run(ctx, "docker", "exec", host, "iptables", "-S")
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range suiteRuleDeletes(out) {
		if _, err := Run(ctx, "docker", append([]string{"exec", host, "iptables"}, d...)...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CentralDeployments are central's ectobase API and its controllers.
var CentralDeployments = []string{"deployment/ectobase-apiserver", "deployment/ectobase-controller-manager"}

// StopCentral takes the ectobase central away: its external endpoint, the cells' only way
// to it, its ectobase apiserver and its controllers. The Kubernetes cluster under it, where
// evpn's controller keeps its state, stays up. It returns once the API is gone.
func (e *Env) StopCentral(ctx context.Context) error {
	if CentralEndpointRunning(ctx) {
		if err := StopCentralEndpoint(ctx); err != nil {
			return fmt.Errorf("stopping central's endpoint: %w", err)
		}
	}
	if err := e.scaleCentral(ctx, 0); err != nil {
		return err
	}
	return Wait(ctx, 3*time.Minute, 3*time.Second, "central's ectobase API to be down", func(ctx context.Context) (bool, error) {
		_, err := e.Kubectl(ctx, "-n", TenantNamespace, "get", ResMachine, "-o", "name")
		return err != nil && ctx.Err() == nil, nil
	})
}

// StartCentral starts central's kube-apiserver and its endpoint if they are stopped, scales
// its ectobase API and controllers back up, and waits for them.
func (e *Env) StartCentral(ctx context.Context) error {
	if err := StartCentralKubeAPI(ctx, e); err != nil {
		return fmt.Errorf("starting central's kube-apiserver: %w", err)
	}
	if !CentralEndpointRunning(ctx) {
		if err := RestartCentralEndpoint(ctx, e); err != nil {
			return fmt.Errorf("restarting central's endpoint: %w", err)
		}
	}
	if err := e.scaleCentral(ctx, 1); err != nil {
		return err
	}
	for _, d := range CentralDeployments {
		if _, err := e.Kubectl(ctx, "-n", SystemNamespace, "rollout", "status", d, "--timeout=5m"); err != nil {
			return err
		}
	}
	return Wait(ctx, 5*time.Minute, 3*time.Second, "central's ectobase API", func(ctx context.Context) (bool, error) {
		_, err := e.Kubectl(ctx, "-n", TenantNamespace, "get", ResMachine, "-o", "name")
		return err == nil, err
	})
}

func (e *Env) scaleCentral(ctx context.Context, n int) error {
	_, err := e.Kubectl(ctx, slices.Concat([]string{"-n", SystemNamespace, "scale"}, CentralDeployments, []string{"--replicas=" + strconv.Itoa(n)})...)
	return err
}

// CephCutPolicy is the NetworkPolicy that cuts the Ceph volumeprovider off
// the Ceph cluster (CutVolumeProvider).
const CephCutPolicy = "ectobase-e2e-ceph-cut"

// cephCutPolicy lets the volumeprovider's pod reach everything but the
// Ceph container at cephIP.
func cephCutPolicy(cephIP string) ([]byte, error) {
	if net.ParseIP(cephIP).To4() == nil {
		return nil, fmt.Errorf("cutting off the volumeprovider: %q is no IPv4 address", cephIP)
	}
	return json.Marshal(map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]any{"name": CephCutPolicy, "namespace": ProvidersNamespace},
		"spec": map[string]any{
			"podSelector": map[string]any{"matchLabels": map[string]any{"ectobase.dev/volume-pool": VolumePool}},
			"policyTypes": []any{"Egress"},
			"egress": []any{map[string]any{"to": []any{map[string]any{
				"ipBlock": map[string]any{"cidr": "0.0.0.0/0", "except": []any{cephIP + "/32"}},
			}}}},
		},
	})
}

// CutVolumeProvider cuts the Ceph volumeprovider off its monitors and OSDs
// and nothing else: its process, its provider Lease and the hosts' own
// Ceph clients go on. Calico admits a connection that was established
// before the policy, so its conntrack entries go too: the connection's
// next packet is judged anew. It returns once the provider's pod is not
// Ready, which its probe of Ceph decides. HealVolumeProvider undoes it.
func (e *Env) CutVolumeProvider(ctx context.Context) error {
	policy, err := cephCutPolicy(e.CephIP)
	if err != nil {
		return err
	}
	if err := e.Apply(ctx, policy); err != nil {
		return fmt.Errorf("cutting off the volumeprovider: %w", err)
	}
	return Wait(ctx, 3*time.Minute, 3*time.Second, "the volumeprovider to lose Ceph", func(ctx context.Context) (bool, error) {
		// It exits 1 when it finds no entry. The infra node has no other
		// Ceph client.
		if _, err := Run(ctx, "docker", "exec", InfraNode, "conntrack", "-D", "-p", "tcp", "--orig-dst", e.CephIP); err != nil && ExitCode(err) != 1 {
			return false, err
		}
		ready, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "get", "deploy", CephIdentity, "-o", "jsonpath={.status.readyReplicas}")
		if err != nil {
			return false, err
		}
		ready = strings.TrimSpace(ready)
		return ready == "" || ready == "0", nil
	})
}

// HealVolumeProvider gives the volumeprovider its Ceph cluster back.
func (e *Env) HealVolumeProvider(ctx context.Context) error {
	_, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "delete", "networkpolicy", CephCutPolicy, "--ignore-not-found")
	return err
}

// ScaleVolumeProvider scales the Ceph volumeprovider to n replicas and
// waits until it has them, or, with 0, until its pod is gone.
func (e *Env) ScaleVolumeProvider(ctx context.Context, n int) error {
	if _, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "scale", "deploy", CephIdentity, "--replicas="+strconv.Itoa(n)); err != nil {
		return err
	}
	if n > 0 {
		_, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "rollout", "status", "deploy", CephIdentity, "--timeout=3m")
		return err
	}
	return Wait(ctx, 2*time.Minute, time.Second, "the volumeprovider's pod to go", func(ctx context.Context) (bool, error) {
		out, err := e.Kubectl(ctx, "-n", ProvidersNamespace, "get", "pods", "-l", "ectobase.dev/volume-pool="+VolumePool, "-o", "name")
		return strings.TrimSpace(out) == "", err
	})
}

// HostAgent is a provider's agent on the hosts: the DaemonSet Name, or a
// Deployment Name-<host> for each (agentPerHost).
type HostAgent struct {
	// Namespace is where it runs; if empty, each host's in the namespace of its cell.
	Namespace, Name string
	// Pods selects its pods.
	Pods string
}

// namespace is the namespace of a's pod on host.
func (a HostAgent) namespace(host string) string {
	if a.Namespace != "" {
		return a.Namespace
	}
	return CellOf(host).Namespace
}

var (
	// EvpnAgent is provider-evpn's node agent: every host's network plugin
	// NetworkPlugin.
	EvpnAgent = HostAgent{EvpnNamespace, "evpn-node", "app.kubernetes.io/instance=evpn,app.kubernetes.io/component=node"}
	// CephAgent is provider-ceph's volumeplugin: every host's volume plugin
	// of VolumeDriver.
	CephAgent = HostAgent{"", "ceph-hosts-volumeplugin", "app.kubernetes.io/instance=ceph-hosts,app.kubernetes.io/component=volumeplugin"}
)

// withoutHosts is the merge patch that keeps a DaemonSet's pods off hosts;
// with no hosts, the one that undoes it (the charts set no affinity).
// OnDelete keeps the other hosts' pods as they are: they are not replaced
// for the template's change, and match the template again once it is undone.
func withoutHosts(hosts []string) ([]byte, error) {
	strategy, affinity := "RollingUpdate", any(nil)
	if len(hosts) > 0 {
		strategy = "OnDelete"
		affinity = map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
			"nodeSelectorTerms": []any{map[string]any{"matchExpressions": []any{
				map[string]any{"key": "kubernetes.io/hostname", "operator": "NotIn", "values": hosts},
			}}},
		}}}
	}
	return json.Marshal(map[string]any{"spec": map[string]any{
		"updateStrategy": map[string]any{"type": strategy, "rollingUpdate": nil},
		"template":       map[string]any{"spec": map[string]any{"affinity": affinity}},
	}})
}

// scaleArgs are kubectl's arguments that scale the Deployment of a on host to n
// replicas.
func scaleArgs(a HostAgent, host string, n int) []string {
	return []string{"-n", a.namespace(host), "scale", "deployment", "--replicas=" + strconv.Itoa(n), a.Name + "-" + host}
}

// RemoveAgent takes agent a's pods off hosts and returns once they are
// gone, their sockets with them. RestoreAgent undoes it.
func (e *Env) RemoveAgent(ctx context.Context, a HostAgent, hosts ...string) error {
	if len(hosts) == 0 {
		return fmt.Errorf("removing %s: from no host", a.Name)
	}
	perHost, err := e.agentPerHost(ctx, a)
	if err != nil {
		return err
	}
	if !perHost {
		p, err := withoutHosts(hosts)
		if err != nil {
			return err
		}
		if _, err := e.Kubectl(ctx, "-n", a.Namespace, "patch", "daemonset", a.Name, "--type=merge", "-p", string(p)); err != nil {
			return err
		}
	}
	for _, h := range hosts {
		if perHost {
			if _, err := e.Kubectl(ctx, scaleArgs(a, h, 0)...); err != nil {
				return err
			}
		}
		if err := Wait(ctx, 2*time.Minute, time.Second, a.Name+" to leave "+h, func(ctx context.Context) (bool, error) {
			out, err := e.Kubectl(ctx, "-n", a.namespace(h), "get", "pods", "-l", a.Pods, "--field-selector", "spec.nodeName="+h, "-o", "name")
			return strings.TrimSpace(out) == "", err
		}); err != nil {
			return err
		}
	}
	return nil
}

// RestoreAgent puts agent a back on every host.
func (e *Env) RestoreAgent(ctx context.Context, a HostAgent) error {
	perHost, err := e.agentPerHost(ctx, a)
	if err != nil {
		return err
	}
	if perHost {
		for _, h := range AllHosts() {
			if _, err := e.Kubectl(ctx, scaleArgs(a, h, 1)...); err != nil {
				return err
			}
			if _, err := e.Kubectl(ctx, "-n", a.namespace(h), "rollout", "status", "deployment", a.Name+"-"+h, "--timeout=3m"); err != nil {
				return err
			}
		}
		return nil
	}
	p, err := withoutHosts(nil)
	if err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "-n", a.Namespace, "patch", "daemonset", a.Name, "--type=merge", "-p", string(p)); err != nil {
		return err
	}
	_, err = e.Kubectl(ctx, "-n", a.Namespace, "rollout", "status", "daemonset", a.Name, "--timeout=3m")
	return err
}
