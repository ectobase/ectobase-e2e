// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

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
	Namespace, Name string
	// Pods selects its pods.
	Pods string
}

var (
	// EvpnAgent is provider-evpn's node agent: every host's network plugin
	// NetworkPlugin.
	EvpnAgent = HostAgent{EvpnNamespace, "evpn-node", "app.kubernetes.io/instance=evpn,app.kubernetes.io/component=node"}
	// CephAgent is provider-ceph's volumeplugin: every host's volume plugin
	// of VolumeDriver.
	CephAgent = HostAgent{SystemNamespace, pluginDaemonSet, "app.kubernetes.io/instance=ceph,app.kubernetes.io/component=volumeplugin"}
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

// scaleArgs are kubectl's arguments that scale the Deployments of a on hosts
// to n replicas.
func scaleArgs(a HostAgent, hosts []string, n int) []string {
	args := []string{"-n", a.Namespace, "scale", "deployment", "--replicas=" + strconv.Itoa(n)}
	for _, h := range hosts {
		args = append(args, a.Name+"-"+h)
	}
	return args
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
	args := scaleArgs(a, hosts, 0)
	if !perHost {
		p, err := withoutHosts(hosts)
		if err != nil {
			return err
		}
		args = []string{"-n", a.Namespace, "patch", "daemonset", a.Name, "--type=merge", "-p", string(p)}
	}
	if _, err := e.Kubectl(ctx, args...); err != nil {
		return err
	}
	for _, h := range hosts {
		if err := Wait(ctx, 2*time.Minute, time.Second, a.Name+" to leave "+h, func(ctx context.Context) (bool, error) {
			out, err := e.Kubectl(ctx, "-n", a.Namespace, "get", "pods", "-l", a.Pods, "--field-selector", "spec.nodeName="+h, "-o", "name")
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
		if _, err := e.Kubectl(ctx, scaleArgs(a, AllHosts(), 1)...); err != nil {
			return err
		}
		for _, h := range AllHosts() {
			if _, err := e.Kubectl(ctx, "-n", a.Namespace, "rollout", "status", "deployment", a.Name+"-"+h, "--timeout=3m"); err != nil {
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
