# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# Calico, the cluster's CNI (kind/e2e.yaml disables kindnet): its upstream
# manifest and images, pinned by calico.json. Renovate moves the version there,
# and hack/update-calico.sh sets the hashes. Calico because the cells' egress policy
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
#   interface found, which need not be the kind network's;
# - the images are loaded into the nodes (harness.InstallNetwork) and
#   never pulled.
{ pkgs }:
let
  pin = builtins.fromJSON (builtins.readFile ./calico.json);
  inherit (pin) version;
  nodeEnv = "            - name: IP_AUTODETECTION_METHOD\n              value: kubernetes-internal-ip\n            - name: FELIX_VXLANPORT\n              value: \"4790\"\n            - name: FELIX_HEALTHENABLED";
  pull = name: pkgs.dockerTools.pullImage {
    imageName = "quay.io/calico/${name}";
    inherit (pin.images.${name}) imageDigest hash;
    finalImageName = "quay.io/calico/${name}";
    finalImageTag = version;
  };
in
{
  calico-manifest = pkgs.runCommand "calico-${version}.yaml"
    {
      src = pkgs.fetchurl {
        url = "https://raw.githubusercontent.com/projectcalico/calico/${version}/manifests/calico-vxlan.yaml";
        hash = pin.manifest;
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

  image-calico-node = pull "node";
  image-calico = pull "calico";
  image-calico-cni-plugins = pull "third-party-cni-plugins";
}
