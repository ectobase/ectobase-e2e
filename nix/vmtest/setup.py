# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The installation, and what the tests share, prepended to each of them. It does what the
# kind suite's harness does (internal/harness/charts.go, cells.go, ceph.go), on the
# machines of default.nix.
# After install() nothing of ectobase is touched any more, only tenants' objects
# are made: whatever recovers does so by itself.
import json
import os
import shlex
import time
from contextlib import contextmanager

hosts = {"hosta": hosta, "hostb": hostb}
NS = "e2e"
CEPH = "-c /var/lib/ceph-test/ceph.conf -k /var/lib/ceph-test/ceph.client.admin.keyring"
CELL_ADMIN = "/srv/pki/cell/admin.kubeconfig"


def central(args, timeout=60):
    return control.succeed(f"kubectl {args}", timeout=timeout)


def get(what, cell=False):
    """An object, or a list of them, of central or of the cell; None if there is none."""
    kubeconfig = f"--kubeconfig={CELL_ADMIN}" if cell else ""
    out = control.succeed(f"kubectl {kubeconfig} get {what} -o json --ignore-not-found")
    return json.loads(out) if out.strip() else None


def items(what, cell=False):
    return (get(what, cell) or {"items": []})["items"]


def apply(obj, cell=False):
    kubeconfig = f"--kubeconfig={CELL_ADMIN}" if cell else ""
    control.succeed(f"printf %s {shlex.quote(json.dumps(obj))} | kubectl {kubeconfig} apply -f -")


def condition(obj, name):
    for c in (obj or {}).get("status", {}).get("conditions", []):
        if c["type"] == name:
            return c
    return {"status": "", "reason": "", "message": ""}


def wait(what, timeout, check, every=1.0):
    """Wait until check returns something true, and return that. check may raise."""
    start, last = time.monotonic(), None
    while True:
        try:
            if last := check():
                return last
        except Exception as e:
            last = e
        if time.monotonic() - start > timeout:
            raise Exception(f"waited {timeout} s for {what}; last: {last!r}")
        time.sleep(every)


def ceph(args):
    return control.succeed(f"ceph {CEPH} {args}")


def identity(name):
    """Give the unit that runs as the ServiceAccount name its files, as a pod gets them."""
    ns = wait(f"the ServiceAccount {name}", 60, lambda: next((s["metadata"]["namespace"] for s in items("serviceaccounts -A") if s["metadata"]["name"] == name), None))
    control.succeed(f"mkdir -p /srv/sa/{name} && cd /srv/sa/{name} && cp /srv/pki/kube/ca.crt . && printf %s {ns} >namespace && "
                    f"kubectl -n {ns} create token {name} --duration=24h | tr -d '\n' >token")


def install_ceph():
    """The provider's user (internal/harness/ceph.go) and the guest's disk in the registry."""
    control.wait_for_file("/var/lib/ceph-test/ready", timeout=600)
    control.succeed("mkdir -p /etc/ceph")
    ceph("mon set auth_allowed_ciphers aes256k,aes")
    ceph("config set mon mon_auth_allow_insecure_key true")
    ceph("auth get-or-create client.ectobase mon 'allow *' osd 'profile rbd pool=ectobase' mgr 'profile rbd pool=ectobase' -o /etc/ceph/keyring")
    control.succeed("cp /var/lib/ceph-test/ceph.conf /etc/ceph/ceph.conf")
    size = control.succeed("stat -Lc %s /etc/vmtest-guest/disk.raw").strip()
    control.succeed("cd /etc/vmtest-guest && oras push --plain-http --artifact-type application/vnd.ectobase.disk.v1 "
                    f"--annotation dev.ectobase.disk.virtual-size={size} registry.e2e:5000/e2e/guest:v1 disk.raw:application/vnd.ectobase.disk.v1.raw")


