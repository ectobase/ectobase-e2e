# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# What a host's crash does to its VMs, with a real reboot (README.md: what this
# shows and what it cannot). vm-a, the VM under test, writes a journal; hosta,
# where it runs, crashes. From install() on the script only makes and deletes a
# tenant's objects, crashes hosts and turns them on, and reads.
import base64
import hashlib
from contextlib import contextmanager
from datetime import datetime

JOURNAL = 128 << 20  # where the journal starts on the disk, past the guest's image
RECORD = 4096
LENGTH = 64  # MiB: 16384 records, far more than a run writes here (about 13 a second)
CRASHES = 3  # of case 1

# The guest's writer: record i is "<i> <boot id> <hash of record i-1> <hash>",
# written once with O_DIRECT and, once Ceph acknowledged it, told to the witness.
WRITER = """b=$(cat /proc/sys/kernel/random/boot_id); i=0; p=0
while [ ! -e /tmp/stop ]; do
l="$i $b $p"; h=$(echo "$l" | sha256sum); h=${h%% *}
echo "$l $h" | dd of=/dev/vda bs=4096 seek=$((32768+i)) count=1 oflag=direct conv=sync,notrunc 2>/dev/null || exit 1
echo "$l $h"; p=$h; i=$((i+1)); sleep 0.05
done | nc WITNESS PORT
"""


reds = []


@contextmanager
def noted(what):
    """A check that nothing after it depends on: if it fails, the test goes on, and
    is red at its end."""
    try:
        yield
    except Exception as e:
        reds.append(what)
        print(f"RED {what}: {e}", flush=True)


# --- A tenant's objects and guests.

def tenant(name, machine_class="tiny"):
    """A Machine with a boot disk and an interface."""
    apply({"apiVersion": "storage.ectobase.dev/v1alpha1", "kind": "Volume", "metadata": {"namespace": NS, "name": f"{name}-root"},
           "spec": {"volumeClassRef": {"name": "ceph"}, "size": "1Gi", "source": {"image": {"reference": "registry.e2e:5000/e2e/guest:v1"}}}})
    apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "Machine", "metadata": {"namespace": NS, "name": name},
           "spec": {"power": "On", "machineClassRef": {"name": machine_class},
                    "interfaces": [{"name": "net0", "attachment": {"className": "evpn", "ref": {"apiGroup": "evpn.ectobase.dev", "kind": "Network", "name": "net"}}}],
                    "volumes": [{"name": "root", "volumeRef": {"name": f"{name}-root"}}]}})


def delete(name):
    central(f"-n {NS} delete machines.compute.ectobase.dev {name} --timeout=300s", timeout=310)
    central(f"-n {NS} delete volumes.storage.ectobase.dev {name}-root --timeout=300s", timeout=310)


def machine(name):
    return get(f"-n {NS} machines.compute.ectobase.dev {name}")


def run_of(name):
    """The present run of the Machine: its epoch, its MachineInstance, and whether
    the cell runs it. A delegated Machine has one MachineInstance in central, the
    assignment; its runs are the cell's own, at the epoch that the cell has on
    record."""
    s = machine(name).get("status", {})
    epoch, in_cell = s.get("epoch", 0), bool(s.get("delegatedUpToEpoch"))
    if in_cell:
        assignment = get(f"-n {NS} machineinstances.runtime.ectobase.dev {name}.e{epoch}", cell=True) or {}
        epoch = assignment.get("status", {}).get("execution", {}).get("epoch", 0)
    return epoch, get(f"-n {NS} machineinstances.runtime.ectobase.dev {name}.e{epoch}", in_cell), in_cell


