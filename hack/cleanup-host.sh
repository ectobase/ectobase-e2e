#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/cleanup-host.sh: removes what an ectobase-e2e run can leave on this
# host when `make e2e-down` cannot run (no Go, a broken checkout). It needs
# docker and kind only, and no sudo:
# - the suite's kind cluster ectobase-e2e;
# - the krbd mappings of the suite's Ceph pool "ectobase" with a provider
#   client (and the suite's monitor, while the Ceph container is there),
#   force-unmapped from a privileged container (they are the host
#   kernel's);
# - the containers labelled dev.ectobase.e2e (Ceph, the registry, central's
#   external endpoint);
# - the evpn agent's devices (br-<vni>, vx-<vni>, ecto<11 hex>) in the host's
#   network namespace;
# - the state directory .e2e, and the decompressed image archives a killed
#   Up left in /tmp/ectobase-e2e-images-*.
# It removes no image: `docker images 'localhost/ectobase-e2e/*'` lists
# the suite's. The privileged helper is kindest/node:v1.33.12 (the kind
# configs' node image; it has sh and ip).
set -euo pipefail
cd "$(dirname "$0")/.."
helper=kindest/node:v1.33.12

kind delete cluster --name ectobase-e2e

# Each mapping is checked again inside the privileged container, as root
# (config_info is root's only): pool ectobase and a provider client
# (name=ecto-…), and the suite's monitor when the Ceph container still
# tells it (Down's rule, internal/harness/hostkit.go unmapScript).
ids=""
for d in /sys/bus/rbd/devices/*; do
  [ -e "$d/pool" ] || continue
  if [ "$(cat "$d/pool")" = ectobase ]; then ids="$ids ${d##*/}"; fi
done
if [ -n "$ids" ]; then
  mon=$(docker inspect --format '{{with index .NetworkSettings.Networks "kind"}}{{.IPAddress}}{{end}}' ectobase-e2e-ceph 2>/dev/null || true)
  monre=${mon:+(^|,)${mon//./\\.}:[0-9]+[, ]}
  docker run --rm --name ectobase-e2e-cleanup --network none --privileged --entrypoint sh "$helper" -c '
    for id in '"$ids"'; do
      d=/sys/bus/rbd/devices/$id; [ -e $d ] || continue
      if [ "$(cat $d/pool)" = ectobase ] && grep -qE " ([^ ]*,)?name=ecto-" $d/config_info &&
        { [ -z "$1" ] || grep -qE "$1" $d/config_info; }; then
        echo "$id force" > /sys/bus/rbd/remove_single_major || echo "unmapping rbd$id failed" >&2
      else
        echo "rbd$id: not the suite'"'"'s; left alone" >&2
      fi
    done' sh "$monre"
fi

# After the unmap: the Ceph container told the monitor's address.
cids=$(docker ps -aq --filter label=dev.ectobase.e2e)
if [ -n "$cids" ]; then
  # shellcheck disable=SC2086 # one id per word
  docker rm -f -v $cids
fi

for l in /sys/class/net/*; do
  n=${l##*/}
  if [[ $n =~ ^(br-[0-9]{1,5}|vx-[0-9]{1,5}|ecto[0-9a-f]{11})$ ]]; then
    docker run --rm --privileged --network host --entrypoint ip "$helper" link del "$n"
  fi
done

if [ -e .e2e/contexts.json ]; then
  echo "cleanup-host: the contexts ectobase-demo, ectobase-demo-cell-a and ectobase-demo-cell-b stay in your kubeconfig." \
    "For each: kubectl config delete-context NAME; kubectl config delete-cluster NAME; kubectl config delete-user NAME" >&2
fi
rm -rf .e2e /tmp/ectobase-e2e-images-*
# kind removes its nodes' volumes (docker rm -v); report dangling ones,
# which may also be others' (a kind node killed outside kind), but remove
# none.
vols=$(docker volume ls -q --filter dangling=true | wc -l)
if [ "$vols" -gt 0 ]; then
  echo "cleanup-host: $vols dangling Docker volumes, not necessarily the suite's (docker volume ls --filter dangling=true)" >&2
fi
left=$(kind get clusters 2>/dev/null | grep -x ectobase-e2e || true)
maps=$(for d in /sys/bus/rbd/devices/*; do [ -e "$d/pool" ] && [ "$(cat "$d/pool")" = ectobase ] && echo "${d##*/}"; done || true)
if [ -n "$left$maps" ]; then
  echo "cleanup-host: still there: clusters [$left], krbd mappings [$maps]" >&2
  exit 1
fi
echo "cleanup-host: the host is clean"
