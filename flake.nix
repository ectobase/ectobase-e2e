# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
{
  description = "ectobase's demo environment and end-to-end tests";

  inputs = {
    # The suite's own tools: Go, the linters, kind. The workflow update-flake moves it.
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
    # The repositories, pinned by flake.lock (each night the workflow bump-inputs moves
    # them to their main branches, if the tests pass). Each builds with its own nixpkgs, as
    # its own `make images` does: no follows. make e2e LOCAL=1 builds the
    # sibling checkouts instead (--override-input, E2E_NIX_FLAGS).
    ectobase.url = "github:ectobase/ectobase";
    provider-ceph.url = "github:ectobase/ectobase-provider-ceph";
    provider-ch.url = "github:ectobase/ectobase-provider-cloud-hypervisor";
    provider-evpn.url = "github:ectobase/ectobase-provider-evpn";
    provider-local-ephemeral.url = "github:ectobase/ectobase-provider-local-ephemeral";
    provider-ovn.url = "github:ectobase/ectobase-provider-ovn";
  };

  outputs = { self, nixpkgs, flake-utils, ectobase, provider-ceph, provider-ch, provider-evpn, provider-local-ephemeral, provider-ovn, ... }:
    # kind, KVM and the images are x86_64 Linux only.
    flake-utils.lib.eachSystem [ "x86_64-linux" ] (system:
      let
        pkgs = import nixpkgs { inherit system; };
        core = ectobase.packages.${system};
        ceph = provider-ceph.packages.${system};
        ch = provider-ch.packages.${system};
        evpn = provider-evpn.packages.${system};
        localEphemeral = provider-local-ephemeral.packages.${system};
        ovn = provider-ovn.packages.${system};
        # The suite's own images, tagged with this repository's revision.
        e2eImages = import ./nix/images.nix {
          inherit pkgs;
          rev = self.shortRev or self.dirtyShortRev or "unknown";
        };
        # The CNI (nix/calico.nix).
        calico = import ./nix/calico.nix { inherit pkgs; };
        # It issues every certificate. Core pins it (nix/cert-manager.json there), and tests with it.
        certManager = ectobase.lib.certManager { inherit pkgs; };
        vmtests = import ./nix/vmtest {
          inherit pkgs core ceph ch evpn localEphemeral;
          inherit (ectobase.lib) vmtest;
          inherit (self.packages.${system}) charts guest;
          cephTest = "${provider-ceph}/hack/ceph-test/ceph-test-bootstrap.sh";
        };
      in
      {
        # The tests with several machines (nix/vmtest). The targets test-vm* of the Makefile run them.
        checks = vmtests // {
          docs = self.packages.${system}.docs;
        };

        packages = {
          # The component images, tagged with their input's revision
          # (nix eval --raw .#<image>.imageTag).
          inherit (core) image-ectobase-apiserver
            image-ectobase-controller-manager image-ectobase-cell-agent
            image-ectobase-cell-scheduler image-ectobase-cell-controller-manager
            image-ectobase-computelet;
          inherit (ceph) image-ectobase-ceph-volumeprovider image-ectobase-ceph-volumeplugin;
          inherit (ch) image-ectobase-ch-machineruntime;
          inherit (evpn) image-ectobase-evpn-controller image-ectobase-evpn-rr image-ectobase-evpn-node;
          inherit (localEphemeral) image-ectobase-local-ephemeral-volumeprovider image-ectobase-local-ephemeral-volumeplugin;
          inherit (ovn) image-ectobase-ovn-apiserver image-ectobase-ovn-controller image-ectobase-ovn-node
            image-ectobase-ovn-openvswitch image-ectobase-ovn-ovn;
          # provider-ceph's single-node Ceph (a stream script: run it, pipe
          # it into docker load).
          inherit (ceph) ceph-test-image;
          inherit (e2eImages) image-e2e-hostkit image-e2e-registry;
          inherit (calico) calico-manifest image-calico-node image-calico image-calico-cni-plugins;
          cert-manager-manifest = certManager.manifest;
          image-cert-manager-controller = certManager.images.controller;
          image-cert-manager-cainjector = certManager.images.cainjector;
          image-cert-manager-webhook = certManager.images.webhook;
          # The documentation site, with core's theme.
          docs = ectobase.lib.docs.mkSite {
            inherit pkgs;
            name = "ectobase-e2e-docs";
            src = pkgs.lib.fileset.toSource {
              root = ./.;
              fileset = pkgs.lib.fileset.unions [ ./zensical.toml ./docs ];
            };
          };
          # The guest disk (nix/guest.nix): $out/disk.raw.
          guest = pkgs.callPackage ./nix/guest.nix { };
          # What hack/ephemeral-kind.sh needs (make test-kind-ephemeral).
          ephemeral-kind = pkgs.linkFarm "ectobase-e2e-ephemeral-kind" {
            "volumeplugin.tar.gz" = localEphemeral.image-ectobase-local-ephemeral-volumeplugin;
            "registry.tar.gz" = e2eImages.image-e2e-registry;
            chart = "${provider-local-ephemeral}/deploy/helm/ectobase-provider-local-ephemeral";
            proto = "${ectobase}/eri/proto";
            # Static, as it runs in the kind node.
            grpcurl = "${pkgs.grpcurl.overrideAttrs (o: { env = o.env // { CGO_ENABLED = "0"; }; })}/bin/grpcurl";
            "disk.raw" = "${self.packages.${system}.guest}/disk.raw";
            "disk.qcow2" = pkgs.runCommand "e2e-guest.qcow2" { nativeBuildInputs = [ pkgs.qemu-utils ]; } ''
              qemu-img convert -f raw -O qcow2 ${self.packages.${system}.guest}/disk.raw $out
            '';
            env = pkgs.writeText "env" ''
              PLUGIN_TAG=${localEphemeral.image-ectobase-local-ephemeral-volumeplugin.imageTag}
              REGISTRY_IMAGE=localhost/ectobase-e2e/registry:${e2eImages.image-e2e-registry.imageTag}
            '';
          };
          # The charts, and core's script with which a cell joins central, from
          # the same revisions as the images.
          charts = pkgs.linkFarm "ectobase-e2e-charts" [
            { name = "ectobase"; path = "${ectobase}/deploy/helm/ectobase"; }
            { name = "cell-join.sh"; path = "${ectobase}/hack/cell-join.sh"; }
            { name = "ceph"; path = "${provider-ceph}/deploy/helm/ectobase-provider-ceph"; }
            { name = "ch"; path = "${provider-ch}/deploy/helm/ectobase-provider-cloud-hypervisor"; }
            { name = "evpn"; path = "${provider-evpn}/deploy/helm/ectobase-provider-evpn"; }
            { name = "local-ephemeral"; path = "${provider-local-ephemeral}/deploy/helm/ectobase-provider-local-ephemeral"; }
            { name = "ovn"; path = "${provider-ovn}/deploy/helm/ectobase-provider-ovn"; }
          ];
        };

        # Serves the site while you edit it.
        apps.docs-serve = {
          type = "app";
          program = pkgs.lib.getExe (ectobase.lib.docs.serve { inherit pkgs; });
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
            skopeo # pulls the images of core and the providers
            cloud-hypervisor # make guest-smoke
            (ectobase.lib.vmtest.program { inherit pkgs; }) # make test-vm
            # "ectoctl demo", from the sources of this repository.
            (writeShellScriptBin "ectoctl-demo" ''
              root=$(git -C "''${ECTOBASE_E2E_SOURCE:-.}" rev-parse --show-toplevel) || exit 1
              go build -C "$root" -o "$root/bin/" ./cmd/ectoctl-demo || exit 1
              exec "$root/bin/ectoctl-demo" "$@"
            '')
          ] ++ lib.optional (core ? ectoctl) core.ectoctl; # not in every core that can be pinned
          shellHook = ''
            export ECTOBASE_E2E_SOURCE=$(git rev-parse --show-toplevel 2> /dev/null)
          '';
          # make guest-smoke boots the guest with this firmware.
          E2E_CH_FIRMWARE = pkgs.OVMF-cloud-hypervisor.firmware;
        };
      });
}
