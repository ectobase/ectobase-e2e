#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/ephemeral-kind.sh KIT_DIR: the volumeplugin of the local ephemeral disks as a pod,
# with its real image and chart (KIT_DIR, nix build .#ephemeral-kind). What make
# test-vm-ephemeral cannot show: the image's tools, what the pod mounts, and its rights.
#
# In a kind cluster of its own, without ectobase, the script says to the plugin's socket what
# a computelet would: it stages a disk from a qcow2 image in a registry, which the plugin
# pulls and converts, restarts the pod, and unstages the disk.
#
# The disks are on the node's /var, a volume of Docker. So Docker's storage has to be on
# btrfs, or on XFS with reflink. The script looks at that first, and mounts nothing. The
# cluster, the registry and its image go at the end, also on failure.
set -euo pipefail
kit=${1:?usage: hack/ephemeral-kind.sh KIT_DIR}
cd "$(dirname "$0")/.."
cluster=ectobase-ephemeral
node=$cluster-control-plane
registry=$cluster-registry
dir=/var/lib/ectobase/local-ephemeral
ds=daemonset/local-ephemeral-volumeplugin
# PLUGIN_TAG and REGISTRY_IMAGE.
# shellcheck disable=SC1091
. "$kit/env"
node_image=$(awk '$1 == "image:" { print $2; exit }' kind/e2e.yaml)

say() { echo "ephemeral-kind: $*"; }
die() { say "$*" >&2; exit 1; }

fs=$(docker run --rm --network none -v /var --entrypoint stat "$node_image" -f -c %T /var)
case $fs in
btrfs | xfs) say "the node's /var is on $fs" ;;
*) die "the node's /var would be on $fs, and the disks need btrfs or XFS" ;;
esac
if kind get clusters 2>/dev/null | grep -qx "$cluster"; then
  die "there is a cluster $cluster already: kind delete cluster --name $cluster"
fi

tmp=$(mktemp -d)
export KUBECONFIG=$tmp/kubeconfig
k() { kubectl -n ectobase-cell-a "$@"; }
cleanup() {
  rc=$?
  if [ $rc != 0 ]; then
    say "failed; the pod and what it said:" >&2
    k describe pods >&2 || true
    k logs "$ds" --tail=100 >&2 || true
    k logs "$ds" --tail=100 --previous >&2 || true
  fi
  kind delete cluster --name "$cluster" || true
  docker rm -f -v "$registry" >/dev/null 2>&1 || true
  docker rmi "$REGISTRY_IMAGE" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

cat >"$tmp/kind.yaml" <<Y
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    image: $node_image
    labels: {ectobase.dev/host: "true"}
Y
kind create cluster --name "$cluster" --config "$tmp/kind.yaml" --wait 180s

# The registry, on the cluster's network.
cat >"$tmp/config.yml" <<'Y'
version: 0.1
storage: {filesystem: {rootdirectory: /var/lib/registry}}
http: {addr: "0.0.0.0:5000"}
Y
chmod 755 "$tmp"
docker load -i "$kit/registry.tar.gz"
docker run -d --name "$registry" --network kind -p 127.0.0.1::5000 -v "$tmp/config.yml:/etc/registry/config.yml:ro" "$REGISTRY_IMAGE" >/dev/null
from_here=$(docker port "$registry" 5000/tcp | head -n 1)
from_pods=$(docker inspect -f '{{.NetworkSettings.Networks.kind.IPAddress}}' "$registry"):5000
bytes=$(stat -Lc %s "$kit/disk.raw")
for _ in $(seq 30); do curl -fsS "http://$from_here/v2/" >/dev/null 2>&1 && break; sleep 1; done
(cd "$kit" && oras push --plain-http --artifact-type application/vnd.ectobase.disk.v1 \
  --annotation "dev.ectobase.disk.virtual-size=$bytes" "$from_here/guest:v1" disk.qcow2:application/vnd.ectobase.disk.v1.qcow2)
digest=$(oras resolve --plain-http "$from_here/guest:v1")

# The chart's half for a cell, with the suite's values. The operator makes the directory.
docker exec "$node" mkdir -p "$dir"
gzip -dc "$kit/volumeplugin.tar.gz" >"$tmp/volumeplugin.tar"
kind load image-archive "$tmp/volumeplugin.tar" --name "$cluster"
helm install local-ephemeral "$kit/chart" -n ectobase-cell-a --create-namespace -f values/local-ephemeral.yaml \
  --set volumeprovider.enabled=false --set image.tag="$PLUGIN_TAG" --set image.pullPolicy=Never \
  --set "volumeplugin.flags.plain-http-registry={$from_pods}"
k rollout status "$ds" --timeout=180s
say "the plugin's pod is ready"

# A computelet's calls. The attributes are what the provider writes into a connection.
docker exec "$node" mkdir -p /ephemeral-kind
docker cp -L "$kit/grpcurl" "$node:/ephemeral-kind/grpcurl"
docker cp -L "$kit/proto" "$node:/ephemeral-kind/proto"
id=0b8f1f6e-3c1d-4a55-9d2e-0123456789ab.2
boot=$(docker exec "$node" cat /proc/sys/kernel/random/boot_id)
size=$((bytes + (64 << 20)))
the_disk='"attachment_id": "'$id'", "volume_id": "a-volume", "epoch": "2",
  "host": {"name": "'$node'", "uid": "a-host", "generation": "'$boot'.check"}'
stage='{'$the_disk', "mode": "GRANT_MODE_ACTIVE", "connection": {"driver": "local-ephemeral", "attributes": {
  "sizeBytes": "'$size'", "imageReference": "'$from_pods/guest:v1'", "imageDigest": "'$digest'",
  "imageBytes": "'$bytes'", "pullBytes": "'$((2 * bytes))'"}}}'
