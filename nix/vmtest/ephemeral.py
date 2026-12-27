# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# A VM whose only disk is on its own host (https://e2e.ectobase.dev/tests/vms/, "The test of local ephemeral
# disks"): when it keeps what the guest wrote, when it gets a new one, and that no old one
# is left on a host that is alive. No VM is lost twice, or core would wait longer each time.
DISKS = "/var/lib/ectobase/local-ephemeral"
MARKED = [100, 300]  # MiB: one where the image has zeros, and one behind the image
# The counter-check (the same page): cloud-hypervisor's daemon does not see the disks.
UNSEEN = os.environ.get("ECTOBASE_VMTEST_UNSEEN") == "1"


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


def same_run(old, how):
    """The VM was started again on its host, as the same run with the same disk."""
    now = Run(old.name)
    assert now.boot != old.boot, f"{how}: the guest of {old} did not boot again"
    assert (now.epoch, now.instance, now.disk) == (old.epoch, old.instance, old.disk), f"{how}: it was {old}, and is {now}"
    assert marks(old.name) == [old.name] * len(MARKED), f"{how}: the guest's marks are {marks(old.name)}"
    holds(old.host, [now] + [r for r in others if r.host == old.host])
    return now


def used(host):
    hosts[host].succeed(f"sync -f {DISKS}")
    return int(hosts[host].succeed(f"df -B1 --output=used {DISKS} | tail -n 1"))


def power(name, to, state):
    central(f"-n {NS} patch machines.compute.ectobase.dev {name} --type=merge -p '{{\"spec\":{{\"power\":\"{to}\"}}}}'")
    wait(f"{name} to be {state}", 300, lambda: machine(name)["status"]["state"] == state)


@contextmanager
def ceph_frozen():
    """Ceph answers nobody: all processes of the unit ceph-test stand still, which are the
    monitor, the manager and the OSD (and the script that started them). They are not
    stopped, as the script would begin with an empty Ceph. Nothing else is in that unit:
    central, the cell, the registry and the providers have their own."""
    control.succeed("systemctl freeze ceph-test")
    try:
        names = control.succeed("ps -o comm= -p $(paste -sd, /sys/fs/cgroup/system.slice/ceph-test.service/cgroup.procs)").split()
        assert all(any(d in n for n in names) for d in ["ceph-mon", "ceph-mgr", "ceph-osd"]), f"the unit ceph-test has {names}"
        assert control.execute(f"timeout 10 ceph {CEPH} --connect-timeout 5 mon stat")[0] != 0, "Ceph answers though it is frozen"
        print(f"RESULT frozen: {names}", flush=True)
        yield
    finally:
        control.succeed("systemctl thaw ceph-test")
    ceph("mon stat")


def counter_check():
    """Without the chart's mounts the daemon takes the disk for a block device. Then the
    guest's disk has other blocks than its image, or it does not boot at all."""
    drain("hostb", True)
    drained("hostb", True)
    tenant("vm-e", disk="local-ephemeral", size="512Mi")
    running("vm-e", "hosta")
    assert daemon_sees("hosta", os.path.dirname(DISKS)) == [], "hosta's daemon sees the plugin's files"
    uid = run_of("vm-e")[1]["metadata"]["uid"]
    info = json.loads(hosta.succeed(f"curl -sS --fail --unix-socket /var/lib/ectobase-ch/vm/{uid}/api.sock http://localhost/api/v1/vm.info"))
    disk = next(d for d in info["config"]["disks"] if d["id"] == "vol-root")
    assert disk.get("direct"), f"the VMM has the disk {disk}, want it opened as a block device"
    try:
        size = wait("vm-e's guest", 180, lambda: guest("vm-e", "cat /sys/block/vda/queue/logical_block_size", timeout=5))
    except Exception as e:
        print(f"RESULT counter-check: vm-e does not boot: {e}", flush=True)
        return
    assert size != "512", "without the mounts the disk has blocks of 512 bytes too, so check_blocks shows nothing"
    print(f"RESULT counter-check: vm-e boots, and its disk has logical blocks of {size} bytes", flush=True)


if UNSEEN:
    for h in hosts.values():
        h.start()
        h.succeed("mkdir -p /run/systemd/system/machineruntime.service.d && "
                  "printf '[Service]\nBindReadOnlyPaths=\n' >/run/systemd/system/machineruntime.service.d/unseen.conf && systemctl daemon-reload")
install()
apply({"apiVersion": "evpn.ectobase.dev/v1alpha1", "kind": "Network", "metadata": {"namespace": NS, "name": "net"}, "spec": {"cidr": "10.20.0.0/24"}})
IMAGE = control.succeed(sums("/etc/vmtest-guest/disk.raw", "$(($(stat -Lc %s /etc/vmtest-guest/disk.raw) >> 20))")).split()
others = []  # the runs besides vm-e's

if UNSEEN:
    with subtest("Counter-check: cloud-hypervisor's daemon does not see the disks"):
        counter_check()
    raise SystemExit(0)

with subtest("1. vm-e boots from an image of the registry"):
    drain("hostb", True)
    drained("hostb", True)
    tenant("vm-e", disk="local-ephemeral", size="512Mi")
    e = started("vm-e", "hosta")
    assert condition(machine("vm-e"), "DelegationReady")["status"] == "True", machine("vm-e")["status"]
    write_marks("vm-e", "vm-e")
    holds("hosta", [e])