def running(name, on, after=0, timeout=600):
    """Wait for a run of the Machine later than epoch after; it must be on host on.
    Returns its epoch. The run itself says that it runs: the Machine's state is the
    last run's for a moment after its epoch went up."""
    def check():
        s = machine(name).get("status", {})
        epoch, run, in_cell = run_of(name)
        if epoch <= after or s.get("state") != "Running" or (in_cell and s.get("executionEpoch") != epoch):
            return None
        return (epoch, run) if run and run.get("status", {}).get("state") == "Running" else None
    try:
        epoch, run = wait(f"{name} to run after epoch {after}", timeout, check, every=0.5)
    except Exception:
        kinds = "machineinstances.runtime.ectobase.dev,volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev"
        why = {"machine": machine(name), "central": items(f"-n {NS} {kinds}"), "cell": items(f"-n {NS} {kinds}", cell=True), "hosts": items("hosts.runtime.ectobase.dev", cell=True)}
        print(f"RESULT why {name} does not run: {json.dumps(why)}", flush=True)
        raise
    assert run["status"]["host"] == on, f"{name} runs on {run['status']['host']}, want {on}"
    return epoch


def guest(name, script, timeout=60):
    """A command's output on the serial console of the Machine's present run."""
    epoch, run, _ = run_of(name)
    command = (f"PATH=$PATH:/usr/local/bin; e2e-console --id {run['metadata']['uid']} --machine-id {run['spec']['machineRef']['uid']}"
               f" --epoch {epoch} --timeout {timeout}s -- {shlex.quote(script)}")
    for _ in range(30):
        rc, out = hosts[run["status"]["host"]].execute(command)
        if rc != 254:  # nothing was typed yet
            break
        time.sleep(1)
    assert rc == 0, f"{name}: {script!r} ended with {rc}: {out}"
    return out.replace("\r", "").strip()


def address(name):
    return wait(f"{name}'s address", 60, lambda: guest(name, "ip -4 -o addr show eth0 | awk '{print $4}' | cut -d/ -f1"))


# --- One run of a Machine: what it holds on its host and at Ceph.

class Run:
    def __init__(self, name):
        self.epoch, run, in_cell = run_of(name)
        self.name, self.host, self.instance = name, run["status"]["host"], run["metadata"]["uid"]
        self.objects = f"{name}.e{self.epoch}"
        self.image = f"ectobase/{get(f'-n {NS} volumes.storage.ectobase.dev {name}-root')['metadata']['uid']}/disk"
        # The ids that the providers and the host have for the grants: a grant's
        # UID, or for a run of the cell's own the UID of central's grant and the
        # run's epoch (core's BackendAttachmentID).
        def grant(kind, child):
            g = get(f"-n {NS} {kind}.runtime.ectobase.dev {self.objects}.{child}", in_cell)
            return f"{g['spec']['assignmentRef']['grantUID']}.{self.epoch}" if in_cell else g["metadata"]["uid"]
        self.disk, self.nic = grant("volumeattachments", "root"), grant("networkattachments", "net0")
        user = [u for u in users() if u["entity"].startswith(f"client.ecto-{self.disk}.")]
        assert len(user) == 1, f"{name} has the users {user}"
        self.user, self.key = user[0]["entity"], user[0]["key"]
        # Its own client address: "allow r network <address>/32" (provider-ceph).
        self.address = user[0]["caps"]["mon"].split("network ")[1].split("/")[0]


def users():
    return [u for u in json.loads(ceph("auth ls -f json"))["auth_dump"] if u["entity"].startswith("client.ecto-")]


def blocked(epoch=""):
    """The blocklist of the OSD map (of the latest one)."""
    m = json.loads(ceph(f"osd dump {epoch} -f json"))
    return set(m["blocklist"]) | set(m.get("range_blocklist", {})), m


def login(run):
    """What Ceph says to somebody who logs in with the run's key now."""
    control.succeed(f"umask 077; printf '[{run.user}]\\nkey = {run.key}\\n' >/tmp/key")
    return control.execute(f"ceph -c /var/lib/ceph-test/ceph.conf --name {run.user} --keyring /tmp/key --connect-timeout 10 mon stat 2>&1")[1]


def storage_address(host):
    return get(f"hosts.runtime.ectobase.dev {host}", cell=True)["status"]["addresses"][0]


def data_prefix(run):
    return json.loads(control.succeed(f"rbd {CEPH} info {run.image} --format json"))["block_name_prefix"]


