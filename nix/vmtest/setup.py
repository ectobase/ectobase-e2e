# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The installation, prepended to the test: what the kind suite's harness does
# (internal/harness/charts.go, cells.go, ceph.go), on the machines of default.nix.
# After install() nothing of ectobase is touched any more, only tenants' objects
# are made: whatever recovers does so by itself.
import json
import os
import shlex
import time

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
    # Machines of the second class are recovered by their cell, not by central.
    for name, more in {"tiny": {}, "tiny-delegated": {"recovery": {"delegated": True}}}.items():
        apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "MachineClass", "metadata": {"name": name},
               "spec": {"resources": {"cpu": "1", "memory": "256Mi"}, **more}})
    ips = {name: m.succeed("ip -4 -o addr show eth1 | awk '{print $4}' | cut -d/ -f1").strip() for name, m in hosts.items()}
    apply({"apiVersion": "compute.ectobase.dev/v1alpha1", "kind": "ComputeCell",
           "metadata": {"name": "cell-a", "labels": {"evpn.ectobase.dev/fabric": "default"}},
           "spec": {"hostRanges": [f"{ip}/32" for ip in ips.values()]}})

    # The providers' central parts, registered by their charts' Jobs.
    uid = get("computecells cell-a")["metadata"]["uid"]
    control.succeed(f"mkdir -p /etc/ectobase/cell-ca/{uid} && cp /srv/pki/cell/ca.crt /etc/ectobase/cell-ca/{uid}/")
    control.succeed("mkdir -p /run/systemd/system/ceph-volumeprovider.service.d && "
                    f"printf '[Service]\nEnvironment=CELL_UID={uid}\n' >/run/systemd/system/ceph-volumeprovider.service.d/cell.conf")
    for who in ["clients", "originators"]:
        control.succeed(f"mkdir -p /etc/ectobase/evpn/{who} && openssl rand -hex 16 | tr -d '\n' >/etc/ectobase/evpn/{who}/password")
    for release, sas in {"evpn": ["evpn-register", "evpn-controller"], "ceph": ["ceph-register", "ceph-volumeprovider-ceph-a"]}.items():
        control.wait_until_succeeds(f"kubectl apply -f /etc/vmtest/objects/{release}.json", timeout=60)
        for sa in sas:
            identity(sa)
    # --cells-config, the same of both, from the charts' ConfigMaps.
    cells = {get(f"-n ectobase-providers configmaps {name}")["data"]["cells.yaml"] for name in ["evpn-controller-cells", "ceph-volumeprovider-ceph-a-cells"]}
    assert len(cells) == 1, cells
    control.succeed(f"mkdir -p /etc/ectobase/cells-config && printf %s {shlex.quote(cells.pop().replace('CELL_UID', uid))} >/etc/ectobase/cells-config/cells.yaml")
    control.succeed("systemctl daemon-reload")
    control.wait_until_succeeds("systemctl start evpn-register", timeout=60)
    control.wait_until_succeeds("systemctl start ceph-register", timeout=60)
    control.succeed("systemctl start evpn-rr evpn-controller ceph-volumeprovider")


def install_cell():
    control.succeed("systemctl start cell-apiserver")
    wait("the cell's API", 120, lambda: control.succeed(f"kubectl --kubeconfig={CELL_ADMIN} get --raw /readyz"))
    control.succeed("mkdir -p /etc/ectobase/bootstrap && cp /etc/vmtest/config/ectobase-bootstrap-kubeconfig /etc/ectobase/bootstrap/kubeconfig")
    # central's controllers make the agent's ServiceAccount.
    control.wait_until_succeeds("set -o pipefail; kubectl -n ectobase-cell-agents create token cell-a --duration=24h | tr -d '\n' >/etc/ectobase/bootstrap/token", timeout=120)
    control.succeed("systemctl start credential-agent && systemctl start broker cell-scheduler cell-controllers")
    # The suite's CellConfiguration (internal/harness/charts.go), but for the
    # quarantine, which is 3 h there: a host that was lost takes no new VM before.
    apply({"apiVersion": "runtime.ectobase.dev/v1alpha1", "kind": "CellConfiguration", "metadata": {"name": "local"},
           "spec": {"lostHostQuarantine": f"{QUARANTINE}s", "hostGracePeriod": f"{GRACE}s", "maxClockSkew": "2s", "activationMargin": "10s"}}, cell=True)


def install_hosts():
    """A host's files, once. From here on its units start by themselves."""
    for name, h in hosts.items():
        h.wait_for_unit("multi-user.target")
        files = control.succeed(f"tar -c -C /srv/pki/host/{name} cell volumeplugin -C /etc/ectobase evpn/clients | base64 -w0")
        h.succeed(f"mkdir -p /etc/ectobase && echo {files} | base64 -d | tar -x -C /etc/ectobase")
        h.copy_from_host(os.environ["ECTOBASE_VMTEST_BIN"] + "/e2e-console", "/usr/local/bin/e2e-console")
        h.succeed("touch /etc/ectobase/ready && sync && systemctl start evpn-node volumeplugin machineruntime computelet")
    wait("the cell to be ready", 300, lambda: all(condition(get("computecells cell-a"), c)["status"] == "True"
         for c in ["Registered", "Connected", "HealthReported", "SchedulingReady", "RecoveryControllerReady"]))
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
# How long after that it takes no new VM, back or not.
QUARANTINE = 300
