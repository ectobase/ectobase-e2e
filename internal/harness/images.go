// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

// Placement is where an image is loaded.
type Placement uint8

const (
	// Infra is the infra worker: central and the cells' control planes.
	Infra Placement = iota + 1
	// Hosts are every cell's hosts.
	Hosts
	// AllNodes are every node of the cluster: the CNI.
	AllNodes
)

// Image is an image the suite loads into the kind nodes that run it
// (never into Docker).
type Image struct {
	// Attr is the flake output (a docker-archive, gzipped).
	Attr string
	// Repo is its repository's key in Env.Tags: ectobase, ceph, ch, evpn,
	// bridge, or e2e (this repository's).
	Repo string
	// Where is where it runs.
	Where Placement
}

// Images are every image the cluster runs, with where it runs it: the
// infra worker runs the Deployments and StatefulSets (the control plane
// and the hosts are tainted), the hosts their DaemonSets and the
// computelets. The hostkit is the cell egress probe's (CheckCellEgress).
var Images = []Image{
	{"image-ectobase-etcd", "ectobase", Infra},
	{"image-ectobase-apiserver", "ectobase", Infra},
	{"image-ectobase-controller-manager", "ectobase", Infra},
	{"image-ectobase-broker", "ectobase", Infra},
	{"image-ectobase-cell-scheduler", "ectobase", Infra},
	{"image-ectobase-cell-controller-manager", "ectobase", Infra},
	{"image-ectobase-credential-agent", "ectobase", Infra},
	{"image-ectobase-computelet", "ectobase", Hosts},
	{"image-ectobase-ceph-volumeprovider", "ceph", Infra},
	{"image-ectobase-ceph-volumeplugin", "ceph", Hosts},
	{"image-ectobase-ch-machineruntime", "ch", Hosts},
	{"image-ectobase-evpn-controller", "evpn", Infra},
	{"image-ectobase-evpn-rr", "evpn", Infra},
	{"image-ectobase-evpn-node", "evpn", Hosts},
	{"image-ectobase-bridge-controller", "bridge", Infra},
	{"image-ectobase-bridge-node", "bridge", Hosts},
	{"image-e2e-hostkit", "e2e", Infra},
}

// Targets are the nodes the image goes to.
func (img Image) Targets() []string {
	switch img.Where {
	case Hosts:
		return AllHosts()
	case AllNodes:
		return Nodes()
	}
	return []string{InfraNode}
}