def write_from(host, user, key, client, run):
    """Try, on the host, to write an object of the run's image with a key: the
    command's status, what it said, and whether the object is there. It is past
    the image's end, so no guest sees it. The client states the address client, as
    the host's kernel would: librados states the one that the first monitor sees,
    so the connection to the monitor (port 3300) comes from it, and the one to the
    OSD from the host's own."""
    h, (pool, ns, _) = hosts[host], run.image.split("/")
    obj = data_prefix(run) + ".ffffffffffffffff"
    conf = control.succeed("grep -E 'fsid|mon_host' /var/lib/ceph-test/ceph.conf")
    h.succeed(f"umask 077; printf '[global]\n%s\n' {shlex.quote(conf)} >/tmp/probe.conf; printf '[{user}]\nkey = {key}\n' >/tmp/probe.key; echo probe >/tmp/probe")
    control.succeed(f"ip route add {client}/32 via {storage_address(host)}")
    h.succeed(f"ip addr add {client}/32 dev lo && ip route add 192.168.1.1 dev eth1 src {client} table 77"
              " && ip rule add to 192.168.1.1 ipproto tcp dport 3300 table 77")
    rc, out = h.execute(f"timeout 60 rados -c /tmp/probe.conf --name {user} --keyring /tmp/probe.key -p {pool} -N {ns} put {obj} /tmp/probe 2>&1")
    h.succeed(f"ip rule del table 77 && ip route flush table 77 && ip addr del {client}/32 dev lo && rm /tmp/probe.conf /tmp/probe.key /tmp/probe")
    control.succeed(f"ip route del {client}/32")
    return rc, out.strip(), obj in control.succeed(f"rados {CEPH} -p {pool} -N {ns} ls").split()


def kept_without_access(run, now):
    """A KNOWN GAP, of Machines that central runs (case 3 is the other kind, and must
    not use this). It goes with provider-ceph's planned rule, which ends a block
    without anybody's word and deletes the user first; then neither may be left.

    Two things of a run whose host was lost stay at Ceph: its block, and its cephx
    user. The host's word would end the user, but has no way to the provider once
    central let the grant go. The user can do no harm: it has the caps that
    provider-ceph names (rbdconn.ExcludedCaps), which reach no data, and a write with
    its key from its host is refused."""
    pool, ns, _ = run.image.split("/")
    user, live = (next(u for u in users() if u["entity"] == r.user) for r in (run, now))
    ip, header = storage_address(run.host), data_prefix(run).replace("rbd_data", "rbd_header")
    want = {"mon": f"allow r network {run.address}/32",
            "osd": f"allow pool={pool} namespace={ns} object_prefix {header} class rbd get_size network {ip}/32"}
    assert user["caps"] == want, f"{run.user} has the caps {user['caps']}, want {want}"
    assert f"{run.address}:0/0" in blocked()[0], f"{run.address} is not blocked"
    # The counter-check: the same write from the same host, by a user with the caps
    # of the run that is alive, for this host and an address that is not blocked.
    probe = "240.0.0.9"
    mon = live["caps"]["mon"].replace(now.address, probe)
    osd = live["caps"]["osd"].replace(f"network {storage_address(now.host)}/32", f"network {ip}/32")
    ceph(f"auth get-or-create client.probe mon {shlex.quote(mon)} osd {shlex.quote(osd)}")
    rc, out, written = write_from(run.host, "client.probe", ceph("auth get-key client.probe").strip(), probe, run)
    ceph("auth rm client.probe")
    assert rc == 0 and written, f"a live run's caps cannot write either, so this check says nothing: {rc}, {out}"
    control.succeed(f"rados {CEPH} -p {pool} -N {ns} rm {data_prefix(run)}.ffffffffffffffff")
    # 124 is no answer within a minute, which is no refusal.
    rc, out, written = write_from(run.host, run.user, run.key, run.address, run)
    assert rc not in (0, 124) and not written, f"a write with {run.user}'s key was not refused: {rc}, {out}"
    print(f"RESULT known gap, {run.name}'s epoch {run.epoch}, whose host was lost: Ceph keeps the block of {run.address} and the user {run.user},"
          f" which reaches no data; a write with its key from {run.host} was refused: {out}", flush=True)


