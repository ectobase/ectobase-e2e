// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// CellEgressPolicy is the NetworkPolicy in each cell's namespace that keeps
// the cell from depending on the Kubernetes that hosts it. Every pod of the
// namespace may reach only (its agent one thing more: CellAgentEgressPolicy):
//   - the namespace's own pods (cell-apiserver, etcd, cell agent, cell
//     scheduler, cell controller manager);
//   - the cluster DNS (the cell's components name its etcd, and central by
//     CentralAlias);
//   - central at its external endpoint (CentralContainer:CentralPort), the
//     address that the cell joined central with;
//   - its own cell-apiserver's NodePort on the infra node (cell.server, as
//     every cell client reaches it);
//   - its hosts.
//
// Everything else is denied: the hosting kube-apiserver (the control
// plane's address, which kubernetes.default.svc translates to), central's
// in-cluster Services and pods, other cells. Calico enforces it
// (InstallNetwork), from a pod's first packet on, and after Service
// translation: a ClusterIP is judged by the endpoint it translates to,
// which is why central's external endpoint is a relay of its own address
// and not the control plane's. The hostNetwork pods of the namespace (the computelets,
// cloud-hypervisor) are the hosts' and not subject to it. CheckCellEgress
// verifies it.
const CellEgressPolicy = "ectobase-e2e-cell-egress"

// CellAgentEgressPolicy is the NetworkPolicy in each cell's namespace that lets the
// cell's agent, and no other pod, reach the hosting kube-apiserver too: there it
// keeps the cell's certificate for central (CellCentralSecret). Its Role allows
// it that Secret alone. In this suite the same kube-apiserver is central's, but
// the cell agent knows central only by CentralAlias, so PartitionCell leaves this
// policy as it is.
const CellAgentEgressPolicy = "ectobase-e2e-cell-agent-egress"

// cellEgressPolicy is CellEgressPolicy for cell c, central's external
// endpoint at centralIP and the nodes at nodeIPs. A partitioned cell's
// policy leaves central out (PartitionCell).
func cellEgressPolicy(c *Cell, centralIP string, nodeIPs map[string]string, partitioned bool) ([]byte, error) {
	ip := func(addr string) (map[string]any, error) { return egressPeer(c, addr) }
	central, err := ip(centralIP)
	if err != nil {
		return nil, err
	}
	infra, err := ip(nodeIPs[InfraNode])
	if err != nil {
		return nil, err
	}
	centralPort, _ := strconv.Atoi(CentralPort)
	rules := []any{
		map[string]any{"to": []any{map[string]any{"podSelector": map[string]any{}}}},
		map[string]any{
			"to": []any{map[string]any{
				"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "kube-system"}},
				"podSelector":       map[string]any{"matchLabels": map[string]any{"k8s-app": "kube-dns"}},
			}},
			"ports": []any{map[string]any{"protocol": "UDP", "port": 53}, map[string]any{"protocol": "TCP", "port": 53}},
		},
	}
	if !partitioned {
		rules = append(rules, map[string]any{"to": []any{central}, "ports": egressTCP(centralPort)})
	}
	rules = append(rules, map[string]any{"to": []any{infra}, "ports": egressTCP(c.NodePort)})
	var hosts []any
	for _, h := range c.Hosts {
		p, err := ip(nodeIPs[h])
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, p)
	}
	rules = append(rules, map[string]any{"to": hosts})
	return egressPolicy(CellEgressPolicy, c, map[string]any{}, rules)
}

// cellAgentEgressPolicy is CellAgentEgressPolicy for cell c, the nodes at nodeIPs.
func cellAgentEgressPolicy(c *Cell, nodeIPs map[string]string) ([]byte, error) {
	hosting, err := egressPeer(c, nodeIPs[ControlPlane])
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(CentralPort)
	labels := map[string]any{}
	for l := range strings.SplitSeq(CellAgentPods, ",") {
		k, v, _ := strings.Cut(l, "=")
		labels[k] = v
	}
	return egressPolicy(CellAgentEgressPolicy, c, map[string]any{"matchLabels": labels},
		[]any{map[string]any{"to": []any{hosting}, "ports": egressTCP(port)}})
}

