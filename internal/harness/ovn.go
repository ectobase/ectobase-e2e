// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "context"

// OVNEnv is the opt-in for OVN: with "1", Up also installs provider-ovn, a second network
// provider beside evpn, which stays the one of the other tests. Off (unset, "" or "0"),
// nothing of it is built or installed.
//
// On, each host also runs Open vSwitch and an OVN of its own, so Up needs the kernel
// modules openvswitch and geneve. Their devices are in the network namespaces of the kind
// nodes and end with them. The modules stay loaded.
const OVNEnv = "E2E_OVN"

// ovnServer is the NodePort of OVN's API server, which its agents on the hosts call: the
// chart's default. The cell-apiservers have the ones before it (Cells).
const ovnServer = "30643"

// ovnImages are the images of provider-ovn.
var ovnImages = []Image{
	{"image-ectobase-ovn-apiserver", "ovn", Infra},
	{"image-ectobase-ovn-controller", "ovn", Infra},
	{"image-ectobase-ovn-node", "ovn", Hosts},
	{"image-ectobase-ovn-openvswitch", "ovn", Hosts},
	{"image-ectobase-ovn-ovn", "ovn", Hosts},
}

// OVNWanted reads OVNEnv.
func OVNWanted() (bool, error) { return optIn(OVNEnv) }

// ovnRelease are helm's arguments for a release of provider-ovn's chart, which has both
// its parts.
func ovnRelease(e *Env, namespace, values string) []string {
	return []string{"install", "ovn", e.chart("ovn"), "-n", namespace, "-f", e.values(values),
		"--set", "image.tag=" + e.Tags["ovn"], "--set", "server=https://" + e.NodeIPs[InfraNode] + ":" + ovnServer, "--timeout", "5m"}
}

// installOVN installs central's part of provider-ovn, if e has it: its API server with an
// etcd, and its controller, which serves every cell. All of them run in ProvidersNamespace.
func installOVN(ctx context.Context, e *Env) error {
	if !e.OVN {
		return nil
	}
	_, err := e.Helm(ctx, ovnRelease(e, SystemNamespace, "ovn-central")...)
	return err
}

// ovnCellRelease are helm's arguments for what runs on cell c's hosts: Open vSwitch, and
// OVN with its agent, a Deployment per host, as the agent has the host's certificate.
func ovnCellRelease(e *Env, c *Cell) []string {
	return append(ovnRelease(e, c.Namespace, "ovn-cell"), "--set", "node.cell="+c.Name, "--set-json", "node.hosts="+chartHosts(c.Hosts))
}