# --- The journal.

def start_journal(name, witness, port):
    """Start writing at the journal's first record, over whatever an earlier run
    wrote there; the witness, another VM, keeps the last record it was told of."""
    guest(witness, f"rm -f /tmp/r{port}; (setsid nc -l -p {port} >/tmp/r{port} 2>/dev/null &)")
    guest(name, f"dd if=/dev/zero of=/dev/vda bs=1M seek={JOURNAL >> 20} count={LENGTH} oflag=direct conv=notrunc 2>/dev/null")
    script = base64.b64encode(WRITER.replace("WITNESS", address(witness)).replace("PORT", str(port)).encode()).decode()
    guest(name, f"rm -f /tmp/stop; echo {script} | base64 -d >/tmp/w.sh; (setsid sh /tmp/w.sh </dev/null >/dev/null 2>&1 &)")
    wait(f"{name}'s journal to grow", 60, lambda: int(guest(witness, f"wc -l </tmp/r{port}")) > 50)


def check_journal(run, witness, port, boot):
    """The disk, read from Ceph past every host, holds one unbroken chain of
    records of the guest's boot, up to the last one that the witness was told of
    or later, and nothing of another boot. Returns how many."""
    last = guest(witness, f"tail -n 1 /tmp/r{port}")
    control.succeed(f"rm -f /tmp/disk && rbd {CEPH} --no-progress export {run.image} /tmp/disk")
    raw = base64.b64decode(control.succeed(f"dd if=/tmp/disk bs=1M skip={JOURNAL >> 20} count={LENGTH} 2>/dev/null | gzip -c | base64 -w0 && rm /tmp/disk"))
    import gzip
    raw = gzip.decompress(raw)
    n, before, seen = 0, "0", False
    while text := raw[n * RECORD:(n + 1) * RECORD].rstrip(b"\0").decode():
        line, own = text.rstrip("\n").rsplit(" ", 1)
        assert line == f"{n} {boot} {before}", f"record {n} is {text!r}, want one of boot {boot} after {before}"
        assert own == hashlib.sha256((line + "\n").encode()).hexdigest(), f"record {n} is damaged: {text!r}"
        seen = seen or text.rstrip("\n") == last
        n, before = n + 1, own
    assert seen, f"the disk ends with record {n - 1}, but Ceph had acknowledged {last!r}"
    assert not raw[n * RECORD:].strip(b"\0"), f"something follows record {n - 1}"
    return n


# --- What must be left of ended runs: nothing but their blocks.

def host_holds(host, runs):
    """The host's mappings, devices, taps, processes and records are those of
    runs, all of them, and no others. (The computelet's journal is a history, and
    is not looked at.)"""
    h = hosts[host]

    def of(command):
        return sorted(h.succeed(command).split())
    want = {
        "krbd clients": (sorted(r.address for r in runs), of("cat /sys/bus/rbd/devices/*/client_addr 2>/dev/null | cut -d: -f1 || true")),
        "dm devices": (sorted(f"ectobase-{r.disk}" for r in runs), of("dmsetup ls | grep -o '^ectobase-[^[:space:]]*' || true")),
        "VM units": (sorted(f"ectobase-vm-{r.instance}.service" for r in runs), of("systemctl list-units --all --plain --no-legend 'ectobase-vm-*' | awk '{print $1}'")),
        "VM directories": (sorted(r.instance for r in runs), of("ls /var/lib/ectobase-ch/vm")),
        "hypervisors": (len(runs), len(of("pgrep '^cloud-hyp' || true"))),
        "taps": (len(runs), len(of("ls /sys/class/net | grep '^ecto' || true"))),
    }
    for what, (expected, found) in want.items():
        assert found == expected, f"{host}'s {what}: {found}, want {expected}"
    return True