// egressPeer is the address addr as a NetworkPolicy's peer.
func egressPeer(c *Cell, addr string) (map[string]any, error) {
	if net.ParseIP(addr).To4() == nil {
		return nil, fmt.Errorf("the egress policy of %s: %q is no IPv4 address", c.Name, addr)
	}
	return map[string]any{"ipBlock": map[string]any{"cidr": addr + "/32"}}, nil
}

// egressTCP is the TCP port port as a NetworkPolicy's ports.
func egressTCP(port int) []any {
	return []any{map[string]any{"protocol": "TCP", "port": port}}
}

// egressPolicy is the NetworkPolicy name in cell c's namespace that allows the
// pods of selector the egress of rules.
func egressPolicy(name string, c *Cell, selector map[string]any, rules []any) ([]byte, error) {
	return json.Marshal(map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]any{"name": name, "namespace": c.Namespace},
		"spec": map[string]any{
			"podSelector": selector,
			"policyTypes": []any{"Egress"},
			"egress":      rules,
		},
	})
}

// EgressProbe is one TCP connection CheckCellEgress tries from a cell's
// namespace, and whether it must succeed.
type EgressProbe struct {
	// What names the target in reports.
	What string
	// Addr is host:port.
	Addr string
	Open bool
}

// CellEgressProbes are what cell c's namespace must and must not reach: its
// own cell-apiserver (its Service and its NodePort) and central at its
// external endpoint, but not the hosting kube-apiserver
// (kubernetes.default.svc, or the control plane's address) unless it is the
// cell's agent, nor central's
// in-cluster Service, nor another cell's cell-apiserver (its Service or
// its NodePort). A partitioned cell (PartitionCell) must not reach central
// either, its agent included.
func (e *Env) CellEgressProbes(c *Cell, partitioned, agent bool) []EgressProbe {
	probes := []EgressProbe{
		{"its own cell-apiserver's Service", "ectobase-apiserver." + c.Namespace + ".svc.cluster.local:443", true},
		{"its own cell-apiserver's NodePort", net.JoinHostPort(e.NodeIPs[InfraNode], strconv.Itoa(c.NodePort)), true},
		{"central at its external endpoint", net.JoinHostPort(CentralAlias, CentralPort), !partitioned},
		{"the hosting kube-apiserver at kubernetes.default.svc", "kubernetes.default.svc.cluster.local:443", agent},
		{"the hosting kube-apiserver at the control plane's address", net.JoinHostPort(e.NodeIPs[ControlPlane], CentralPort), agent},
		{"central's in-cluster apiserver Service", "ectobase-apiserver." + SystemNamespace + ".svc.cluster.local:443", false},
	}
	for _, o := range Cells {
		if o != c {
			probes = append(probes,
				EgressProbe{o.Name + "'s cell-apiserver Service", "ectobase-apiserver." + o.Namespace + ".svc.cluster.local:443", false},
				EgressProbe{o.Name + "'s cell-apiserver NodePort", net.JoinHostPort(e.NodeIPs[InfraNode], strconv.Itoa(o.NodePort)), false})
		}
	}
	return probes
}

// egressProbeScript is the probe pod's sh script: for each probe, a line
// "<addr> open" or "<addr> closed" (busybox nc -z, a 5 s connect timeout:
// the policy drops, it does not refuse).
func egressProbeScript(probes []EgressProbe) string {
	var b strings.Builder
	for _, p := range probes {
		host, port, _ := net.SplitHostPort(p.Addr)
		fmt.Fprintf(&b, "if busybox nc -z -w 5 %s %s; then echo '%s open'; else echo '%s closed'; fi; ", host, port, p.Addr, p.Addr)
	}
	return b.String()
}

// parseEgressProbes reads egressProbeScript's output: addr to open.
func parseEgressProbes(out string) map[string]bool {
	got := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && (f[1] == "open" || f[1] == "closed") {
			got[f[0]] = f[1] == "open"
		}
	}
	return got
}

