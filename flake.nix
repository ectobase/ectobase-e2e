# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
{
  description = "ectobase end-to-end suite";

  inputs = {
    # The suite's own tools; the same nixpkgs the repositories pin.
    nixpkgs.url = "github:NixOS/nixpkgs/c555305170f8bdcc9d420912c04cdf3d6d61d08c";
    flake-utils.url = "github:numtide/flake-utils";
    # The repositories, pinned by flake.lock (make bump-inputs moves
    # them to their main branches). Each builds with its own nixpkgs, as
    # its own `make images` does: no follows. make e2e LOCAL=1 builds the
    # sibling checkouts instead (--override-input, E2E_NIX_FLAGS).
    ectobase.url = "github:ectobase/ectobase";
    provider-ceph.url = "github:ectobase/ectobase-provider-ceph";
    provider-ch.url = "github:ectobase/ectobase-provider-cloud-hypervisor";
    provider-evpn.url = "github:ectobase/ectobase-provider-evpn";
    provider-bridge.url = "github:ectobase/ectobase-provider-bridge";
  };

  outputs = { self, nixpkgs, flake-utils, ectobase, provider-ceph, provider-ch, provider-evpn, provider-bridge, ... }:
    # kind, KVM and the images are x86_64 Linux only.
    flake-utils.lib.eachSystem [ "x86_64-linux" ] (system:
      let
        pkgs = import nixpkgs { inherit system; };
        core = ectobase.packages.${system};
        ceph = provider-ceph.packages.${system};
        ch = provider-ch.packages.${system};
        evpn = provider-evpn.packages.${system};
        bridge = provider-bridge.packages.${system};
        # The suite's own images, tagged with this repository's revision.
        e2eImages = import ./nix/images.nix {
          inherit pkgs;
          rev = self.shortRev or self.dirtyShortRev or "unknown";
        };
        # The CNI (nix/calico.nix).
        calico = import ./nix/calico.nix { inherit pkgs; };
      in
      {
        # The reboot test (nix/vmtest): make test-vm runs its driver.
        checks.vm-reboot = import ./nix/vmtest { inherit pkgs core ceph ch evpn; inherit (self.packages.${system}) charts guest; cephTest = "${provider-ceph}/hack/ceph-test/ceph-test-bootstrap.sh"; };

        packages = {
          # The component images, tagged with their input's revision
          # (nix eval --raw .#<image>.imageTag).
          inherit (core) image-ectobase-etcd image-ectobase-apiserver
            image-ectobase-controller-manager image-ectobase-broker
            image-ectobase-cell-scheduler image-ectobase-cell-controller-manager
            image-ectobase-computelet;
          inherit (ceph) image-ectobase-ceph-volumeprovider image-ectobase-ceph-volumeplugin;
          inherit (ch) image-ectobase-ch-machineruntime;
          inherit (evpn) image-ectobase-evpn-controller image-ectobase-evpn-rr image-ectobase-evpn-node;
          inherit (bridge) image-ectobase-bridge-controller image-ectobase-bridge-node;
          # provider-ceph's single-node Ceph (a stream script: run it, pipe
          # it into docker load).
          inherit (ceph) ceph-test-image;
          inherit (e2eImages) image-e2e-hostkit image-e2e-registry;
          inherit (calico) calico-manifest image-calico-node image-calico image-calico-cni-plugins;
          # The guest disk (nix/guest.nix): $out/disk.raw.
          guest = pkgs.callPackage ./nix/guest.nix { };
          # The charts, and core's script with which a cell joins central, from
          # the same revisions as the images.
          charts = pkgs.linkFarm "ectobase-e2e-charts" [
            { name = "ectobase"; path = "${ectobase}/deploy/helm/ectobase"; }
            { name = "cell-join.sh"; path = "${ectobase}/hack/cell-join.sh"; }
            { name = "ceph"; path = "${provider-ceph}/deploy/helm/ectobase-provider-ceph"; }
            { name = "ch"; path = "${provider-ch}/deploy/helm/ectobase-provider-cloud-hypervisor"; }
            { name = "evpn"; path = "${provider-evpn}/deploy/helm/ectobase-provider-evpn"; }
            { name = "bridge"; path = "${provider-bridge}/deploy/helm/ectobase-provider-bridge"; }
          ];
        };

        devShells.default = pkgs.mkShell {
          packages = with pkgs; [
            go
            golangci-lint
            gnumake
            git
            jq
            curl
            docker-client
            kind
            kubectl
            kubernetes-helm
            oras # pushes the guest disk artifact
            cloud-hypervisor # make guest-smoke
          ];
          # make guest-smoke boots the guest with this firmware.
          E2E_CH_FIRMWARE = pkgs.OVMF-cloud-hypervisor.firmware;
        };
      });
}
