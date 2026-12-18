// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package harness makes, checks and removes the end-to-end environment:
// three kind clusters, a Ceph container and a registry on the kind
// network, ectobase's charts in the clusters, and the host kernel state
// they leave (krbd mappings, network devices).
package harness

import "strings"

const (
	// The kind clusters: central and two pool clusters.
	CentralCluster = "ectobase-central"
	PoolACluster   = "ectobase-pool-a"
	PoolBCluster   = "ectobase-pool-b"
	// ClusterPrefix starts every ectobase cluster's name: a cluster with
	// it is stale state for the preflight.
	ClusterPrefix = "ectobase-"
	// KindNetwork is the Docker network kind puts its nodes on.
	KindNetwork = "kind"
	// The containers next to the clusters, on the kind network.
	CephContainer     = "ectobase-e2e-ceph"
	RegistryContainer = "ectobase-e2e-registry"
	// RegistryAlias is the registry's name on the kind network, which
	// pods resolve through kind's DNS.
	RegistryAlias = "registry.e2e"
	// ContainerLabel labels every container the harness starts.
	ContainerLabel = "dev.ectobase.e2e"
	// The namespaces.
	SystemNamespace = "ectobase-system"
	EvpnNamespace   = "ectobase-evpn-system"
	TenantNamespace = "e2e"
	// CephPool is the RADOS pool of the suite's Volumes; no other test on
	// this host uses it. CephUser is the provider's cephx user.
	CephPool = "ectobase"
	CephUser = "ectobase"
	// VolumePool is the ceph VolumePool in central.
	VolumePool = "ceph-a"
	// CephTestImage is provider-ceph's single-node Ceph (its flake's
	// ceph-test-image, tagged with nixpkgs' ceph version).
	CephTestImage = "localhost/ectobase/ceph-test:20.2.4"
	// CellNodePort is the cell-apiserver's NodePort in a pool cluster (the
	// chart's cell.service.nodePort default).
	CellNodePort = "30443"
	// HostLabel labels the workers, and taints them (NoSchedule): they are
	// the hosts, and only the hosts' DaemonSets tolerate it.
	HostLabel = "ectobase.dev/host"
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
)

// Clusters are the suite's clusters, in creation order.
var Clusters = []string{CentralCluster, PoolACluster, PoolBCluster}

// PoolClusters are the pool clusters.
var PoolClusters = []string{PoolACluster, PoolBCluster}

// Pool is the name a cluster's files and pool go by: "pool-a" for
// ectobase-pool-a, "central" for ectobase-central.
func Pool(cluster string) string { return strings.TrimPrefix(cluster, ClusterPrefix) }

// ControlPlane is the cluster's control-plane node, which is also its
// container's name.
func ControlPlane(cluster string) string { return cluster + "-control-plane" }

// Workers are the cluster's workers, the hosts, as kind names them.
func Workers(cluster string) []string {
	switch cluster {
	case PoolACluster:
		return []string{cluster + "-worker", cluster + "-worker2"}
	case PoolBCluster:
		return []string{cluster + "-worker"}
	}
	return nil
}

// AllWorkers are every pool cluster's workers.
func AllWorkers() []string {
	var out []string
	for _, c := range PoolClusters {
		out = append(out, Workers(c)...)
	}
	return out
}

// Nodes are the cluster's nodes, the control plane first.
func Nodes(cluster string) []string {
	return append([]string{ControlPlane(cluster)}, Workers(cluster)...)
}

// ClusterOf is the cluster node belongs to, or "".
func ClusterOf(node string) string {
	for _, c := range Clusters {
		for _, n := range Nodes(c) {
			if n == node {
				return c
			}
		}
	}
	return ""
}