def nothing_left(host, ended, fenced=()):
    """No record of an ended run is on the host, in the APIs or at Ceph. Central
    keeps the Fence of a run whose host was lost, fenced, until its Machine goes,
    and Ceph its user (kept_without_access, a known gap). A cell keeps neither.

    By design a provider notes the ids that it must never start again: the Ceph
    plugin and evpn until the host's next boot, cloud-hypervisor for good. That is
    all they may have: those of the latest ended run in the first two, and nothing
    but the mark in any."""
    for state in ["ectobase-ch", "ectobase/ceph-volumeplugin", "ectobase-evpn"]:
        found = hosts[host].succeed(f"cd /var/lib/{state} && find . -type f ! -name node.json -exec cat {{}} +; find . -name '*-*'")
        node = json.loads(hosts[host].succeed(f"cat /var/lib/{state}/node.json"))
        marks = json.dumps([node.pop("released", None), [s.pop("releasedIDs", None) for s in (node.get("subjects") or {}).values()]])
        for r in ended:
            for uid in (r.instance, r.disk, r.nic):
                assert uid not in found and uid not in json.dumps(node), f"{host}'s {state} still has {uid} of {r.name}'s epoch {r.epoch}: {node}"
                assert uid not in marks or r is ended[-1] or state == "ectobase-ch", f"{host}'s {state} has the mark of {r.name}'s epoch {r.epoch} from an earlier boot: {marks}"
    kinds = "machineinstances.runtime.ectobase.dev,volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev"
    for cell in (False, True):
        left = [n for n in (o["metadata"]["name"] for o in items(f"-A {kinds}", cell))
                if any(n == r.objects or n.startswith(r.objects + ".") for r in ended)]
        fences = [o["metadata"]["name"] for o in items("-A fences.runtime.ectobase.dev", cell)]
        want = [] if cell else [r.objects for r in fenced]
        assert not left and fences == want, f"{'the cell' if cell else 'central'} has {left} and the Fences {fences}, want {want}"
    kept = {r.user for r in ended} & {u["entity"] for u in users()}
    assert kept == {r.user for r in fenced}, f"Ceph has the users {kept} of ended runs, want those of {[r.epoch for r in fenced]}"
    return True


def ended_for_good(ended, now):
    """At Ceph: the image is the present run's alone, the ended runs are blocked,
    each by one entry, and nobody else is."""
    status = json.loads(control.succeed(f"rbd {CEPH} status {now.image} --format json"))
    locks = json.loads(control.succeed(f"rbd {CEPH} lock ls {now.image} --format json"))
    clients = [w["address"] for w in status["watchers"]] + [l["address"] for l in locks]
    assert clients and all(c.split(":")[0] == now.address for c in clients), f"the image has the clients {clients}, want {now.address}'s"
    want = {f"{r.address}:0/0" for r in ended}
    entries, _ = blocked()
    assert len(want) == len(ended) and entries == want, f"the blocklist has {entries}, want {want}"


def blocked_before(old, new):
    """The old run's OPEN session is what the block is for: the first OSD map
    that has it is older than the new run's key, without which nobody opens the
    disk. (A key carries the time at which it was made.)"""
    _, m = blocked()
    epoch = m["epoch"]
    while f"{old.address}:0/0" in blocked(epoch - 1)[0]:
        epoch -= 1
    at = datetime.strptime(blocked(epoch)[1]["modified"], "%Y-%m-%dT%H:%M:%S.%f%z").timestamp()
    raw = base64.b64decode(new.key)
    made = int.from_bytes(raw[2:6], "little") + int.from_bytes(raw[6:10], "little") / 1e9
    assert at < made, f"epoch {old.epoch}'s client was blocked at {at}, after epoch {new.epoch} got its key at {made}"
    return made - at


