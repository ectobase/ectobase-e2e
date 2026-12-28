# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# A VM whose only disk is on its own host, and that host loses its power (https://e2e.ectobase.dev/tests/vms/,
# "The tests of local ephemeral disks"): the VM gets a new disk on the other host, and the host that
# comes back deletes the old one.
install_disks()

with subtest("1. vm-e boots on hostb"):
    drain("hosta", True)
    drained("hosta", True)
    tenant("vm-e", disk="local-ephemeral", size="512Mi")
    e = started("vm-e", "hostb")
    holds("hostb", [e])
    images = files("hostb", "images")
    assert len(images) == 1 and images[0].endswith(".raw"), f"hostb has the images {images}"
    # The next step needs it.
    drain("hosta", False)
    drained("hosta", False)

with subtest("2. hostb is lost with vm-e's disk, which runs on hosta with a new one"):
    write_marks("vm-e", "vm-e")
    # So that the disk is there when the host boots again: nobody promised it to be.
    hostb.succeed(f"sync -f {DISKS}")
    crashed, generation = crash("hostb")
    old, e = e, started("vm-e", "hosta", after=e.epoch)
    print(f"RESULT vm-e ran again {time.monotonic() - crashed:.0f} s after hostb crashed", flush=True)
    assert condition(host_object("hostb"), "Lost")["status"] == "True" and e.disk != old.disk, f"it was {old}, and is {e}; hostb: {condition(host_object('hostb'), 'Lost')}"
    assert files("hosta", "images") == images, f"hosta has the images {files('hosta', 'images')}, and hostb had {images}"
    write_marks("vm-e", "vm-e")
    # No provider blocks anything here, so the Fence stays only for the host's word.
    fence = wait("the Fence of vm-e's lost run to say that it waits for hostb", 60, lambda: next(
        (f for f in fences() if condition(f, "HostHealthy")["reason"] == "HostStillLost" and condition(f, "Lifted")["status"] == "True"), None))
    assert fence["metadata"]["name"].startswith(f"vm-e.e{old.epoch}.") and len(fences()) == 1, f"the Fences are {fences()}"
    print(f"RESULT the Fence while hostb is away: {condition(fence, 'Lifted')['message']}", flush=True)

with subtest("3. hostb is back: its plugin begins with empty records and deletes the disk"):
    turn_on("hostb", generation, "step 3")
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

with subtest("4. vm-e is deleted: nothing is left but the images"):
    nothing_left("vm-e")
