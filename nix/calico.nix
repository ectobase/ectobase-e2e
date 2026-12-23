# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# Calico, the cluster's CNI (kind/e2e.yaml disables kindnet): its upstream
# manifest and images, pinned. Calico because the cells' egress policy
# (harness.CellEgressPolicy) must hold from a pod's first packet: kindnet's
# kube-network-policies only judges a pod once its address is in its
# nftables set, which it fills after the pod has started, and lets the
# connections opened before that through for their lifetime. Felix drops a
# workload's traffic until it has programmed the workload's policy.
#
# The manifest is upstream's VXLAN one (no BIRD: the evpn route reflector
# listens on the infra node's port 179), changed as little as possible:
# - the pool is kind's pod subnet;
# - VXLAN on UDP 4790, not 4789 (the evpn agents' VXLAN devices use
#   4789 on the hosts); CrossSubnet, so the nodes, all on the kind
#   network, route to each other's pods unencapsulated anyway;
# - a node's address is its Kubernetes InternalIP, not that of the first
#   interface found, which may be the bridge provider's br0;
# - the images are loaded into the nodes (harness.InstallNetwork) and
#   never pulled.
{ pkgs }:
let
  version = "v3.33.1";
  nodeEnv = "            - name: IP_AUTODETECTION_METHOD\n              value: kubernetes-internal-ip\n            - name: FELIX_VXLANPORT\n              value: \"4790\"\n            - name: FELIX_HEALTHENABLED";
  pull = name: imageDigest: hash: pkgs.dockerTools.pullImage {
    imageName = "quay.io/calico/${name}";
    inherit imageDigest hash;
    finalImageName = "quay.io/calico/${name}";
    finalImageTag = version;
  };
in
{
  calico-manifest = pkgs.runCommand "calico-${version}.yaml"
    {
      src = pkgs.fetchurl {
        url = "https://raw.githubusercontent.com/projectcalico/calico/${version}/manifests/calico-vxlan.yaml";
        hash = "sha256-fvEFJ771GvuqDx4vvIvVciAN5RzYZIQXK7IgKmeNThw=";
      };
    } ''
    cp $src $out
    chmod +w $out
    substituteInPlace $out \
      --replace-fail '# - name: CALICO_IPV4POOL_CIDR' '- name: CALICO_IPV4POOL_CIDR' \
      --replace-fail '#   value: "192.168.0.0/16"' '  value: "10.244.0.0/16"' \
      --replace-fail '            - name: FELIX_HEALTHENABLED' ${pkgs.lib.escapeShellArg nodeEnv} \
      --replace-fail 'imagePullPolicy: IfNotPresent' 'imagePullPolicy: Never'
  '';

  image-calico-node = pull "node"
    "sha256:1820b229f4aa6192bd2fc73930fcebd724387e6b8ff944c45061e81529bbd337"
    "sha256-yplungKQ2sT1Oen8in0yaDRftfzbhCxsqkXSw0kSrVM=";
  image-calico = pull "calico"
    "sha256:fc7c26a079896ada2bea3b0bd7732430e0b095a9af726ed2150fe0894d748d4b"
    "sha256-6oj9rkpUpd9i8GNeOdohiOJqf+ky85gISiNuNQ9QDIw=";
  image-calico-cni-plugins = pull "third-party-cni-plugins"
    "sha256:3e1f07559df83c36cc3ff6db7d288e8893893ea9517434d5d9cf1e326737b6f3"
    "sha256-TX/BdjI8+FouYpP5OkF5VInaHetixMTA8wXxGriY1a4=";
}
