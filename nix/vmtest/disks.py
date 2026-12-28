# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# What the tests of local ephemeral disks share (https://e2e.ectobase.dev/tests/vms/, "The tests of local
# ephemeral disks"), between setup.py and each of them.
DISKS = "/var/lib/ectobase/local-ephemeral"
MARKED = [100, 300]  # MiB: one where the image has zeros, and one behind the image


def install_disks():
    """The installation, the network of the VMs, and the sums of the image for check_new."""
    global IMAGE
    install()
    apply({"apiVersion": "evpn.ectobase.dev/v1alpha1", "kind": "Network", "metadata": {"namespace": NS, "name": "net"}, "spec": {"cidr": "10.20.0.0/24"}})
    IMAGE = control.succeed(sums("/etc/vmtest-guest/disk.raw", "$(($(stat -Lc %s /etc/vmtest-guest/disk.raw) >> 20))")).split()


# --- What the guest has on its disk.

def sums(device, blocks):
    """A shell loop that prints the MD5 sum of each MiB of the device."""
    return f"i=0; while [ $i -lt {blocks} ]; do dd if={device} bs=1M skip=$i count=1 2>/dev/null | md5sum | cut -c1-32; i=$((i+1)); done"


def check_new(name):
    """The guest's disk is the image and zeros behind it: nothing of another disk.

    The firmware may keep its variables in a file of the boot partition, which is the
    image's second to 63rd MiB. So a few of those may differ, and no others."""
    *blocks, behind = guest(name, f"{sums('/dev/vda', len(IMAGE))}; dd if=/dev/vda bs=1M skip={len(IMAGE)} 2>/dev/null | tr -d '\\0' | wc -c", timeout=180).split()
    assert len(blocks) == len(IMAGE), f"{name} read {len(blocks)} MiB of the image's {len(IMAGE)}"
    other = [i for i, (have, want) in enumerate(zip(blocks, IMAGE)) if have != want]
    assert set(other) <= set(range(1, 63)) and len(other) <= 4, f"{name}'s new disk is not the image's in the MiB {other}"
    assert behind == "0", f"{name}'s new disk has {behind} bytes behind the image that are not zero"
    print(f"RESULT {name}'s new disk is the image, but for what the firmware wrote in the MiB {other}, and zeros behind it", flush=True)


def check_blocks(name, host):
    """The daemon sees of the plugin's files what its chart mounts, the disks. So it knows
    that they are files, and the guest's disk has the image's blocks."""
    assert daemon_sees(host, DISKS) == ["disks"], f"{host}'s daemon sees {daemon_sees(host, DISKS)}"
    size = guest(name, "cat /sys/block/vda/queue/logical_block_size")
    assert size == "512", f"{name}'s disk has logical blocks of {size} bytes, and its image is partitioned for 512"
    print(f"RESULT {name}'s disk has logical blocks of {size} bytes", flush=True)


def daemon_sees(host, directory):
    pid = hosts[host].succeed("systemctl show -p MainPID --value machineruntime").strip()
    return hosts[host].succeed(f"nsenter -t {pid} -m ls {directory}").split()


def write_marks(name, text):
    for at in MARKED:
        guest(name, f"echo {text} | dd of=/dev/vda bs=4096 seek={at * 256} count=1 oflag=direct conv=sync,notrunc 2>/dev/null")


def marks(name):
    return guest(name, "; ".join(f"dd if=/dev/vda bs=4096 skip={at * 256} count=1 iflag=direct 2>/dev/null | tr -d '\\0'" for at in MARKED)).split()


# --- One run of a Machine, and what a host has.

class Run:
    def __init__(self, name):
        self.epoch, run = run_of(name)
        self.name, self.host, self.instance = name, run["status"]["host"], run["metadata"]["uid"]
        # Its id at the provider and on the host (core's BackendAttachmentID).
        g = get(f"-n {NS} volumeattachments.runtime.ectobase.dev {name}.e{self.epoch}.root", cell=True)
        self.disk = f"{g['spec']['assignmentRef']['grantUID']}.{g['spec']['epoch']}"
        self.boot = boot(name)

    def __repr__(self):
        return f"{self.name}'s epoch {self.epoch} on {self.host} with the disk {self.disk}"


def boot(name):
    return guest(name, "cat /proc/sys/kernel/random/boot_id")


def files(host, directory):
    return sorted(hosts[host].succeed(f"ls {DISKS}/{directory}").split())


def holds(host, runs):
    """Wait until the host has the disks and the VMs of runs, and no others."""
    def check():
        disks = files(host, "disks")
        units = sorted(hosts[host].succeed("systemctl list-units --all --plain --no-legend 'ectobase-vm-*' | awk '{print $1}'").split())
        want = sorted(f"{r.disk}.raw" for r in runs), sorted(f"ectobase-vm-{r.instance}.service" for r in runs)
        assert (disks, units) == want, f"{host} has {(disks, units)}, want {want}"
        return True
    wait(f"{host} to hold {runs or 'nothing'}", 120, check)


def fences():
    return items("-A fences.runtime.ectobase.dev") + items("-A fences.runtime.ectobase.dev", cell=True)


def started(name, on, after=0, planned=False):
    """The VM runs on the host on, later than epoch after, with a new disk."""
    asked = time.monotonic()
    running(name, on, after, planned=planned)
    r = Run(name)
    print(f"RESULT {r} ran after {time.monotonic() - asked:.0f} s", flush=True)
    check_blocks(name, on)
    check_new(name)
    return r


def nothing_left(name):
    """The Machine is deleted: nothing is left but the images."""
    delete(name)
    for host in hosts:
        holds(host, [])
    assert not items("-A ephemeralvolumerecords.local-ephemeral.ectobase.dev"), "the provider has records of deleted volumes"
    kinds = "machineinstances.runtime.ectobase.dev,volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev,fences.runtime.ectobase.dev"
    wait("the grants and Fences to be gone", 120, lambda: not items(f"-A {kinds}") + items(f"-A {kinds}", cell=True))
