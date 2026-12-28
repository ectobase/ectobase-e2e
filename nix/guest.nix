# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The suite's guest, after provider-cloud-hypervisor's nix/test-guest.nix: a
# UEFI-bootable raw disk (GPT, one ESP with a unified kernel image) whose
# initramfs init reports on the serial port
#   E2E-GUEST-UP                the init started
#   E2E-PWRBTN <event>          the ACPI power button is armed
#   E2E-DHCP <event> <ip>/<n>   udhcpc configured eth0 (bound)
#   E2E-NET-NONE                the machine has no eth0
#   E2E-POWEROFF                the power button was pressed
# and leaves a root shell on ttyS0, which the suite drives through the
# MachineRuntime's console (core passes no user data, so the guest configures
# itself). ttyS0 is the shell's controlling tty, so ^C interrupts a command;
# ls prints no colour codes, and kernel messages stay off the console
# (loglevel=1). udhcpc keeps the lease in the background and logs to
# /tmp/udhcpc.log; only its E2E-DHCP lines go to the console. The disk is
# 128 MiB: the ESP fills 1..63 MiB; from 64 MiB on is the suite's data area
# (zeros).
{ lib, runCommand, go, linuxPackages, makeModulesClosure, makeInitrd, pkgsStatic, writeScript, systemdUkify, util-linux, mtools, dosfstools }:
let
  kernel = linuxPackages.kernel;
  modules = makeModulesClosure {
    kernel = kernel.modules;
    firmware = kernel.modules;
    allowMissing = true;
    # af_packet: udhcpc's raw sockets (built in on some kernels).
    rootModules = [ "virtio_pci" "virtio_blk" "virtio_net" "af_packet" "button" "evdev" ];
  };
  busybox = pkgsStatic.busybox;
  # The live migration benchmark's guest program (cmd/e2e-guest), static, from
  # the standard library alone.
  bench = runCommand "e2e-guest" { nativeBuildInputs = [ go ]; } ''
    cp -r ${lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.intersection (lib.fileset.unions [ ../cmd/e2e-guest ../internal/guestload ])
        (lib.fileset.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) ../.);
    }} src
    chmod -R u+w src
    cd src
    printf 'module github.com/ectobase/ectobase-e2e\ngo 1.27\n' >go.mod
    HOME=$TMPDIR CGO_ENABLED=0 GOPROXY=off go build -trimpath -ldflags="-s -w" -o $out/bin/e2e-guest ./cmd/e2e-guest
  '';
  # udhcpc's script: $interface, $ip, $mask (the prefix length), $mtu. Its
  # output goes to udhcpc's log, so the E2E-DHCP line goes to ttyS0 itself.
  dhcp = writeScript "e2e-dhcp" ''
    #!/bin/sh
    case "$1" in
      deconfig)
        ip -4 addr flush dev "$interface"
        ip link set "$interface" up
        ;;
      bound|renew)
        if ! ip -4 addr show dev "$interface" | grep -q "inet $ip/$mask "; then
          ip -4 addr flush dev "$interface"
          ip addr add "$ip/$mask" dev "$interface"
        fi
        if [ -n "$mtu" ]; then ip link set "$interface" mtu "$mtu"; fi
        # A renewal would print into what somebody does on the console.
        if [ "$1" = bound ]; then echo "E2E-DHCP $1 $ip/$mask" >/dev/ttyS0; fi
        ;;
    esac
    exit 0
  '';
  init = writeScript "init" ''
    #!/bin/sh
    export PATH=/bin:/bench
    # busybox ls colours its output on a tty; the suite parses it.
    export LS_COLORS=none
    mount -t proc proc /proc
    mount -t sysfs sys /sys
    mount -t devtmpfs dev /dev
    mkdir -p /tmp
    for m in virtio_pci virtio_blk virtio_net af_packet button evdev; do modprobe $m 2>/dev/null; done
    exec >/dev/ttyS0 2>&1 </dev/ttyS0
    echo E2E-GUEST-UP
    ip link set lo up
    # The power button first: DHCP may take its 10 s.
    for e in /sys/class/input/input*; do
      if grep -q 'Power Button' "$e/name" 2>/dev/null; then
        ev=$(ls "$e" | grep '^event' | head -1)
        echo "E2E-PWRBTN $ev"
        (dd if=/dev/input/$ev of=/dev/null bs=24 count=1 2>/dev/null && { echo E2E-POWEROFF; sleep 1; poweroff -f; }) &
      fi
    done
    if [ -e /sys/class/net/eth0 ]; then
      ip link set eth0 up
      # Up to 5 discovers 2 s apart, then on in the background (-b).
      udhcpc -i eth0 -s /e2e-dhcp -t 5 -T 2 -A 3 -b >/tmp/udhcpc.log 2>&1
    else
      echo E2E-NET-NONE
    fi
    # setsid -c makes ttyS0 the shell's controlling tty: ^C reaches the
    # foreground command.
    while :; do setsid -c sh; done
  '';
  initrd = makeInitrd {
    contents = [
      { object = init; symlink = "/init"; }
      { object = "${busybox}/bin"; symlink = "/bin"; }
      { object = "${modules}/lib"; symlink = "/lib"; }
      { object = dhcp; symlink = "/e2e-dhcp"; }
      { object = "${bench}/bin"; symlink = "/bench"; }
    ];
  };
in
runCommand "ectobase-e2e-guest" { nativeBuildInputs = [ systemdUkify util-linux mtools dosfstools ]; } ''
  ukify build --linux=${kernel}/bzImage --initrd=${initrd}/initrd \
    --cmdline="console=ttyS0 quiet loglevel=1" --os-release="NAME=ectobase-e2e-guest" --output=uki.efi
  truncate -s 128M disk.raw
  echo 'label: gpt
  start=1MiB, size=62MiB, type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B, name=ESP' | sfdisk disk.raw
  mkfs.vfat -C esp.img $(( 62 * 1024 ))
  mmd -i esp.img ::/EFI ::/EFI/BOOT
  mcopy -i esp.img uki.efi ::/EFI/BOOT/BOOTX64.EFI
  dd if=esp.img of=disk.raw bs=1M seek=1 conv=notrunc
  mkdir -p $out
  cp disk.raw $out/disk.raw
''