// CheckCellEgress runs CellEgressProbes from two pods in cell c's namespace,
// under its egress policies as every cell pod is: one like any pod, one with the
// labels of the cell's agent. They have the hostkit image and no ServiceAccount
// token, and run on the infra worker like the cell's control plane. It returns an
// error listing every probe that came out other than it must. The probes run as
// soon as the pod starts, as a cell component dials at its start: a policy that
// holds only once the pod has been running a while fails it.
func (e *Env) CheckCellEgress(ctx context.Context, c *Cell, partitioned bool) error {
	return errors.Join(
		e.checkEgress(ctx, c, "a pod", "ectobase-e2e-egress-probe", "run=ectobase-e2e-egress-probe", e.CellEgressProbes(c, partitioned, false)),
		e.checkEgress(ctx, c, "the cell agent", "ectobase-e2e-egress-probe-cell-agent", CellAgentPods, e.CellEgressProbes(c, partitioned, true)))
}

// checkEgress runs probes from the pod pod with labels in cell c's namespace, which
// stands for who.
func (e *Env) checkEgress(ctx context.Context, c *Cell, who, pod, labels string, probes []EgressProbe) error {
	_, _ = e.Kubectl(ctx, "-n", c.Namespace, "delete", "pod", pod, "--ignore-not-found", "--wait=true")
	overrides := `{"spec":{"automountServiceAccountToken":false}}`
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "run", pod, "--image="+HostkitRef(e.Tags["e2e"]), "--image-pull-policy=Never", "--labels="+labels,
		"--restart=Never", "--overrides="+overrides, "--command", "--", "/opt/e2e/bin/sh", "-c", egressProbeScript(probes)); err != nil {
		return err
	}
	// Gone before anybody looks for the cell's agent by its labels.
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = e.Kubectl(dctx, "-n", c.Namespace, "delete", "pod", pod, "--ignore-not-found", "--wait=true")
	}()
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "wait", "pod/"+pod, "--for=jsonpath={.status.phase}=Succeeded", "--timeout=2m"); err != nil {
		return err
	}
	out, err := e.Kubectl(ctx, "-n", c.Namespace, "logs", pod)
	if err != nil {
		return err
	}
	got := parseEgressProbes(out)
	var wrong []string
	for _, p := range probes {
		open, ok := got[p.Addr]
		switch {
		case !ok:
			wrong = append(wrong, fmt.Sprintf("%s (%s): not probed", p.What, p.Addr))
		case open != p.Open:
			wrong = append(wrong, fmt.Sprintf("%s (%s): open %v, want %v", p.What, p.Addr, open, p.Open))
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("the egress of %s of %s: %s\nthe probe's output:\n%s", who, c.Name, strings.Join(wrong, "; "), out)
	}
	return nil
}

// CellAgentPods selects a cell's agent pods in its namespace: of a cell's
// pods only they reach central.
const CellAgentPods = "app.kubernetes.io/instance=ectobase,app.kubernetes.io/component=cell-agent"

// PartitionCell cuts cell c off central and nothing else: its egress
// policy loses central's external endpoint, so that its agent reaches
// neither central's kube-apiserver nor its ectobase API, while the cell's control plane, its hosts and its guests'
// network and storage go on. Calico keeps admitting a connection that was
// established before a policy change, so the cell agent's pod is then
// replaced: no connection opened before the partition outlives it, and the
// new cell agent runs inside the partition. HealCell undoes it; Down removes
// the cluster, the policy with it.
func (e *Env) PartitionCell(ctx context.Context, c *Cell) error {
	policy, err := cellEgressPolicy(c, e.CentralIP, e.NodeIPs, true)
	if err != nil {
		return err
	}
	if err := e.Apply(ctx, policy); err != nil {
		return fmt.Errorf("partitioning %s: %w", c.Name, err)
	}
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "delete", "pod", "-l", CellAgentPods, "--wait=true"); err != nil {
		return fmt.Errorf("replacing %s's agent: %w", c.Name, err)
	}
	return nil
}

// HealCell gives cell c its egress policy back: central's external
// endpoint is allowed again, and the cell agent's next connection gets
// through.
func (e *Env) HealCell(ctx context.Context, c *Cell) error {
	policy, err := cellEgressPolicy(c, e.CentralIP, e.NodeIPs, false)
	if err != nil {
		return err
	}
	if err := e.Apply(ctx, policy); err != nil {
		return fmt.Errorf("healing %s's partition: %w", c.Name, err)
	}
	return nil
}
