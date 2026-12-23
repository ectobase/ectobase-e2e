# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The suite's own images, tagged with this repository's revision:
# - hostkit: a static busybox and a static kmod (XZ, ZSTD) in /opt/e2e/bin,
#   outside /nix/store, so that the host's store can be mounted over the
#   image's (the NixOS module tree links into it). The harness runs it
#   privileged to load modules, to force-unmap krbd mappings and, after a
#   run with live migration, to remove device-mapper devices (dmsetup).
#   Its dnsmasq is the DHCP server on each host's bridge; it looks its
#   user, root, up in /etc/passwd.
# - registry: CNCF distribution's registry, configured by the harness
#   (/etc/registry/config.yml, mounted).
{ pkgs, rev }:
let
  busybox = pkgs.pkgsStatic.busybox;
  kmod = pkgs.pkgsStatic.kmod;
in
{
  image-e2e-hostkit = pkgs.dockerTools.buildLayeredImage {
    name = "localhost/ectobase-e2e/hostkit";
    tag = rev;
    extraCommands = ''
      mkdir -p opt/e2e/bin tmp
      chmod 1777 tmp
      cp ${busybox}/bin/busybox opt/e2e/bin/busybox
      for a in sh cat echo ls ip test sleep grep; do ln -s busybox opt/e2e/bin/$a; done
      cp ${kmod}/bin/kmod opt/e2e/bin/kmod
      ln -s kmod opt/e2e/bin/modprobe
      ln -s ${pkgs.lib.getBin pkgs.dnsmasq}/bin/dnsmasq opt/e2e/bin/dnsmasq
      mkdir etc
      echo 'root:x:0:0::/:/opt/e2e/bin/sh' >etc/passwd
      echo 'root:x:0:' >etc/group
    '';
    config = {
      Entrypoint = [ "/opt/e2e/bin/sh" ];
      Env = [ "PATH=/opt/e2e/bin:${pkgs.lib.getBin pkgs.lvm2}/bin" ];
    };
  };

  image-e2e-registry = pkgs.dockerTools.buildLayeredImage {
    name = "localhost/ectobase-e2e/registry";
    tag = rev;
    contents = [ pkgs.distribution ];
    extraCommands = "mkdir -p var/lib/registry etc/registry tmp && chmod 1777 tmp";
    config = {
      Entrypoint = [ "${pkgs.distribution}/bin/registry" "serve" "/etc/registry/config.yml" ];
      ExposedPorts = { "5000/tcp" = { }; };
      # distribution 3 exports OpenTelemetry traces by default, and logs
      # every failed export.
      Env = [ "OTEL_TRACES_EXPORTER=none" ];
    };
  };
}