def list_left(when):
    """Print what Ceph and evpn hold now, ended runs' and present ones' alike."""
    sessions = ceph("tell 'mon.*' sessions 2>/dev/null")
    known = {r.user: r.objects for r in ended}
    print(f"RESULT left {when}: {len(blocked()[0])} blocks; users {[u['entity'] for u in users()]};"
          f" monitor sessions of ended runs {[n for u, n in known.items() if u.removeprefix('client.') in sessions]}", flush=True)
    records = control.succeed("ectobase-ceph-volumeprovider fence list --ceph-conf=/etc/ceph/ceph.conf --ceph-keyring=/etc/ceph/keyring --ceph-user=ectobase --ceph-pool=ectobase 2>&1").strip()
    print(f"RESULT left {when}, the Ceph provider's fence records:\n{records}", flush=True)
    for kind in ["networkleases", "networkaddressclaims", "fabricsubjects"]:
        print(f"RESULT left {when}, evpn's {kind}: {[o['metadata']['name'] for o in items(f'-A {kind}.evpn.ectobase.dev')]}", flush=True)


def host_object(name):
    return get(f"hosts.runtime.ectobase.dev {name}", cell=True)


install()
apply({"apiVersion": "evpn.ectobase.dev/v1alpha1", "kind": "Network", "metadata": {"namespace": NS, "name": "net"}, "spec": {"cidr": "10.20.0.0/24"}})

# A host has room for two. The witness and another tenant's VM fill hostb, so that
# vm-a runs on hosta, and has nowhere else to go until the other VM is deleted.
with subtest("vm-a on hosta, the witness and another VM on hostb"):
    apply_drain = f"kubectl --kubeconfig={CELL_ADMIN} patch hosts.runtime.ectobase.dev hosta --type=merge -p "
    control.succeed(apply_drain + "'{\"spec\":{\"drain\":true}}'")
    for name in ["witness", "other"]:
        tenant(name)
    for name in ["witness", "other"]:
        running(name, "hostb")
    control.succeed(apply_drain + "'{\"spec\":{\"drain\":false}}'")
    tenant("vm-a")
    running("vm-a", "hosta")
    ip, witness_boot = address("vm-a"), guest("witness", "cat /proc/sys/kernel/random/boot_id")
    port, ended, now = 9000, [], Run("vm-a")
    boot = guest("vm-a", "cat /proc/sys/kernel/random/boot_id")
    start_journal("vm-a", "witness", port)
    host_holds("hosta", [now])
    assert blocked()[0] == set(), f"the blocklist has {blocked()[0]} before any crash"


def recovered(on, crashed_at, how):
    """The VM under test runs again on host on, by itself, with all that the crashed
    run was told is written; the crashed run's access is over. The new run writes on."""
    global port, now, boot
    old, old_boot = now, boot
    epoch = running(old.name, on, after=old.epoch)
    took = time.monotonic() - crashed_at
    assert epoch == old.epoch + 1, f"{old.name} went from epoch {old.epoch} to {epoch}"
    now, boot = Run(old.name), guest(old.name, "cat /proc/sys/kernel/random/boot_id")
    assert boot != old_boot
    records = check_journal(old, "witness", port, old_boot)
    before = blocked_before(old, now)
    ended.append(old)
    ended_for_good(ended, now)
    # The old KEY: nobody logs in with it any more. This says nothing about a
    # session that was open, which only the block ends (blocked_before).
    # A lost host's user is another matter: see the cases.
    if on == old.host:
        wait("the old run's user to be gone", 300, lambda: old.user not in {u["entity"] for u in users()})
        assert "error connecting to the cluster" in login(old), f"the old key still logs in: {login(old)}"
    assert "access denied" in login(now), f"the present key does not log in, so this check says nothing: {login(now)}"
    # The network: the same address, reached from a VM that never stopped.
    assert address(now.name) == ip
    wait(f"the witness to reach {now.name}", 60, lambda: guest("witness", f"ping -c 3 -W 2 {ip} >/dev/null && echo yes"))
    assert guest("witness", "cat /proc/sys/kernel/random/boot_id") == witness_boot and machine("witness")["status"]["epoch"] == 1
    print(f"RESULT {how}: {now.name} ran again {took:.0f} s after the crash, at epoch {now.epoch} on {on}; {records} records intact;"
          f" the old client was blocked {before:.1f} s before the new run got its key; {len(ended)} blocks", flush=True)
    port += 1
    start_journal(now.name, "witness", port)


