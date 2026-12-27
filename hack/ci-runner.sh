#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/ci-runner.sh: makes a runner of GitHub ready for the end-to-end environment. hack/ci.sh calls
# it for the groups that need one. It loads kernel modules and changes kernel settings as root, and
# deletes the preinstalled tools and every Docker image if the disk is short. So it refuses to run
# anywhere else: only a machine that GitHub throws away after the job may be changed like this. On
# your own computer run make e2e, which needs nothing of it.
set -euo pipefail

say() { echo ">> $*" >&2; }
die() {
  if [ "${GITHUB_ACTIONS:-}" = true ]; then echo "::error title=The runner::$*"; fi
  say "$*"
  exit 1
}

if [ "${GITHUB_ACTIONS:-}" != true ] || [ "${RUNNER_ENVIRONMENT:-}" != github-hosted ]; then
  die "this is no runner of GitHub, and nothing was changed. On your own computer run make e2e"
fi

# The environment took 23 GiB when it was measured, and the first build of the images takes more.
need=37
free() { df --output=avail -B 1G / | tail -n 1 | tr -d ' '; }

# KVM first, as nothing helps without it.
[ -e /dev/kvm ] || die "the runner has no /dev/kvm, so no VM can start"

say "free disk space: $(free) GiB"
# A runner usually has more than enough.
if [ "$(free)" -lt "$need" ]; then
  sudo rm -rf /usr/share/dotnet /usr/share/swift /usr/share/miniconda /usr/local/lib/android \
    /usr/local/.ghcup /usr/local/share/powershell /usr/local/share/chromium /usr/lib/google-cloud-sdk \
    /opt/ghc /opt/hostedtoolcache /opt/microsoft /opt/google /opt/az
  sudo docker system prune --all --force --volumes >/dev/null
  say "free disk space without the preinstalled tools: $(free) GiB"
fi
[ "$(free)" -ge "$need" ] || die "$(free) GiB are free, and the tests need $need"

# The modules of the harness (Modules in internal/harness/hostkit.go, and those of
# localephemeral.go). The runner's kernel has some of them, such as rbd, in a package of its own.
modules=(rbd dm_mod vxlan bridge tun sch_ingress cls_bpf act_gact nf_tables nft_ct nft_meta_bridge loop xfs)
missing=()
for m in "${modules[@]}"; do sudo modprobe --dry-run --quiet "$m" || missing+=("$m"); done
if [ ${#missing[@]} != 0 ]; then
  say "not in the kernel's basic package: ${missing[*]}"
  sudo apt-get update --quiet=2
  sudo DEBIAN_FRONTEND=noninteractive apt-get install --yes --quiet=2 "linux-modules-extra-$(uname -r)"
fi
sudo modprobe --all "${modules[@]}" || die "the kernel $(uname -r) lacks a module that the tests need"

for device in /dev/kvm /dev/net/tun; do
  if [ ! -r "$device" ] || [ ! -w "$device" ]; then sudo chmod 666 "$device"; fi
done

# Five kind nodes with systemd, and their pods, need more than the default of 128 instances.
sudo sysctl --quiet --write fs.inotify.max_user_instances=8192 fs.inotify.max_user_watches=524288

say "$(nproc) processors, $(awk '/^MemAvailable/ { print int($2 / 1048576) }' /proc/meminfo) GiB of memory available"
