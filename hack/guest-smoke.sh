#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/guest-smoke.sh GUEST_DIR: boots the suite's guest (GUEST_DIR/disk.raw,
# nix build .#guest) in cloud-hypervisor as the calling user, without a
# network, and checks that its init reports on the serial port. The VM and
# the disk copy go at the end, also on failure. Needs /dev/kvm read-write
# and E2E_CH_FIRMWARE (the dev shell).
set -euo pipefail
guest=${1:?usage: hack/guest-smoke.sh GUEST_DIR}
firmware=${E2E_CH_FIRMWARE:?run inside nix develop}
tmp=$(mktemp -d)
pid=
# shellcheck disable=SC2329 # trap calls it
cleanup() {
  if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT

cp "$guest/disk.raw" "$tmp/disk.raw"
chmod u+w "$tmp/disk.raw"
cloud-hypervisor --firmware "$firmware" --disk path="$tmp/disk.raw",image_type=raw \
  --cpus boot=1 --memory size=512M --serial file="$tmp/serial.log" --console off \
  >"$tmp/ch.log" 2>&1 &
pid=$!
for _ in $(seq 60); do
  if grep -q E2E-NET-NONE "$tmp/serial.log" 2>/dev/null; then
    grep -q E2E-GUEST-UP "$tmp/serial.log" || { echo "guest-smoke: no E2E-GUEST-UP" >&2; exit 1; }
    grep -q E2E-PWRBTN "$tmp/serial.log" || { echo "guest-smoke: the power button is not armed" >&2; exit 1; }
    echo "guest-smoke: ok ($(grep -c '^E2E-' "$tmp/serial.log") E2E lines)"
    exit 0
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "guest-smoke: cloud-hypervisor exited:" >&2
    cat "$tmp/ch.log" "$tmp/serial.log" >&2 || true
    exit 1
  fi
  sleep 1
done
echo "guest-smoke: the guest did not report within 60 s; its serial port:" >&2
cat "$tmp/serial.log" >&2 || true
exit 1