def last_run_is_whole():
    """The present run stops writing: its records are whole, and no earlier run's is
    among them. The witness ran all the time."""
    guest(now.name, "touch /tmp/stop; sleep 1")
    print(f"RESULT {now.name}'s last run wrote {check_journal(now, 'witness', port, boot)} records", flush=True)
    ended_for_good(ended, now)
    assert guest("witness", "cat /proc/sys/kernel/random/boot_id") == witness_boot and machine("witness")["status"]["epoch"] == 1


def crash(name):
    """Pull the host's plug. What it had not synced is gone."""
    generation = host_object(name)["status"]["hostGeneration"]["name"]
    at = time.monotonic()
    hosts[name].crash()
    return at, generation


def moves(how):
    """hosta crashes and stays away until it counts as lost; the VM under test moves
    to hostb. Returns the host generation that is over."""
    crashed, generation = crash("hosta")
    wait("hosta to be declared lost", 40 + GRACE + 120, lambda: condition(host_object("hosta"), "Lost")["status"] == "True")
    print(f"RESULT {how}: hosta was declared lost {time.monotonic() - crashed:.0f} s after the crash", flush=True)
    recovered("hostb", crashed, how)
    return generation


def comes_back(how, generation):
    """hosta is turned on again. It returns by itself and starts nothing old."""
    started = time.monotonic()
    hosta.start()

    def returned():
        h = host_object("hosta")
        return h if condition(h, "Lost")["status"] == "False" and condition(h, "Ready")["status"] == "True" else None
    h = wait("hosta to return", 600, returned)
    assert condition(h, "Lost")["reason"] == "HostReturned" and h["status"]["hostGeneration"]["name"] != generation, h["status"]
    print(f"RESULT {how}: hosta returned {time.monotonic() - started:.0f} s after its start", flush=True)
    host_holds("hosta", [])


for i in range(1, CRASHES + 1):
    with subtest(f"case 1, crash {i}: the host is back at once"):
        crashed, generation = crash("hosta")
        hosta.start()
        hosta.wait_for_unit("computelet.service")
        back = time.monotonic() - crashed
        recovered("hosta", crashed, f"case 1, crash {i}")
        h = host_object("hosta")
        assert h["status"]["hostGeneration"]["name"] != generation
        # What this case is about is a host that nobody gave up on: with a Lost
        # condition it took case 2's way (a machine too slow for the grace period?).
        print(f"RESULT case 1, crash {i}: the host was back {back:.0f} s after the crash; it counts as lost after {40 + GRACE} s", flush=True)
        assert condition(h, "Lost")["status"] == "", f"hosta was declared lost: {condition(h, 'Lost')}"
        wait("hosta to hold the new run only", 120, lambda: host_holds("hosta", [now]))
        wait("nothing to be left of the ended runs", 300, lambda: nothing_left("hosta", ended))

with subtest("case 2: the host stays away, and vm-a moves"):
    delete("other")
    assert len(blocked()[0]) == CRASHES, f"a deleted VM's client was blocked: {blocked()[0]}"
    generation = moves("case 2")

with subtest("case 2: the host comes back"):
    comes_back("case 2", generation)
    with noted("case 2: nothing but the known gap is left"):
        wait("nothing to be left of the ended runs", 300, lambda: nothing_left("hosta", ended, fenced=ended[-1:]))
    with noted("case 2: the kept user reaches no data"):
        kept_without_access(ended[-1], now)
    assert run_of("vm-a")[0] == now.epoch, "vm-a moved again"
    list_left("after four crashes")
    with noted("case 2: the returned host takes a new VM once its quarantine is over"):
        # The only room is on hosta. It was lost, so it is out of service for a while.
        until = datetime.fromisoformat(host_object("hosta")["status"]["quarantineUntil"])
        tenant("new")
        time.sleep(20)
        said = {"Host": host_object("hosta")["status"], "ComputeCell": get("computecells cell-a")["status"], "Machine": machine("new").get("status")}
        print(f"RESULT case 2: what tells of hosta's quarantine: {json.dumps(said)}", flush=True)
        running("new", "hosta")
        started = datetime.now(until.tzinfo)
        assert started > until, f"hosta took a new VM at {started}, in its quarantine until {until}"
        print(f"RESULT case 2: a new VM ran on hosta {(started - until).total_seconds():.0f} s after its quarantine", flush=True)
        new = address("new")
        wait("the witness to reach the new VM", 60, lambda: guest("witness", f"ping -c 3 -W 2 {new} >/dev/null && echo yes"))
        host_holds("hosta", [Run("new")])

