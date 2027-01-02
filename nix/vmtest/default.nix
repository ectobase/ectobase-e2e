# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The tests with several machines (https://e2e.ectobase.dev/tests/vms/): hosts that crash and boot
# again, and have disks of their own, which kind's containers cannot do. What such a test is, and how it
# runs, is core's (lib.vmtest, https://ectobase.dev/contribute/vm-tests/). "control" runs Ceph, central (a
# kube-apiserver with core's apiserver, its controllers and the providers' central parts) and the control
# plane of one cell; "hosta" and "hostb" run what a host runs: the computelet, the volumeplugins of
# provider-ceph and of provider-local-ephemeral, cloud-hypervisor and the evpn agent.
# The binaries, the charts and the values are the kind suite's, at the pins.
#
# What stands in for something else: systemd units for the pods (their command
# lines and central's RBAC come from the charts, charts.nix), openssl for the
# certificates (pki.sh). The host's units start by themselves at every boot, once
# the test gave the host its certificates; nothing else is done to a host.
{ pkgs, vmtest, charts, core, ceph, ch, evpn, localEphemeral, guest, cephTest }:
let
  lib = pkgs.lib;
  # The addresses are 192.168.1.<n>, in the order of the names.
  control = "192.168.1.1";
  hosts = { hosta = "192.168.1.2"; hostb = "192.168.1.3"; };
  # The local ephemeral disks, on a file system of their own.
  ephemeralDisks = "/var/lib/ectobase/local-ephemeral";
  ephemeralFile = "/var/lib/vmtest-local-disks.img";
  chart = import ./charts.nix {
    inherit pkgs charts control hosts ephemeralDisks;
    binaries = lib.attrValues (lib.filterAttrs (n: _: lib.hasPrefix "ectobase-" n && n != "ectobase-ch-host-bundle") (core // ceph // ch // evpn // localEphemeral));
  };
  tool = name: runtimeInputs: file: pkgs.writeShellApplication { inherit name runtimeInputs; text = builtins.readFile file; };

  common.networking.extraHosts = "${control} central.e2e registry.e2e";
  service = extra: attrs: lib.recursiveUpdate {
    startLimitIntervalSec = 0;
    serviceConfig = { Restart = "always"; RestartSec = 2; };
  } attrs // extra;

  controlNode = { config, ... }:
    let
      pki = "/srv/pki";
      kube = "${pki}/kube";
      # A unit that is up from boot, once the certificates are there.
      boot = attrs: service { wantedBy = [ "multi-user.target" ]; after = [ "pki.service" ]; requires = [ "pki.service" ]; } attrs;
      # A pod's container: its command line, the files it finds at the paths of
      # its mounts and, with sa, the identity of a ServiceAccount, as in a pod.
      # The script starts it.
      pod = start: { sa ? null, mounts ? { }, path ? [ ], environment ? { }, once ? false }: service { } {
        inherit path;
        environment = environment // lib.optionalAttrs (sa != null) {
          KUBERNETES_SERVICE_HOST = "127.0.0.1";
          KUBERNETES_SERVICE_PORT = "6443";
        };
        serviceConfig = lib.optionalAttrs once { Type = "oneshot"; Restart = "no"; } // {
          ExecStart = "${chart}/start/${start}";
          BindReadOnlyPaths = lib.mapAttrsToList (to: from: "${from}:${to}") mounts
            ++ lib.optional (sa != null) "/srv/sa/${sa}:/run/secrets/kubernetes.io/serviceaccount";
        };
      };
      inCell = certificate: { "/etc/ectobase/cell" = "${pki}/cell/mount/${certificate}"; };
      # An etcd lets in only who has a certificate of its CA.
      etcdTLS = etcd: "--client-cert-auth --trusted-ca-file=${pki}/etcd/${etcd}/ca.crt --cert-file=${pki}/etcd/${etcd}/serving.crt --key-file=${pki}/etcd/${etcd}/serving.key";
      etcdClient = etcd: { "/etc/ectobase/etcd" = "${pki}/etcd/${etcd}/mount"; };
      # The Secret with a provider's certificate for the cells. The ConfigMap of those
      # that it knows is empty: a new provider finds them in central, which stays up.
      servesCells = provider: { "/etc/ectobase/cell-certificate" = "${pki}/providers/mount/${provider}"; };
    in
    {
      imports = [ common ];
      virtualisation.memorySize = 3072;
      virtualisation.diskSize = 12288;
      environment.systemPackages = (with pkgs; [ pkgs.ceph kubernetes jq openssl oras ]) ++ [ ceph.ectobase-ceph-volumeprovider ];
      environment.variables.KUBECONFIG = "${kube}/admin.kubeconfig";
      systemd.tmpfiles.rules = [
        "d /srv/sa 0700" "d /run/ectobase 0755" "d /var/lib/ectobase-ceph 0700" "d /var/lib/registry 0755"
        "d /run/ectobase-local-ephemeral 0755" "d /etc/ectobase/known-cells 0755" "d /etc/ectobase/central-trust 0755"
        "L+ /etc/ectobase/cell-kubeconfig/kubeconfig - - - - ${chart}/config/ectobase-cell-kubeconfig"
      ];
      environment.etc."vmtest".source = chart;
      environment.etc."vmtest-manifests".source = ../../manifests;
      environment.etc."vmtest-guest".source = guest;
      environment.etc."vmtest-cell-join".source = "${charts}/cell-join.sh";

      systemd.services = {
        ceph-test = {
          wantedBy = [ "multi-user.target" ];
          environment = { MON_IP = control; CEPH_POOL = "ectobase"; CEPH_OUT = "/var/lib/ceph-test"; CEPH_DATA = "/var/lib/ceph"; OSD_SIZE_BYTES = toString (6 * 1024 * 1024 * 1024); };
          serviceConfig.ExecStart = "${tool "ceph-test-bootstrap" [ pkgs.ceph pkgs.coreutils pkgs.gnugrep ] cephTest}/bin/ceph-test-bootstrap";
        };
        pki = {
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            Type = "oneshot";
            RemainAfterExit = true;
            ExecStart = "${tool "vmtest-pki" [ pkgs.openssl pkgs.coreutils ] ./pki.sh}/bin/vmtest-pki ${pki} ${control} ${lib.concatStringsSep " " (lib.mapAttrsToList (n: ip: "${n}=${ip}") hosts)}";
          };
        };
        registry = service { wantedBy = [ "multi-user.target" ]; } {
          environment.OTEL_TRACES_EXPORTER = "none";
          serviceConfig.ExecStart = "${pkgs.distribution}/bin/registry serve ${pkgs.writeText "registry.yml" (builtins.toJSON {
            version = "0.1"; storage.filesystem.rootdirectory = "/var/lib/registry"; http.addr = "0.0.0.0:5000";
          })}";
        };

        # The etcds do not sync to the disk: this machine never crashes, and a busy
        # developer's disk made every leader lose its Lease.
        # Central's Kubernetes. Core's apiserver keeps its objects in the same
        # etcd, under groups of its own.
        etcd-central = boot { serviceConfig.ExecStart = "${pkgs.etcd}/bin/etcd --unsafe-no-fsync --data-dir=/var/lib/etcd-central ${etcdTLS "central"} --listen-client-urls=https://127.0.0.1:2379 --advertise-client-urls=https://127.0.0.1:2379 --listen-peer-urls=http://127.0.0.1:2380"; };
        kube-apiserver = boot {
          serviceConfig.ExecStart = lib.concatStringsSep " " [
            "${pkgs.kubernetes}/bin/kube-apiserver --etcd-servers=https://127.0.0.1:2379 --secure-port=6443 --authorization-mode=RBAC"
            "--etcd-cafile=${pki}/etcd/central/ca.crt --etcd-certfile=${pki}/etcd/central/client.crt --etcd-keyfile=${pki}/etcd/central/client.key"
            "--service-cluster-ip-range=10.96.0.0/16 --client-ca-file=${kube}/ca.crt --tls-cert-file=${kube}/apiserver.crt --tls-private-key-file=${kube}/apiserver.key"
            "--service-account-issuer=https://central.e2e --service-account-key-file=${kube}/sa.key --service-account-signing-key-file=${kube}/sa.key"
            "--proxy-client-cert-file=${kube}/front-proxy.crt --proxy-client-key-file=${kube}/front-proxy.key --requestheader-client-ca-file=${kube}/ca.crt"
            "--requestheader-allowed-names=front-proxy --requestheader-username-headers=X-Remote-User --requestheader-group-headers=X-Remote-Group"
            # As in kind/e2e.yaml: core sees a provider's UID.
            "--requestheader-extra-headers-prefix=X-Remote-Extra- --requestheader-uid-headers=X-Remote-Uid"
            # The cell joins with a bootstrap token.
            "--enable-bootstrap-token-auth"
          ];
        };
        kube-controller-manager = boot {
          serviceConfig.ExecStart = "${pkgs.kubernetes}/bin/kube-controller-manager --kubeconfig=${kube}/admin.kubeconfig --leader-elect=false"
            + " --service-account-private-key-file=${kube}/sa.key --root-ca-file=${kube}/ca.crt"
            + " --cluster-signing-cert-file=${kube}/ca.crt --cluster-signing-key-file=${kube}/ca.key"
            + " --controllers=garbage-collector-controller,namespace-controller,serviceaccount-controller,clusterrole-aggregation-controller,certificatesigningrequest-signing-controller";
        };

        central-apiserver = pod "central-ectobase-apiserver-apiserver" { sa = "ectobase-apiserver"; mounts = { "/etc/ectobase/tls" = "${chart}/secret/ectobase-apiserver-tls"; } // etcdClient "central"; };
        central-controllers = pod "central-ectobase-controller-manager-controller-manager" { sa = "ectobase-controller-manager"; };
        evpn-rr = pod "evpn-evpn-rr-rr" { environment.HOST_IP = control; };
        evpn-register = pod "evpn-evpn-register-register" { sa = "evpn-register"; once = true; };
        ceph-register = pod "ceph-ceph-register-ceph-a-register" { sa = "ceph-register"; once = true; };
        evpn-controller = pod "evpn-evpn-controller-controller" { sa = "evpn-controller"; mounts = servesCells "evpn"; environment = { HOST_IP = control; POD_NAME = "evpn-controller"; }; };
        ceph-volumeprovider = pod "ceph-ceph-volumeprovider-ceph-a-volumeprovider" { sa = "ceph-volumeprovider-ceph-a"; mounts = servesCells "ceph"; path = with pkgs; [ qemu-utils util-linux ]; environment.TMPDIR = "/tmp"; };
        local-ephemeral-register = pod "local-ephemeral-local-ephemeral-register-register" { sa = "local-ephemeral-register"; once = true; };
        local-ephemeral-volumeprovider = pod "local-ephemeral-local-ephemeral-volumeprovider-volumeprovider" { sa = "local-ephemeral-volumeprovider"; mounts = servesCells "local-ephemeral"; };

        etcd-cell = boot { serviceConfig.ExecStart = "${pkgs.etcd}/bin/etcd --unsafe-no-fsync --data-dir=/var/lib/etcd-cell ${etcdTLS "cell"} --listen-client-urls=https://127.0.0.1:2479 --advertise-client-urls=https://127.0.0.1:2479 --listen-peer-urls=http://127.0.0.1:2480 --initial-advertise-peer-urls=http://127.0.0.1:2480 --initial-cluster=default=http://127.0.0.1:2480"; };
        cell-apiserver = pod "cell-ectobase-apiserver-apiserver" { mounts = { "/etc/ectobase/tls" = "${pki}/cell/mount/serving"; } // etcdClient "cell"; };
        # The Kubernetes that the cell agent keeps the cell's certificate in is central's here.
        cell-agent = pod "cell-ectobase-cell-agent-cell-agent" { sa = "ectobase-cell-agent"; mounts = inCell "cell-agent"; };
        cell-scheduler = pod "cell-ectobase-cell-scheduler-cell-scheduler" { mounts = inCell "scheduler"; };
        cell-controllers = pod "cell-ectobase-cell-controller-manager-cell-controller-manager" { mounts = inCell "controller-manager"; };
      };
    };

  hostNode = name: { ... }:
    let
      # Up at every boot, from the first one after the host has its files.
      daemon = attrs: service {
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        unitConfig.ConditionPathExists = "/etc/ectobase/ready";
      } attrs;
      start = script: "${chart}/start/${script}";
    in
    {
      imports = [ common ];
      virtualisation.memorySize = 1536;
      virtualisation.diskSize = 5120;
      # krbd; the file system of the disks; what the evpn agent uses.
      boot.kernelModules = [ "rbd" "dm_mod" "loop" "xfs" "vxlan" "bridge" "tun" "sch_ingress" "cls_bpf" "act_gact" "nf_tables" "nft_ct" "nft_meta_bridge" ];
      networking.dhcpcd.denyInterfaces = [ "ecto*" "br-*" "vx-*" ];
      environment.systemPackages = with pkgs; [ pkgs.ceph iproute2 jq lvm2 util-linux ];
      systemd.tmpfiles.rules = [
        "d /var/lib/ectobase/computelet/journal 0700"
        "L+ /etc/ectobase/cell-kubeconfig/kubeconfig - - - - ${chart}/config/ectobase-cell-kubeconfig"
      ];
      systemd.packages = [
        (pkgs.linkFarm "machineruntime-mounts-${name}" { "lib/systemd/system/machineruntime.service.d/mounts.conf" = "${chart}/mounts/${name}.conf"; })
      ];
      systemd.services = {
        # Clones need XFS or btrfs. A file holds the file system, as a container has no disk of its own.
        local-disks = {
          requiredBy = [ "local-ephemeral-volumeplugin.service" ];
          before = [ "local-ephemeral-volumeplugin.service" ];
          path = with pkgs; [ util-linux xfsprogs ];
          serviceConfig = { Type = "oneshot"; RemainAfterExit = true; };
          script = ''
            if [ ! -e ${ephemeralFile} ]; then
              truncate -s 2G ${ephemeralFile}.new
              mkfs.xfs -q ${ephemeralFile}.new
              mv ${ephemeralFile}.new ${ephemeralFile}
            fi
            mkdir -p ${ephemeralDisks}
            mount -o loop ${ephemeralFile} ${ephemeralDisks}
          '';
        };
        evpn-node = daemon {
          environment.HOST_IP = hosts.${name};
          path = [ pkgs.kmod ];
          serviceConfig = { ExecStart = start "evpn-evpn-node-node"; KillMode = "process"; BindPaths = "/proc/sys/net:/host/proc/sys/net"; };
        };
        volumeplugin = daemon {
          path = with pkgs; [ kmod lvm2 util-linux ];
          serviceConfig = { ExecStart = start "ceph-ceph-volumeplugin-${name}-volumeplugin"; KillMode = "process"; };
        };
        local-ephemeral-volumeplugin = daemon {
          path = with pkgs; [ qemu-utils util-linux ];
          serviceConfig.ExecStart = start "local-ephemeral-local-ephemeral-volumeplugin-volumeplugin";
        };
        machineruntime = daemon {
          environment.HOST_IP = hosts.${name};
          path = with pkgs; [ dosfstools mtools ];
          serviceConfig = {
            ExecStartPre = start "ch-ch-machineruntime-${name}-install-host";
            ExecStart = start "ch-ch-machineruntime-${name}-machineruntime";
            KillMode = "process";
            # Of what the plugins keep it sees what its pod would mount (systemd.packages),
            # and like the pod it does not start while such a directory is missing.
            TemporaryFileSystem = "${dirOf ephemeralDisks}:ro";
          };
        };
        computelet = daemon {
          environment.HOST_IP = hosts.${name};
          serviceConfig = { ExecStartPre = start "cell-ectobase-computelet-${name}-journal-init"; ExecStart = start "cell-ectobase-computelet-${name}-computelet"; };
        };
      };
    };
  # A test's script is setup.py and then the scripts.
  test = name: scripts: args: lib.nameValuePair "vm-${name}" (vmtest.mkTest ({
    inherit pkgs name;
    machines = { control = controlNode; } // lib.mapAttrs (name: _: hostNode name) hosts;
    testScript = lib.concatMapStringsSep "\n" builtins.readFile ([ ./setup.py ] ++ scripts);
    passthru.charts = chart;
    # Script helpers that lint cannot see across the files.
    skipTypeCheck = true;
  } // args));
in
lib.listToAttrs [
  (test "reboot" [ ./reboot.py ] {
    needsVMs = "a host loses its power, and with it its kernel, which has the disks of its VMs open";
  })
  (test "ephemeral" [ ./disks.py ./ephemeral.py ] { })
  (test "ephemeral-loss" [ ./disks.py ./ephemeral-loss.py ] {
    needsVMs = "a host loses its power, and boots again with the disks that it had";
  })
]
