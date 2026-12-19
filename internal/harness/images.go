// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

// Placement is where an image is loaded (a set).
type Placement uint8

const (
	// CentralControlPlane is central's only node.
	CentralControlPlane Placement = 1 << iota
	// PoolControlPlanes are the pool clusters' control planes.
	PoolControlPlanes
	// Hosts are the pool clusters' workers.
	Hosts
)

// Image is a component image, which the suite loads into the kind nodes
// that run it (never into Docker).
type Image struct {
	// Attr is the flake output (a docker-archive, gzipped).
	Attr string
	// Repo is its repository's key in Env.Tags: ectobase, ceph, ch, evpn.
	Repo string
	// Where is where it runs.
	Where Placement
}

// Images are every component image, with where the charts run it: the
// control planes run the Deployments (the workers are tainted), the
// workers the hosts' DaemonSets.
var Images = []Image{
	{"image-ectobase-etcd", "ectobase", CentralControlPlane | PoolControlPlanes},
	{"image-ectobase-apiserver", "ectobase", CentralControlPlane | PoolControlPlanes},
	{"image-ectobase-controller-manager", "ectobase", CentralControlPlane},
	{"image-ectobase-broker", "ectobase", PoolControlPlanes},
	{"image-ectobase-cell-scheduler", "ectobase", PoolControlPlanes},
	{"image-ectobase-cell-controller-manager", "ectobase", PoolControlPlanes},
	{"image-ectobase-credential-agent", "ectobase", PoolControlPlanes},
	{"image-ectobase-computelet", "ectobase", Hosts},
	{"image-ectobase-ceph-volumeprovider", "ceph", CentralControlPlane},
	{"image-ectobase-ceph-volumeplugin", "ceph", Hosts},
	{"image-ectobase-ch-machineruntime", "ch", Hosts},
	{"image-ectobase-evpn-controller", "evpn", CentralControlPlane},
	{"image-ectobase-evpn-rr", "evpn", CentralControlPlane},
	{"image-ectobase-evpn-node", "evpn", Hosts},
}

// Targets are the nodes the image goes to, per cluster.
func (img Image) Targets() map[string][]string {
	t := map[string][]string{}
	if img.Where&CentralControlPlane != 0 {
		t[CentralCluster] = append(t[CentralCluster], ControlPlane(CentralCluster))
	}
	for _, c := range PoolClusters {
		if img.Where&PoolControlPlanes != 0 {
			t[c] = append(t[c], ControlPlane(c))
		}
		if img.Where&Hosts != 0 {
			t[c] = append(t[c], Workers(c)...)
		}
	}
	return t
}