with subtest("vm-a's last records are whole; what its lost run left goes with it"):
    with noted("vm-a's last records"):
        last_run_is_whole()
    # hostb is full, so vm-d gets the room on hosta, and later the one that vm-a leaves.
    delete("new")
    tenant("vm-d", "tiny-delegated")
    running("vm-d", "hosta")
    delete("vm-a")
    with noted("the deleted vm-a's lost run"):
        wait("nothing to be left of vm-a's ended runs", 300, lambda: nothing_left("hosta", ended))
        assert "error connecting to the cluster" in login(ended[-1]), f"the lost host's key still logs in: {login(ended[-1])}"

with subtest("case 3: as case 2, for a Machine that its cell recovers"):
    m = machine("vm-d")
    assert condition(m, "DelegationReady")["status"] == "True", m["status"]
    now, ip, port = Run("vm-d"), address("vm-d"), port + 1
    boot = guest("vm-d", "cat /proc/sys/kernel/random/boot_id")
    start_journal("vm-d", "witness", port)
    host_holds("hosta", [now])
    ended_for_good(ended, now)
    generation = moves("case 3")
    lost = ended[-1]
    assert machine("vm-d")["status"]["epoch"] == m["status"]["epoch"], "central gave vm-d a new range of epochs: the cell did not recover it"
    grant = get(f"-n {NS} volumeattachments.runtime.ectobase.dev {lost.objects}.root", cell=True)
    print(f"RESULT case 3: while hosta is away, Ceph {'keeps' if lost.user in {u['entity'] for u in users()} else 'does not keep'} the lost run's user {lost.user};"
          f" the cell's grant: {grant and {'finalizers': grant['metadata'].get('finalizers'), 'deleted': grant['metadata'].get('deletionTimestamp'), 'conditions': grant['status'].get('conditions')}}", flush=True)

with subtest("case 3: the host comes back, and its word ends the lost run's user"):
    comes_back("case 3", generation)
    back = time.monotonic()
    # No exception here (kept_without_access): the cell keeps the lost run's grant
    # until its host let go, so the provider is to hear of it.
    with noted("case 3: the lost run's user goes"):
        wait("the lost run's user to be gone", 300, lambda: lost.user not in {u["entity"] for u in users()})
        print(f"RESULT case 3: the lost run's user was gone at most {time.monotonic() - back:.0f} s after hosta was Ready", flush=True)
        assert "error connecting to the cluster" in login(lost), f"the lost host's key still logs in: {login(lost)}"
    with noted("case 3: nothing but the block is left"):
        wait("nothing to be left of the ended runs", 300, lambda: nothing_left("hosta", ended))
        host_holds("hosta", [])
    assert run_of("vm-d")[0] == now.epoch, "vm-d moved again"
    with noted("vm-d's last records, and the ended runs' blocks"):
        last_run_is_whole()
    list_left("after case 3")

with subtest("the tenants delete their VMs: only the ended runs' blocks stay"):
    for name in ["vm-d", "witness"]:
        delete(name)
    with noted("the end: nothing but the blocks is left"):
        wait("nothing to be left of the ended runs", 300, lambda: nothing_left("hosta", ended))
        for name in hosts:
            wait(f"{name} to hold nothing", 120, lambda: host_holds(name, []))
    list_left("after the VMs are deleted")
    assert not users(), f"Ceph still has the users {[u['entity'] for u in users()]}"
    entries, _ = blocked()
    assert entries == {f"{r.address}:0/0" for r in ended}, f"the blocklist has {entries}"

assert not reds, f"red: {reds}"
