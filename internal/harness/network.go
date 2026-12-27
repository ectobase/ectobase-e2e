// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "context"

// PodSubnet is the cluster's pod subnet: kind's podSubnet and Calico's pool
// (kind/e2e.yaml, nix/calico.nix).
const PodSubnet = "10.244.0.0/16"

// NetworkManifest is the flake output of Calico's manifest (nix/calico.nix).
const NetworkManifest = "calico-manifest"

// NetworkImages are Calico's images, which every node runs.
var NetworkImages = []Image{
	{"image-calico-node", "", AllNodes},
	{"image-calico", "", AllNodes},
	{"image-calico-cni-plugins", "", AllNodes},
}

// InstallNetwork installs the cluster's CNI, Calico (kind/e2e.yaml disables
// kindnet), and waits until every node is Ready. Calico, because the cells'
// egress policy (CellEgressPolicy) must hold from a pod's first packet:
// kindnet's kube-network-policies judges a pod only once its address is
// in its nftables set, which it fills after the pod started, and the
// connections the pod opened before that pass for their lifetime. Felix
// drops a workload's traffic until it has programmed the workload's
// policy. The manifest's CRDs are too large for a client-side apply.
func InstallNetwork(ctx context.Context, e *Env, n *Nix) error {
	if err := loadImages(ctx, n, NetworkImages, nil); err != nil {
		return err
	}
	manifest, err := n.Path(ctx, NetworkManifest)
	if err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "apply", "--server-side", "-f", manifest); err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "-n", "kube-system", "rollout", "status", "daemonset/calico-node", "--timeout=5m"); err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "wait", "node", "--all", "--for=condition=Ready", "--timeout=5m"); err != nil {
		return err
	}
	_, err = e.Kubectl(ctx, "-n", "kube-system", "rollout", "status", "deployment/calico-kube-controllers", "--timeout=5m")
	return err
}
