# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# A VM whose only disk is on its own host (https://e2e.ectobase.dev/tests/vms/, "The tests of local ephemeral
# disks"): when it keeps what the guest wrote, when it gets a new one, and that no old one
# is left. ephemeral-loss.py has the loss of the host. No VM is lost twice, or core would wait
# longer each time.
# The counter-check (the same page): cloud-hypervisor's daemon does not see the disks.
UNSEEN = os.environ.get("ECTOBASE_VMTEST_UNSEEN") == "1"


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
install_disks()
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

with subtest("6. vm-e is deleted: nothing is left but the images"):
    nothing_left("vm-e")