def install_central():
    control.wait_until_succeeds("kubectl get --raw /readyz", timeout=180)
    for ns in ["ectobase-system", "ectobase-evpn-system"]:
        central(f"create namespace {ns}")
    control.wait_until_succeeds("kubectl apply -f /etc/vmtest/objects/central.json", timeout=60)
    for sa in ["ectobase-apiserver", "ectobase-controller-manager"]:
        identity(sa)
    control.succeed("systemctl start central-apiserver")
    control.wait_until_succeeds("kubectl wait --for=condition=Available --timeout=5s apiservice -l app.kubernetes.io/instance=ectobase", timeout=120)
    control.succeed("systemctl start central-controllers")
    control.wait_until_succeeds("kubectl apply -f /etc/vmtest-manifests/central.yaml", timeout=120)
    apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "MachineClass", "metadata": {"name": "tiny"},
           "spec": {"resources": {"cpu": "1", "memory": "256Mi"}}})
    ips = {name: m.succeed("ip -4 -o addr show eth1 | awk '{print $4}' | cut -d/ -f1").strip() for name, m in hosts.items()}
    apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "ComputeCell",
           "metadata": {"name": "cell-a", "labels": {"evpn.ectobase.dev/fabric": "default"}},
           "spec": {"hostRanges": [f"{ip}/32" for ip in ips.values()]}})

    # The providers' central parts, registered by their charts' Jobs.
    # Every cell gets their CA through central.
    central("-n ectobase-providers create secret generic ectobase-provider-ca-a --from-file=tls.crt=/srv/pki/providers/ca.crt")
    for who in ["clients", "originators"]:
        control.succeed(f"mkdir -p /etc/ectobase/evpn/{who} && openssl rand -hex 16 | tr -d '\n' >/etc/ectobase/evpn/{who}/password")
    for release, sas in {"evpn": ["evpn-register", "evpn-controller"], "ceph": ["ceph-register", "ceph-volumeprovider-ceph-a"],
                         "local-ephemeral": ["local-ephemeral-register", "local-ephemeral-volumeprovider"]}.items():
        control.wait_until_succeeds(f"kubectl apply -f /etc/vmtest/objects/{release}.json", timeout=60)
        for sa in sas:
            identity(sa)
    for register in ["evpn-register", "ceph-register", "local-ephemeral-register"]:
        control.wait_until_succeeds(f"systemctl start {register}", timeout=60)
    control.succeed("systemctl start evpn-rr evpn-controller ceph-volumeprovider local-ephemeral-volumeprovider")


def install_cell():
    control.succeed("systemctl start cell-apiserver")
    wait("the cell's API", 120, lambda: control.succeed(f"kubectl --kubeconfig={CELL_ADMIN} get --raw /readyz"))
    # The cell agent's ServiceAccount and its right to the Secret of the join.
    central("create namespace ectobase-cell-a")
    central("apply -f /etc/vmtest/objects/cell.json")
    identity("ectobase-cell-agent")
    control.succeed("set -o pipefail; /etc/vmtest-cell-join --server https://central.e2e:6443 --namespace ectobase-cell-a cell-a | kubectl apply -f -")
    control.succeed("systemctl start cell-agent cell-scheduler cell-controllers")
    # What the kubelet does with the ConfigMap that the cell agent fills: the cell-apiserver
    # takes the providers' CA from it.
    trust = wait("the CAs from central", 120, lambda: next(d for d in [get("-n ectobase-cell-a configmap ectobase-central-trust")["data"]] if d["provider-ca.crt"]))
    for name, content in trust.items():
        control.succeed(f"printf %s {shlex.quote(content)} >/etc/ectobase/central-trust/{name}")
    # The suite's CellConfiguration (internal/harness/charts.go).
    apply({"apiVersion": "runtime.ectobase.dev/v1alpha1", "kind": "CellConfiguration", "metadata": {"name": "local"},
           "spec": {"hostGracePeriod": f"{GRACE}s", "maxClockSkew": "2s"}}, cell=True)


def install_hosts():
    """A host's files, once. From here on its units start by themselves."""
    for name, h in hosts.items():
        h.wait_for_unit("multi-user.target")
        files = control.succeed(f"tar -c -C /srv/pki/host/{name} cell volumeplugin -C /etc/ectobase evpn/clients | base64 -w0")
        h.succeed(f"mkdir -p /etc/ectobase && echo {files} | base64 -d | tar -x -C /etc/ectobase")
        h.copy_from_host(os.environ["ECTOBASE_VMTEST_BIN"] + "/e2e-console", "/usr/local/bin/e2e-console")
        h.succeed("touch /etc/ectobase/ready && sync && systemctl start evpn-node volumeplugin local-ephemeral-volumeplugin computelet")
        # It fails and is started again until the plugin has made the directory of its disks.
        h.succeed("systemctl start --no-block machineruntime")
    wait("the cell to be ready", 300, lambda: all(condition(get("computecells cell-a"), c)["status"] == "True"
         for c in ["Registered", "Connected", "HealthReported", "SchedulingReady", "Trusted", "RecoveryControllerReady"]))
    for name in hosts:
        wait(f"{name} to be Ready", 120, lambda: condition(get(f"hosts.runtime.ectobase.dev {name}", cell=True), "Ready")["status"] == "True")


def install():
    start_all()
    install_ceph()
    install_central()
    install_cell()
    install_hosts()


# How long a host may be silent, past its Lease's 40 s, before it is Lost.
GRACE = 120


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