call() { # METHOD REQUEST
  docker exec -i "$node" /ephemeral-kind/grpcurl -plaintext -unix -authority localhost -import-path /ephemeral-kind/proto \
    -proto ectobase/eri/volumeplugin/v1alpha1/volumeplugin.proto -d @ \
    /run/ectobase/plugins/local-ephemeral-volume-plugin.sock "ectobase.eri.volumeplugin.v1alpha1.VolumePlugin/$1" <<<"$2" 2>&1
}
disk=$dir/disks/$id.raw
staged() { # what Stage answers, once the image is there
  for _ in $(seq 120); do
    if answer=$(call Stage "$stage"); then
      [ "$(jq -r .device.blockPath <<<"$answer")" = "$disk" ] || die "Stage answered $answer, not the disk $disk"
      return
    fi
    grep -q 'Code: Unavailable' <<<"$answer" || die "Stage: $answer"
    sleep 1
  done
  die "Stage after two minutes: $answer"
}

staged
docker exec "$node" sh -ec '[ "$(stat -c %s "$1")" = "$2" ]' sh "$disk" "$size" || die "the disk $disk has not $size bytes"
docker exec -i "$node" cmp -n "$bytes" - "$disk" <"$kit/disk.raw" || die "the disk is not the image's"
docker exec "$node" cmp -i "$bytes:0" -n $((size - bytes)) "$disk" /dev/zero || die "behind the image the disk is not zero"
say "staged a disk from a qcow2 image, and it has the image's content"

# The records and the mark of this boot are on the node, so another pod knows the disk.
docker exec "$node" sh -ec 'echo written by a guest | dd of="$1" conv=notrunc 2>/dev/null' sh "$disk"
k rollout restart "$ds"
k rollout status "$ds" --timeout=180s
staged
[ "$(docker exec "$node" head -n 1 "$disk" | tr -d '\0')" = "written by a guest" ] || die "after a restart of the pod the disk is another one"
say "the disk is still there after a restart of the pod"

answer=$(call Unstage "{$the_disk}") || die "Unstage: $answer"
docker exec "$node" sh -ec '[ -z "$(ls "$1/disks")" ]' sh "$dir" || die "after Unstage there are disks left"
[ "$(docker exec "$node" sh -c 'ls "$1/images"' sh "$dir" | wc -l)" = 1 ] || die "the image is not in the cache alone"
say "ok: unstaged it, and it is gone"
