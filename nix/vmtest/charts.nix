# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# What the charts install, for a test without Kubernetes nodes: the charts at
# the pins, rendered with the suite's values (values/) and vmtest's own on top
# (ports, addresses, no etcd of their own), taken apart into
#   start/<release>-<workload>-<container>   a script that runs the container's
#       command line, for a systemd unit; $(NAME) reads the unit's environment
#   objects/<release>.yaml   everything else for central's API, without Secrets
#   config/<ConfigMap>       a cell's kubeconfigs
#   secret/<Secret>/<key>    the certificates that the charts issue
# Delegation is on here, and off in the charts and in the suite: the providers
# also serve the cell directly, for the Machines that the cell recovers itself.
{ pkgs, charts, binaries, control, hosts }:
let
  lib = pkgs.lib;
  json = name: value: pkgs.writeText name (builtins.toJSON value);
  nowhere = { "vmtest" = "none"; };
  central = json "central.json" {
    image.tag = "vmtest";
    etcd.enabled = false;
    apiserver.etcdServers = [ "http://127.0.0.1:2379" ];
    controllerManager.flags.metrics-bind-address = "0";
  };
  cell = json "cell.json" {
    image.tag = "vmtest";
    etcd.enabled = false;
    apiserver = { etcdServers = [ "http://127.0.0.1:2479" ]; securePort = 9443; };
    broker.flags = { health-probe-bind-address = ":8181"; metrics-bind-address = "0"; };
    cellScheduler.flags = { health-probe-bind-address = ":8182"; metrics-bind-address = "0"; };
    cellControllerManager.flags = { health-probe-bind-address = ":8183"; metrics-bind-address = "0"; };
    credentialAgent.flags.metrics-bind-address = "0";
    computelet = { nodeSelector = nowhere; flags = { cpu = "2"; memory = "1Gi"; }; };
    cell = {
      name = "cell-a";
      server = "https://${control}:9443";
      central.server = "https://central.e2e:6443";
      hosts = lib.mapAttrsToList (name: ip: { inherit name; node = name; storageAddresses = [ ip ]; }) hosts;
    };
  };
  # A provider's entry for the cell. setup.py writes the ComputeCell's UID.
  cells = secret: [ {
    name = "cell-a";
    uid = "CELL_UID";
    hostRanges = map (ip: "${ip}/32") (lib.attrValues hosts);
    kubeconfigSecret = secret;
  } ];
  ceph = json "ceph.json" {
    image.tag = "vmtest";
    volumeprovider.enableDelegation = true;
    volumeplugin = { nodeSelector = nowhere; hosts = lib.mapAttrsToList (name: _: { inherit name; node = name; }) hosts; };
  };
  ch = json "ch.json" { image.tag = "vmtest"; machineruntime.nodeSelector = nowhere; };
  evpn = json "evpn.json" {
    image.tag = "vmtest";
    controller = { enableDelegation = true; cells = cells "evpn-cell-a"; flags.rr = [ control ]; };
    rr.flags = { clients = [ "192.168.1.0/24" ]; originator = [ control ]; };
    node.flags.rr = [ control ];
  };
in
pkgs.runCommand "ectobase-vmtest-charts" { nativeBuildInputs = with pkgs; [ kubernetes-helm yq-go jq ]; } ''
  export HOME=$TMPDIR
  mkdir -p $out/{start,objects,config,secret}
  values=${../../values}
  render() { # RELEASE CHART NAMESPACE NAME ARGS...
    name=$1 chart=$2 ns=$3 release=$4; shift 4
    helm template "$release" "${charts}/$chart" -n "$ns" --include-crds "$@" >$name.yaml
    yq ea -o=json '[.]' $name.yaml >$name.json
    # The images' own entrypoints: a binary with the image's name.
    jq -c --arg r "$name" '.[] | select(.spec.template.spec.containers?) | .metadata.name as $w
      | .spec.template.spec | ((.initContainers // []) + .containers)[] | select(.name != "modules")
      | {name: "\($r)-\($w)-\(.name)",
         line: ((.command // [.image | split("/") | last | split(":") | first]) + (.args // [])
           | map(tojson | gsub("\\$\\((?<v>[A-Z_]+)\\)"; "''${\(.v)}")) | join(" "))}' $name.json |
    while read -r l; do
      f=$out/start/$(jq -r .name <<<"$l")
      { echo '#!${pkgs.runtimeShell}'
        echo 'export PATH=${lib.makeBinPath binaries}:$PATH'
        echo "exec $(jq -r .line <<<"$l") \"\$@\""; } >$f
      chmod +x $f
    done
    # central's Service leads to the apiserver on this machine.
    jq '{apiVersion: "v1", kind: "List", items: [.[] | select(. != null)
      | select(.kind | IN("Deployment", "DaemonSet", "StatefulSet", "Job", "NetworkPolicy", "Secret") | not)
      | if .kind == "Service" then .spec = {type: "ExternalName", externalName: "localhost"}
        elif .kind == "APIService" then .spec.service.port = 8443 else . end]}' $name.json >$out/objects/$name.json
  }
  render central ectobase ectobase-system ectobase -f $values/ectobase-central.yaml -f ${central}
  render cell ectobase ectobase-cell-a ectobase -f $values/ectobase-cell.yaml -f ${cell}
  render ceph ceph ectobase-system ceph -f $values/ceph.yaml -f ${ceph} \
    --set-json 'volumePools[0].cellCAs=[{"secret":"cell-ca","uid":"$(CELL_UID)"}]' \
    --set-json 'volumePools[0].cells=${builtins.toJSON (cells "ceph-a-cell-a")}'
  render ch ch ectobase-cell-a ch -f $values/ch.yaml -f ${ch}
  render evpn evpn ectobase-evpn-system evpn -f $values/evpn.yaml -f ${evpn}
  # What the image's entrypoint names: the bundle that install-host unpacked.
  echo 'set -- $(for a in cloud-hypervisor:bin/cloud-hypervisor firmware:FV/CLOUDHV.fd relay:bin/ectobase-ch-relay; do echo --''${a%%:*}=$(echo /opt/ectobase/*/''${a#*:}); done)' >bundle
  sed -i '2r bundle' $out/start/ch-ch-machineruntime-machineruntime
  jq -c '.[] | select(.kind == "ConfigMap" and .data.kubeconfig)' cell.json | while read -r l; do
    jq -r .data.kubeconfig <<<"$l" >$out/config/$(jq -r .metadata.name <<<"$l")
  done
  jq -c '.[] | select(.kind == "Secret")' central.json | while read -r l; do
    d=$out/secret/$(jq -r .metadata.name <<<"$l"); mkdir -p $d
    for k in $(jq -r '.data | keys[]' <<<"$l"); do jq -r --arg k $k '.data[$k]' <<<"$l" | base64 -d >$d/$k; done
  done
''