def tenant(name, disk="ceph", size="1Gi"):
    """A Machine with an interface and a boot disk of the VolumeClass disk."""
    apply({"apiVersion": "storage.ectobase.dev/v1alpha1", "kind": "Volume", "metadata": {"namespace": NS, "name": f"{name}-root"},
           "spec": {"volumeClassRef": {"name": disk}, "size": size, "source": {"image": {"reference": "registry.e2e:5000/e2e/guest:v1"}}}})
    apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "Machine", "metadata": {"namespace": NS, "name": name},
           "spec": {"power": "On", "machineClassRef": {"name": "tiny"},
                    "interfaces": [{"name": "net0", "attachment": {"className": "evpn", "ref": {"apiGroup": "evpn.ectobase.dev", "kind": "Network", "name": "net"}}}],
                    "volumes": [{"name": "root", "volumeRef": {"name": f"{name}-root"}}]}})


def delete(name):
    central(f"-n {NS} delete machines.compute.ectobase.dev {name} --timeout=300s", timeout=310)
    central(f"-n {NS} delete volumes.storage.ectobase.dev {name}-root --timeout=300s", timeout=310)


def machine(name):
    return get(f"-n {NS} machines.compute.ectobase.dev {name}")


def run_of(name):
    """The present run of the Machine: its epoch and its MachineInstance. Central has
    one MachineInstance, the assignment; the runs are the cell's own, at the epoch
    that the cell has on record."""
    epoch = machine(name).get("status", {}).get("epoch", 0)
    assignment = get(f"-n {NS} machineinstances.runtime.ectobase.dev {name}.e{epoch}", cell=True) or {}
    epoch = assignment.get("status", {}).get("execution", {}).get("epoch", 0)
    return epoch, get(f"-n {NS} machineinstances.runtime.ectobase.dev {name}.e{epoch}", cell=True)


def standing(name):
    """What there may be only one of at a time: in central the assignments whose end
    is not decided, and in the cell the runs that have a host and are to stay. In a planned
    move the next run has its host before the present one ends, so the third are the runs
    whose guest runs."""
    def of(cell):
        return [o for o in items(f"-n {NS} machineinstances.runtime.ectobase.dev", cell)
                if o["metadata"]["name"].startswith(f"{name}.e") and not o["metadata"].get("deletionTimestamp")]
    ranges = [o["metadata"]["name"] for o in of(False) if o["spec"]["role"] == "Assignment"
              and o.get("status", {}).get("delegation", {}).get("phase") not in ("Revoking", "Revoked")]
    runs = [o for o in of(True) if o["spec"].get("assignmentRef") and o["spec"].get("hostRef")]
    return ranges, [o["metadata"]["name"] for o in runs], [o["metadata"]["name"] for o in runs if o.get("status", {}).get("state") == "Running"]


def running(name, on, after=0, timeout=600, planned=False):
    """Wait for a run of the Machine later than epoch after; it must be on host on.
    Returns its epoch. The run itself says that it runs: the Machine's state is the
    last run's for a moment after its epoch went up. At no look may it have two
    assignments, or two runs: in a planned move, two whose guest runs."""
    two = []

    def check():
        ranges, placed, up = standing(name)
        two.extend(names for names in (ranges, up if planned else placed) if len(names) > 1)
        s = machine(name).get("status", {})
        epoch, run = run_of(name)
        if epoch <= after or s.get("state") != "Running" or s.get("executionEpoch") != epoch:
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
    assert not two, f"{name} had two at a time: {two}"
    return epoch


def guest(name, script, timeout=60):
    """A command's output on the serial console of the Machine's present run."""
    epoch, run = run_of(name)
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


# --- A host that crashes, and one that is drained.

def host_object(name):
    return get(f"hosts.runtime.ectobase.dev {name}", cell=True)


def crash(name):
    """Pull the host's plug. What it had not synced is gone."""
    generation = host_object(name)["status"]["hostGeneration"]["name"]
    at = time.monotonic()
    hosts[name].crash()
    return at, generation


def turn_on(name, generation, how):
    """Turn on a host that was declared lost, and wait until it is back, with another
    generation than the one that is over."""
    started = time.monotonic()
    hosts[name].start()

    def returned():
        h = host_object(name)
        return h if condition(h, "Lost")["status"] == "False" and condition(h, "Ready")["status"] == "True" else None
    h = wait(f"{name} to return", 600, returned)
    assert condition(h, "Lost")["reason"] == "HostReturned" and h["status"]["hostGeneration"]["name"] != generation, h["status"]
    print(f"RESULT {how}: {name} returned {time.monotonic() - started:.0f} s after its start", flush=True)


def drain(name, on):
    """Drain the host, or end that. drained waits until the cell says so."""
    patch = json.dumps({"spec": {"drain": on}})
    control.succeed(f"kubectl --kubeconfig={CELL_ADMIN} patch hosts.runtime.ectobase.dev {name} --type=merge -p {shlex.quote(patch)}")


def drained(name, on):
    wait(f"{name} to {'be drained' if on else 'take VMs again'}", 300, lambda: condition(host_object(name), "Drained")["status"] == ("True" if on else ""))