with subtest("2. vm-f, of the same image, starts while Ceph is away, and costs no second image"):
    images = files("hosta", "images")
    assert len(images) == 1 and images[0].endswith(".raw"), f"hosta has the images {images}"
    image = int(hosta.succeed(f"du -B1 {DISKS}/images/{images[0]} | cut -f1"))
    assert image > 16 << 20, f"the image takes {image} bytes only, so this says nothing"
    before = used("hosta")
    with ceph_frozen():
        tenant("vm-f", disk="local-ephemeral", size="512Mi")
        f = started("vm-f", "hosta")
    more = used("hosta") - before
    print(f"RESULT vm-f's disk took {more >> 10} KiB more of the host's file system; the image takes {image >> 10} KiB", flush=True)
    assert more < image / 4, f"vm-f's disk took {more} bytes, and the image has {image}"
    assert files("hosta", "images") == images, f"hosta has the images {files('hosta', 'images')}, and had {images}"
    write_marks("vm-f", "vm-f")
    assert marks("vm-e") == ["vm-e"] * len(MARKED), f"vm-e reads {marks('vm-e')} after vm-f wrote"
    holds("hosta", [e, f])
    others = [f]

with subtest("3. vm-e reboots, and is powered off and on: it keeps its disk"):
    guest("vm-e", "(sleep 1; reboot -f) >/dev/null 2>&1 &")
    wait("vm-e's guest to boot again", 180, lambda: boot("vm-e") != e.boot)
    e = same_run(e, "after a reboot in the guest")
    power("vm-e", "Off", "Stopped")
    assert f"{e.disk}.raw" in files("hosta", "disks"), f"the disk of {e} is gone while it is powered off"
    power("vm-e", "On", "Running")
    wait("vm-e's guest to boot again", 180, lambda: boot("vm-e") != e.boot)
    e = same_run(e, "after it was powered off and on")

with subtest("4. vm-f's process dies: it has a new disk, and the old one is gone"):
    unit = f"ectobase-vm-{f.instance}.service"
    hosta.succeed(f"pid=$(systemctl show -p MainPID --value {unit}) && [ $pid -gt 1 ] && grep -q cloud-hyp /proc/$pid/comm && kill -KILL $pid")
    old, f = f, started("vm-f", "hosta", after=f.epoch)
    assert f.disk != old.disk, f"{f} has the disk of {old}"
    holds("hosta", [e, f])
    delete("vm-f")
    others = []
    holds("hosta", [e])

with subtest("5. hosta is drained: vm-e moves offline and has a new disk"):
    drain("hostb", False)
    drained("hostb", False)
    drain("hosta", True)
    old, e = e, started("vm-e", "hostb", after=e.epoch, planned=True)
    assert e.disk != old.disk and e.boot != old.boot, f"it was {old}, and is {e}"
    drained("hosta", True)
    holds("hosta", [])
    holds("hostb", [e])
    # The next step needs it.
    drain("hosta", False)
    drained("hosta", False)

with subtest("6. hostb is lost with vm-e's disk, which runs on hosta with a new one"):
    write_marks("vm-e", "vm-e")
    # So that the disk is there when the host boots again: nobody promised it to be.
    hostb.succeed(f"sync -f {DISKS}")
    crashed, generation = crash("hostb")
    old, e = e, started("vm-e", "hosta", after=e.epoch)
    print(f"RESULT vm-e ran again {time.monotonic() - crashed:.0f} s after hostb crashed", flush=True)
    assert condition(host_object("hostb"), "Lost")["status"] == "True" and e.disk != old.disk, f"it was {old}, and is {e}; hostb: {condition(host_object('hostb'), 'Lost')}"
    write_marks("vm-e", "vm-e")
    # No provider blocks anything here, so the Fence stays only for the host's word.
    fence = wait("the Fence of vm-e's lost run to say that it waits for hostb", 60, lambda: next(
        (f for f in fences() if condition(f, "HostHealthy")["reason"] == "HostStillLost" and condition(f, "Lifted")["status"] == "True"), None))
    assert fence["metadata"]["name"].startswith(f"vm-e.e{old.epoch}.") and len(fences()) == 1, f"the Fences are {fences()}"
    print(f"RESULT the Fence while hostb is away: {condition(fence, 'Lifted')['message']}", flush=True)

with subtest("6. hostb is back: its plugin begins with empty records and deletes the disk"):
    turn_on("hostb", generation, "step 6")
    holds("hostb", [])
    wait("the Fence to go, now that hostb let go", 120, lambda: not fences())
    # The disk was there at the boot, and it is the plugin that deleted it.
    said = hostb.succeed("journalctl -b -u local-ephemeral-volumeplugin -o cat")
    assert any("that is over" in line and old.disk in line for line in said.splitlines()), f"hostb's plugin does not say that it deleted the disk {old.disk}: {said}"
    records = json.loads(hostb.succeed(f"cat {DISKS}/records.json"))
    assert not records.get("attachments") and records["bootID"] == hostb.succeed("cat /proc/sys/kernel/random/boot_id").strip(), f"hostb's plugin has the records {records}"
    assert files("hostb", "images") == images, f"hostb has the images {files('hostb', 'images')} after its boot, want {images}"
    now = Run("vm-e")
    assert (now.instance, now.disk, now.boot) == (e.instance, e.disk, e.boot) and marks("vm-e") == ["vm-e"] * len(MARKED), f"it was {e}, and is {now}"
    holds("hosta", [e])

with subtest("7. vm-e is deleted: nothing is left but the images"):
    delete("vm-e")
    for host in hosts:
        holds(host, [])
    assert not items("-A ephemeralvolumerecords.local-ephemeral.ectobase.dev"), "the provider has records of deleted volumes"
    kinds = "machineinstances.runtime.ectobase.dev,volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev,fences.runtime.ectobase.dev"
    wait("the grants and Fences to be gone", 120, lambda: not items(f"-A {kinds}") + items(f"-A {kinds}", cell=True))
