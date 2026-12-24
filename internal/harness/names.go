// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package harness makes, checks and removes the end-to-end environment:
// one kind cluster that hosts central and every cell (each cell in a
// namespace of its own), a Ceph container, a registry and central's
// external endpoint on the kind network, ectobase's charts in the cluster,
// and the host kernel state they leave (krbd mappings, network devices).
package harness

import "slices"

const (
	// Cluster is the suite's kind cluster (kind/e2e.yaml).
	Cluster = "ectobase-e2e"
	// ClusterPrefix starts every ectobase cluster's name: a cluster with
	// it is stale state for the preflight.
	ClusterPrefix = "ectobase-"
	// ControlPlane is the cluster's control-plane node, which is also its
	// container's name. It keeps kubeadm's control-plane taint: it runs
	// Kubernetes only, so that the 2e exit test can stop it alone.
	ControlPlane = Cluster + "-control-plane"
	// InfraNode is the untainted worker that runs central and every cell's
	// control plane: whatever tolerates neither the control plane's taint
	// nor the hosts' lands on it. Each cell-apiserver's NodePort is reached
	// at its IP (CellServer), and the evpn controller and reflector run on
	// it (hostNetwork).
	InfraNode = Cluster + "-worker"
	// KindNetwork is the Docker network kind puts its nodes on.
	KindNetwork = "kind"
	// The containers next to the cluster, on the kind network.
	CephContainer     = "ectobase-e2e-ceph"
	RegistryContainer = "ectobase-e2e-registry"
	// CentralContainer is central's external endpoint: a TCP relay to the
	// control plane's kube-apiserver, at CentralAlias on the kind network.
	// The cells reach central only there (CentralServer); their
	// NetworkPolicy allows no other way to central (cellEgressPolicy).
	CentralContainer = "ectobase-e2e-central"
	CentralAlias     = "central.e2e"
	// CentralPort is the kube-apiserver's port, the relay's too.
	CentralPort = "6443"
	// RegistryAlias is the registry's name on the kind network, which
	// pods resolve through kind's DNS.
	RegistryAlias = "registry.e2e"
	// ContainerLabel labels every container the harness starts.
	ContainerLabel = "dev.ectobase.e2e"
	// The namespaces: central's (core, provider-ceph's release),
	// provider-evpn's, provider-bridge's, the tenant's. Each cell has its own (Cell.Namespace).
	SystemNamespace = "ectobase-system"
	EvpnNamespace   = "ectobase-evpn-system"
	BridgeNamespace = "ectobase-bridge-system"
	TenantNamespace = "e2e"
	// ProvidersNamespace holds central's provider identities: the
	// ServiceAccounts a VolumePool or NetworkPlugin registers by name and
	// UID, and the Deployments that run as them. Core's release makes it.
	// CephIdentity is the ceph volumeprovider's ServiceAccount and
	// Deployment, as its chart names them for the release ceph.
	ProvidersNamespace = "ectobase-providers"
	CephIdentity       = "ceph-volumeprovider-" + VolumePool
	// CephPool is the RADOS pool of the suite's Volumes; no other test on
	// this host uses it. CephUser is the provider's cephx user.
	CephPool = "ectobase"
	CephUser = "ectobase"
	// VolumePool is the ceph VolumePool in central.
	VolumePool = "ceph-a"
	// CephTestImage is provider-ceph's single-node Ceph (its flake's
	// ceph-test-image, tagged with nixpkgs' ceph version).
	CephTestImage = "localhost/ectobase/ceph-test:20.2.4"
	// HostLabel labels the hosts, and taints them (NoSchedule): only the
	// hosts' DaemonSets, volumeplugins and computelets tolerate it.
	HostLabel = "ectobase.dev/host"
	// CellLabel labels each host with its cell's name: a cell's
	// cloud-hypervisor release selects its own hosts by it.
	CellLabel = "ectobase.dev/cell"
	// ConsolePath is where e2e-console is installed on every host.
	ConsolePath = "/opt/e2e/bin/e2e-console"
	// MachineEndpoint is cloud-hypervisor's ERI socket on a host.
	MachineEndpoint = "unix:///run/ectobase/eri/machine.sock"
	// MachineClass is the suite's MachineClass; VolumeClass its Ceph class.
	MachineClass = "e2e-small"
	VolumeClass  = "ceph"
	// NetworkClass is the suite's NetworkAttachmentClass
	// (manifests/central.yaml); NetworkPlugin the plugin it selects,
	// provider-evpn's, which is also its Fence enforcer's name.
	// PinnedNetworkClass is the same class with live migration pinned off.
	NetworkClass       = "evpn"
	PinnedNetworkClass = "evpn-pinned"
	NetworkPlugin      = "evpn.ectobase.dev"
	// BridgeClass is the NetworkAttachmentClass of an interface on the
	// hosts' own bridge (bridge.go); BridgePlugin its plugin,
	// provider-bridge's.
	BridgeClass  = "bridge"
	BridgePlugin = "bridge.ectobase.dev"
)

// CentralServer is central's kube-apiserver URL as the cells reach it
// (cell.central.server): the external endpoint, never the in-cluster
// kubernetes.default.svc. Its name is a SAN of the kube-apiserver's
// certificate (kind/e2e.yaml).
const CentralServer = "https://" + CentralAlias + ":" + CentralPort

// Cell is one cell of the suite: its ComputeCell Name in central, the
// Namespace that holds its control plane (cell-apiserver, etcd, broker,
// cell scheduler, cell controller manager), its computelets and its cloud-hypervisor release, its Hosts (kind
// workers, labelled CellLabel=Name in kind/e2e.yaml), and the NodePort of
// its cell-apiserver (cell.service.nodePort: one per cell, the cluster's
// NodePorts are cluster-wide).
type Cell struct {
	Name, Namespace string
	Hosts           []string
	NodePort        int
}

// Cells are the suite's cells: the table every cell-scoped name derives
// from. kind/e2e.yaml lists the hosts in this order (TestKindConfig).
var Cells = []*Cell{
	{Name: "cell-a", Namespace: "ectobase-cell-a", Hosts: []string{Cluster + "-worker2", Cluster + "-worker3"}, NodePort: 30443},
	{Name: "cell-b", Namespace: "ectobase-cell-b", Hosts: []string{Cluster + "-worker4"}, NodePort: 30444},
}

// CellA is the cell the Machines start in; CellB the target of the
// cross-cell migration, then the lost cell.
var CellA, CellB = Cells[0], Cells[1]

// String is the cell's name; a nil Cell is central (RuntimeKubectl).
func (c *Cell) String() string {
	if c == nil {
		return "central"
	}
	return c.Name
}

// AllHosts are every cell's hosts.
func AllHosts() []string {
	var out []string
	for _, c := range Cells {
		out = append(out, c.Hosts...)
	}
	return out
}

// Nodes are the cluster's nodes: the control plane, the infra worker, the
// hosts.
func Nodes() []string { return append([]string{ControlPlane, InfraNode}, AllHosts()...) }

// CellOf is the cell host belongs to, or nil.
func CellOf(host string) *Cell {
	for _, c := range Cells {
		if slices.Contains(c.Hosts, host) {
			return c
		}
	}
	return nil
}

// CellNamed is the cell named name, or nil.
func CellNamed(name string) *Cell {
	for _, c := range Cells {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// RuntimeScopes are where runtime.ectobase.dev objects live: central (nil)
// and each cell (RuntimeKubectl).
func RuntimeScopes() []*Cell { return append([]*Cell{nil}, Cells...) }
