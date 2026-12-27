# ectobase-e2e

**New here? [docs/guide.md](docs/guide.md) starts ectobase on your computer and takes you through
it step by step:** a first VM, disks, moving a VM while it runs, maintenance and failures. The short form is
`nix develop`, `make demo-up`, `. hack/demo-env.sh`, and at the end `make demo-down`. The rest of this page is about the
test suite.

The end-to-end suite of [ectobase](https://github.com/ectobase/ectobase).
It runs the whole system in one kind cluster on one host, with the real
Helm charts and Nix-built images of core and the three providers, against
a real single-node Ceph (krbd), cloud-hypervisor VMs and the evpn fabric.
Central and each cell have a namespace of their own:

| Node (`kind/e2e.yaml`) | Runs |
|---|---|
| `ectobase-e2e-control-plane` | Kubernetes only (it keeps its control-plane taint) |
| `ectobase-e2e-worker` (infra) | central: core's apiserver (all groups), controller manager and etcd in `ectobase-system`, the evpn reflector in `ectobase-evpn-system`, the providers' identities in `ectobase-providers` (the ceph volumeprovider, the evpn controller); each cell's control plane in its namespace (`ectobase-cell-a`, `ectobase-cell-b`): its cell-apiserver and etcd, broker, cell scheduler and cell controller manager |
| `ectobase-e2e-worker2`, `-worker3` | cell-a's hosts: the computelet, the cloud-hypervisor runtime (cell-a's release), the krbd volumeplugin, the evpn agent |
| `ectobase-e2e-worker4` | cell-b's host: the same |

The hosts are tainted `ectobase.dev/host` and labelled `ectobase.dev/cell`;
no cell control plane runs on one. `internal/harness/names.go`'s `Cells`
table names each cell's namespace, hosts and cell-apiserver NodePort.

Next to the cluster on the kind network: the Ceph container
(`ectobase-e2e-ceph`), a registry (`registry.e2e`) with the guest's disk
artifact, and central's external endpoint (`central.e2e`, a TCP relay to
the kube-apiserver), the only way a cell reaches central.

The providers register themselves: each chart's hook Job makes the
VolumePool or NetworkPlugin with the provider's identity, a ServiceAccount
in `ectobase-providers`. The computelets find the hosts' plugins by their
sockets in `/run/ectobase/plugins`; no flag names one. A provider must
report a host ready before anything that needs it is placed there, and Up
ends only when every provider reports every host ready.

Each host's ceph volumeplugin is a Deployment of its own with a certificate
from its cell's CA, with which it signs that it let go of a volume.
Cloud-hypervisor is a Deployment for each host too.

The harness issues all certificates itself, like an operator with a PKI of their own; no
cert-manager runs. Each cell has a CA. The providers have another one, in the Secret
`ectobase-provider-ca-a` of `ectobase-providers`: central gives it to every cell, with the
CAs of all cells. A cell takes no VM before it is `Trusted`: it has them, and every other
connected cell has its CA.

Each cell's namespace has a NetworkPolicy (`ectobase-e2e-cell-egress`)
that lets its pods reach only their own namespace, the cluster DNS,
`central.e2e:6443`, their cell-apiserver's NodePort and their hosts: not
the hosting kube-apiserver (`kubernetes.default.svc`) and not central's
in-cluster Services. The broker alone also reaches the hosting kube-apiserver
(`ectobase-e2e-broker-egress`): it keeps the cell's certificate for central in
the Secret `ectobase-cell-central` there. Calico, the cluster's CNI in place of kindnet,
enforces it from a pod's first packet (kindnet's policy engine lets a
new pod's first connections through), and the Environment scenario checks
it from fresh pods in each cell's namespace. This stands in
for separate clusters: a cell must need nothing else from the Kubernetes that
hosts it.

The suite is the cell PoC's acceptance test (milestones M1 to M4): two
cells, cell-a and cell-b, under one central, in one cluster. Every Machine is
delegated: central gives it to a cell with a range of epochs (an assignment), and the
cell runs, recovers and drains it by itself ([Who runs a Machine](#who-runs-a-machine)). Live
migration is off (provider-cloud-hypervisor's default, until it is
qualified): every move is offline. An experimental opt-in turns it on for
one scenario of its own ([Live migration](#live-migration-experimental)).
The scenarios run in order on one environment (`TestE2E` in
`e2e/e2e_test.go`):
1. Environment: every host Ready through its cell, each cell's egress
   policy holds (it reaches its own cell-apiserver and central's external
   endpoint, not the hosting kube-apiserver but for its broker, and not
   central's in-cluster Service or the other cell's cell-apiserver);
2. GoldenPath: Network, imported boot volumes (persistent storage), DHCP,
   host binding, ping, data across a power cycle; central has the assignment and
   its cell the run; the run's grant of the volume is authorized for its host's
   incarnation, with a credential that is not in the connection context, that no
   other host can read and that central does not have;
3. CellIsolation: a cell-apiserver authenticates only its own cell's
   certificates, and in central each cell's principal, with the very
   certificate its broker uses (read from the broker's Secret), reads and writes nothing of the other cell's or central's
   but its own cell's objects: not the other cell's grants.
   No cell changes a committed assignment, or says in central which host has a
   volume or an interface;
4. DrainOffline: vm-a moves offline next to vm-b, then a host is drained and its
   cell moves the Machine there offline, without central. Neither leaves a Fence or
   an entry on Ceph's blocklist, as no planned move, crash of a VM or deletion does;
5. OfflineMigration: vm-a is rescheduled (`compute.ectobase.dev/reschedule`), which
   moves it to any other host of either cell, and brought back; then it moves
   with a data volume added while the VM runs (staged, not plugged: there is no
   hot-plug yet), present after the move, then hot-unplugged;
6. SameHostRecovery: the VMM of a Machine on cell-b, whose one host is the
   only place it can go, is killed; the host lets go of the dead run, whose
   krbd mapping outlived the VMM, and only then does the cell grant the next one on
   the same host incarnation. There is no Fence and nothing on Ceph's
   blocklist, the data is intact, and the volume never has two mappings,
   lock owners or epochs watching it;
7. TwoNetworks: a Machine with an interface on each of two evpn Networks gets
   the address of each and reaches a peer over each; its taps go with it;
8. ProviderIndependence: an outage of one provider blocks exactly the
   fresh Machines that need it. Ceph cut off its volumeprovider, the evpn
   agents gone from the hosts, each against two Machines (with a Ceph volume, and
   with that and an evpn interface); then the volumeprovider scaled to 0, and
   cell-b's one host without its volumeplugin: cell-b gives a Machine that may run
   only there back, and it stays with central until that host is well. The
   running VMs notice nothing, and every blocked Machine runs once the
   provider is back, with nobody touching it;
9. CentralLoss: central is down as a whole for five minutes (its external
   endpoint stopped, its ectobase apiserver and controller manager scaled
   to 0, and for the first two minutes its kube-apiserver stopped as well)
   while the VMs run on and reach each other across hosts, and cell-a's
   broker and a computelet restart; reconciliation resumes, no
   cell is Lost, nothing moved, and a power cycle completes;
10. CellRecoversAlone: the ectobase central is away again (its external endpoint,
    apiserver and controllers), and a host of cell-a is lost. The cell cuts its VM off
    and runs it on the other host with its address and data, the host comes back and lets
    go, and all of that is over before central is back. Then nobody has anything to do
    about the cell's Fence (see below). The Kubernetes cluster under central stays
    up: evpn's controller keeps its state there, and no cell can cut a network
    interface off without it;
11. HostLoss by partition (the host loses its cell-apiserver's endpoint and
    nothing else): the cell's own Fence and recovery, and a leftover VM that is cut off:
    nothing it sends reaches its peer, and it writes nothing. Ceph blocks its
    disk's clients and not the host. The host comes back by itself, lets go of
    the VM that was recovered elsewhere, and takes Machines again. The Fence says that the
    host is lost, and later that it is healthy; what is left at Ceph then is in
    `artifacts/record/host-loss.json`;
12. CellDisconnect: an offline move across cells to cell-b, after which
    the moved instance and its grants are cell-b's alone and the obsolete
    ones, once central retired them, are gone for cell-a too; then cell-b
    is partitioned from central (its egress policy loses `central.e2e`)
    past its grace: its VM runs on, the cell is Lost, nothing fences or
    recovers, and a Machine selecting cell-b is not placed. After the heal
    the cell still runs its VM, also through a power cycle, and stays Lost until
    the operator acts: a confirmation naming another loss does nothing,
    the current loss's confirmation fences and recovers the VM into cell-a,
    cell-b says on central's Fence that it has nothing left of the VM,
    and once cell-b is readmitted the pinned Machine runs there;
13. Cleanup: no leaked holders, in central, the cells' allocation records,
    evpn's records, Ceph and the hosts. The Fences go with their Machines, though Ceph
    still blocks.

A Fence ends by itself (core `docs/operations.md`, *A Fence that stays*). Of a lost host's
run Ceph blocks the old client until every OSD shows that it can write no more, up to 5 hours
later, and so long the Fence stays while the VM is on that assignment. No scenario waits for
that. They check that nobody else has anything to do (`HostHealthy` is `True`, and `Lifted`
is `False` with the reason `EndsByItself`), that a cell's Fence goes once the assignment has
left the cell, and that central's goes with the Machine. So a scenario that must not fence
anything looks for new Fences, not for none.

The observations a run records (ping losses, timings, what failed while
central was down) are written to `artifacts/record/`.

The timing the outage and the disconnection rely on (core
`docs/deployment.md`): a
heartbeat Lease of 30s (the broker's `heartbeat-duration`, central's
`cell-lease-duration-max`) and a cell grace of 90s (`values/`).
Central declares a cell Lost about two minutes after its last heartbeat. That stops
nothing in the cell: only a confirmed loss fences what it runs.

### Who runs a Machine

Central has one MachineInstance of a Machine, the assignment `<name>.e<status.epoch>`,
with grants that hold no credential. The run is in the cell alone:
`<name>.e<status.executionEpoch>`, with grants of its own. Central writes
`status.epoch` anew only for a planned move, after the loss of a cell, or if the cell
gave the Machine back. `status.responsible` names the cell.

| What happens | Who acts | What changes |
|---|---|---|
| a VM ends, or its host is lost or drained | the cell | the next execution epoch; a Fence in the cell if the host was lost, until Ceph has ended its block or the Machine leaves the cell |
| a VM is to start, and no healthy host of the cell takes it | the cell gives it back, central places it | a new assignment, in another cell if one fits; no Fence |
| `migrate` or `reschedule` | central | a new assignment, in another cell or in the same one |
| a cell is lost, and its operator confirms that | central | a Fence of all epochs that the cell had, until Ceph has ended its block or the Machine is deleted, and a new assignment |

What the environment sets for it: the host ranges of each cell, and one certificate for
ceph and one for evpn, from the providers' CA, with which they serve every cell directly
(`internal/harness/delegation.go`). Up fails unless each cell lists both as serving it.

## Requirements

- Linux x86_64 with KVM: `/dev/kvm` read-write for your user.
- **Rootful** Docker on cgroup v2, and your user in the `docker` group.
  The suite runs privileged containers with the host's root; it needs no
  sudo.
- Nix with flakes. `nix develop` provides go, kind, kubectl, helm, oras
  and cloud-hypervisor.
- About 32 GiB free on the filesystems of Docker's root and `/nix/store`
  (`E2E_MIN_FREE_GIB` changes the check), and 5 GiB more for a first build
  of the images. Its containers peak at about
  4.8 GiB of RAM (`docker stats`, VMs included); keep 9 GiB free.
- No other ectobase kind cluster (`ectobase-*`) on the host.

## What it does to the host

- **Kernel modules.** It loads `rbd`, `vxlan`, `bridge`, `tun`,
  `sch_ingress`, `cls_bpf`, `act_gact`, `nf_tables`, `nft_ct`,
  `nft_meta_bridge` and `dm_mod` (and `loop` and `xfs` with
  `E2E_LOCAL_EPHEMERAL=1`) into the host's kernel from a privileged container
  (on NixOS, from the booted system's module tree), and leaves them loaded.
  Calico's ipsets may make the kernel load `ip_set` and `xt_set`
  modules on demand.
- **krbd mappings.** It maps Ceph volumes with the host's kernel (krbd).
  The mappings are global: Down unmaps them (forced if need be). The
  preflight refuses to start while one of the suite's pool exists.
- **Loop devices.** Only with `E2E_LOCAL_EPHEMERAL=1`: one for each kind host, for an XFS file system in a
  sparse file of 8 GiB in the node's own storage. They go with the nodes, and Down checks that.
- **Network devices.** It creates them only inside the kind nodes' network
  namespaces; they go with the nodes.
- **Images.** It loads `localhost/ectobase-e2e/{hostkit,registry}` (and
  provider-ceph's `localhost/ectobase/ceph-test:20.2.4` when absent) into
  Docker, and removes what it loaded. The component images, Calico's
  (the CNI) and the hostkit (for the egress probe) go straight into the
  kind nodes.
- **Lock.** One run per host, through `${XDG_RUNTIME_DIR:-/tmp}/ectobase-e2e.lock`.

## Running

```
nix develop
make e2e                # Up, the scenarios, Down; logs of a failure in artifacts/
make e2e E2E_KEEP=1     # keep the environment afterwards (make e2e-down removes it)
make e2e LOCAL=1        # build the sibling checkouts (../ectobase, ../ectobase-provider-*)
make e2e CORE_DIR=DIR   # build core from DIR (a linked worktree too), the providers from their pins;
                        # CEPH_DIR, CH_DIR, EVPN_DIR, EPHEMERAL_DIR do it for a provider
```

For iterating:

```
make e2e-preflight      # check the host
make e2e-up             # make the environment, leave it running
make e2e-test           # the scenarios against it (they expect a fresh one)
make e2e-logs           # collect its logs
make e2e-down           # remove it, then check the host is clean
```

### The guide and its test

`make demo-up` is `make e2e-up` with everything on: `E2E_LIVE_MIGRATION=1` ([below](#live-migration-experimental))
and `E2E_LOCAL_EPHEMERAL=1`, which adds provider-local-ephemeral and its disks on the hosts
(`internal/harness/localephemeral.go`). That one is off by default. The registry then asks for no login, as this
provider takes public images only.

`make demo-test` runs every command of [docs/guide.md](docs/guide.md) in such an environment of its own, and compares
what they print with the guide (`TestGuide` in `e2e/guide_test.go`). `make demo-test E2E_REUSE=1` takes the one of
`make demo-up`, which must have no VM. In the guide:

- a block `sh` is run, and the block `text` after it is what it prints. `sh not-tested` is not run; the unit
  test has the list of those;
- each line of the output has to be there, in this order. Other lines may stand between them;
- a word with a digit stands for any word with a digit, and `…` for any words;
- a block with only `kubectl get` or `describe` is repeated until it fits, for up to 3 minutes.

`cmd/demo` is the command `demo` of the guide, and [examples](examples) has its manifests.

### Live migration (experimental)

Live migration is not supported: no provider combination is qualified, and
the default environment has it off. `E2E_LIVE_MIGRATION=1` turns it on for
an environment of disposable VMs:

```
make e2e-live-migration                  # Up with it on, the scenario, Down
make e2e-up E2E_LIVE_MIGRATION=1         # or by hand: such an environment,
make e2e-test E2E_LIVE_MIGRATION=1       # the scenario against it (again and again)
```

What the opt-in sets (`internal/harness/live.go`, `values/live-*.yaml`):

| Component | Setting |
|---|---|
| cloud-hypervisor | `disable-live-migration: false`, and a certificate per host for the migration stream, from its cell's CA, in the Secret `ectobase-migration-<host>`. Each end checks the other with the CAs of all cells, which come from central. `live-migration-min-uptime` stays at 10s: it makes a deadlock early in a guest's boot rarer (cloud-hypervisor#9463) |
| ceph | `--experimental-volume-writer-handoff` |
| evpn, core | no switch: the classes allow live migration (`manifests/central.yaml`), and evpn says for each interface whether it can |

Up fails, naming the component, unless every host and the VolumePool then
report that they support it, and the scenario checks what the network
provider says of its grant. It asks for `Live`, which core never turns into
an offline move. A reused environment keeps the setting it was made with;
the default suite refuses one with live migration on, and the scenario one
without. Every writable volume is staged behind a device-mapper device,
which Down removes if a failed run left it.

A drain of its host moves a Machine live to another host of its cell, if it can migrate
live, and offline if not. To another cell a user moves it live as offline, with another
mode. No annotation names the cell: the Machine's selector does.

```
kubectl -n e2e patch machines.compute.ectobase.dev demo --type merge \
  -p '{"spec":{"cellSelector":{"matchLabels":{"e2e.ectobase.dev/cell":"cell-b"}}}}'
kubectl -n e2e annotate machines.compute.ectobase.dev demo \
  compute.ectobase.dev/migrate=$(kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.epoch}') \
  compute.ectobase.dev/migrate-mode=Live
kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.migration}'
```

The selector counts for a later recovery too, so widen it again once the Machine is there
(`-p '{"spec":{"cellSelector":null}}'`).

The scenario (`TestLiveMigration`, `e2e/livemigration_test.go`): a VM on
cell-a that writes to its Ceph disk all the while moves to cell-a's other
host, because its host is drained: that move is the cell's own. It fails unless every
acknowledged write is on the disk, once and in order (a hash chain read from Ceph itself), the guest keeps its boot id and
its in-memory counters, a peer on a third host reaches it at the same IP
and MAC, the two VMMs' vCPUs never run at the same time, the target's
mapping takes no write before the source let go of the volume (its device and
its writable mapping are gone from the host, and the image's lock and watch
have passed over), no client is put on Ceph's blocklist, and the source's
mapping, cephx user, units and tap go on their own. Each run's durations,
downtime, network outage and evidence are in
`artifacts/record/live-migration-<time>.json`.

Then the same VM migrates while a process holds the source's volume device open
(`e2e/heldsource_test.go`), so that the source cannot let go within the
volumeprovider's deadline and is cut off. There the source's client must be on
the blocklist before the target writes. The cell gives the source's grant up
without waiting for its host, and once the device is closed the host lets go. The block
is all that is left. It ends by itself, up to 5 hours later: no run waits for that,
and provider-ceph's `make test-vm-block-ends` shows it.
The guest writes the same hash chain all the while.
The guest keeps its memory if cloud-hypervisor's provider reports durable writes,
and else starts anew from its disk; `durableWrites` in
`artifacts/record/live-migration-held-source.json` says which it was.

Last, the VM moves live from cell-a to cell-b, as its operator asks for in central
(`testLiveBetweenCells`), with all the checks of the first move. Besides,
`status.responsible` must say who has the Machine: cell-a before the move, nobody while the
guest is on its way, cell-b after it, by the word of central and of the cells. Nothing of it
may stay in cell-a or attached at evpn, and nothing may have been fenced. Its downtime
stands beside that of the move within the cell in `artifacts/record/live-migration-between-cells-<time>.json`. The
record also says what was seen of both cells at once (`Seen`): the guests, the
mappings and Ceph were, the APIs of the two cells were not.

`TestLiveMigrationRefused` is the other side, for a kept default
environment: an explicit `Live` is `Blocked` and nothing starts.

```
make e2e-test E2E_RUN='^TestLiveMigrationRefused$$'
```

#### The downtime benchmark

`make e2e-bench` measures the downtime of live migrations with real guests,
in an environment of its own with live migration on (about 2.5 hours; it
wants the machine for itself):

```
make e2e-bench                                      # Up, 60 rounds or 110 minutes, Down
make e2e-bench E2E_BENCH_DIR=DIR CORE_DIR=…         # results to DIR, core from a checkout
make e2e-test E2E_LIVE_MIGRATION=1 E2E_RUN='^TestLiveMigrationBenchmark$$' E2E_BENCH_ROUNDS=5   # on a kept environment
make e2e-bench-report E2E_BENCH_DIR=DIR BASELINE=OLD   # the statistics, and how they compare with OLD's
```

To compare two versions, measure both in turns (old, new, new, old; an
environment and 30 rounds each, about 4 hours together), so that a drift of
the machine hits both alike and the two environments of a side show how much
environments differ:

```
make e2e-bench-turns E2E_BENCH_DIR=DIR OLD='CEPH_DIR=../old-ceph' NEW='CEPH_DIR=../new-ceph CORE_DIR=../new-core'
make e2e-bench-compare E2E_BENCH_DIR=DIR   # the verdict again: median ≤ 1.10, p95 ≤ 1.20 times the old one's
```

A round is one migration for each case: a Machine with one or two Ceph
volumes, writing lightly (one 4 KiB write per disk every 10 ms) or heavily
(32 in flight per disk). Each Machine moves to and fro between cell-a's hosts, for a
drain of the one it is on. That moves every Machine of a host, so the two are measured
one after the other, with half of the time each. Results from before the cells ran the
Machines measured central's own moves, so do not compare against them. For each migration `runs.jsonl` has, among
others:

- `pauseMS`, the downtime: the longest time the guest did not run, seen by a
  process in it that wakes every millisecond;
- `writeStallMS`: the longest time without an acknowledged write;
- `outageMS`: the longest time a peer VM on a third host got no answer to a
  datagram every 5 ms, on the peer's clock;
- `hostPauseMS`: between the last CPU time of the source's vCPUs and the
  first of the target's, sampled every 10 ms, on the host's clock;
- `timeline` and `parts`: the steps the control plane and the storage
  provider report, on the host's clock.
  The part `handoff` starts with the source's cut-off or, for a provider that
  takes the word of the source's host, with that word: then the letting go
  itself is in `switch-to-handoff`. Compare their sum;
- `writes`: how many numbered, checksummed records each disk acknowledged,
  and how many of them are not in Ceph afterwards;
- `blocklisted`: every client the migration put on the OSD blocklist, with the
  times of the OSD maps that added and removed it; `blocklistAdded`: those
  still there 10 s after the provider owed no fence (any more), and until when.
  With a source that lets go by itself both are empty;
- `host`: the machine's load meanwhile.

The first migration with a problem (a lost write, a reboot, a rollback) ends
the benchmark.

### Using a kept environment

Everything is in the state directory `.e2e/`:

```
export KUBECONFIG=$PWD/.e2e/ectobase-e2e.kubeconfig   # the cluster: central, and every cell's pods
kubectl -n e2e get machines.compute.ectobase.dev       # central's API (Machines, Volumes, Networks)
kubectl get computecells                               # the cells, as central sees them
kubectl -n ectobase-system get pods                    # central, and the hosts' ceph volumeplugins (one Deployment a host); ectobase-providers: ceph and evpn controller
kubectl -n ectobase-cell-a get pods -o wide            # cell-a's control plane, computelets, cloud-hypervisor

# a cell's own API (Hosts, the runs and their grants, Fences, cell Leases), as its admin:
kubectl --kubeconfig .e2e/cell-a-admin.kubeconfig get hosts.runtime.ectobase.dev
kubectl --kubeconfig .e2e/cell-b-admin.kubeconfig -n e2e get machineinstances.runtime.ectobase.dev
# as a host's computelet sees it:
kubectl --kubeconfig .e2e/hypervisor-ectobase-e2e-worker2.kubeconfig get hosts.runtime.ectobase.dev ectobase-e2e-worker2   # its own Host only: it may not list

docker exec -it ectobase-e2e-worker2 bash               # a host: systemctl list-units 'ectobase-vm*'
```

| Cell | Namespace | Hosts | cell-apiserver |
|---|---|---|---|
| cell-a | `ectobase-cell-a` | `ectobase-e2e-worker2`, `-worker3` | `https://<infra node IP>:30443` |
| cell-b | `ectobase-cell-b` | `ectobase-e2e-worker4` | `https://<infra node IP>:30444` |

The infra node is `ectobase-e2e-worker` (`.e2e/env.json` has every node's IP).

#### A Machine of your own

The scenarios clean up after themselves; `make e2e-up` leaves no Machine.
A Network, a boot Volume imported from the guest artifact, and a Machine
(cell placement is the scheduler's; it was cell-a's `ectobase-e2e-worker2`
on 2026-12-19):

```
kubectl apply -f - <<'YAML'
apiVersion: evpn.ectobase.dev/v1alpha1
kind: Network
metadata: {namespace: e2e, name: demo-net}
spec: {cidr: 10.30.0.0/24}
---
apiVersion: storage.ectobase.dev/v1alpha1
kind: Volume
metadata: {namespace: e2e, name: demo-root}
spec:
  volumeClassRef: {name: ceph}
  size: 1Gi
  source:
    image:
      reference: registry.e2e:5000/e2e/guest:v1
      pullSecretRef: {name: e2e-registry}
---
apiVersion: compute.ectobase.dev/v1alpha1
kind: Machine
metadata: {namespace: e2e, name: demo}
spec:
  power: "On"
  machineClassRef: {name: e2e-small}
  interfaces:
    - name: net0
      attachment:
        className: evpn
        ref: {apiGroup: evpn.ectobase.dev, kind: Network, name: demo-net}
  volumes:
    - name: root
      volumeRef: {name: demo-root}
YAML
kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status}'   # state Running, host, epoch, executionEpoch
```

Its serial console, through the host's MachineRuntime (`e2e-console`, one
command per call). The run is in its cell's API:

```
m=machines.compute.ectobase.dev
host=$(kubectl -n e2e get $m demo -o jsonpath='{.status.host}')
epoch=$(kubectl -n e2e get $m demo -o jsonpath='{.status.executionEpoch}')
cell=$(kubectl -n e2e get $m demo -o jsonpath='{.status.responsible.name}')
mid=$(kubectl -n e2e get $m demo -o jsonpath='{.metadata.uid}')
iid=$(kubectl --kubeconfig .e2e/$cell-admin.kubeconfig -n e2e get machineinstances.runtime.ectobase.dev demo.e$epoch -o jsonpath='{.metadata.uid}')
docker exec $host /opt/e2e/bin/e2e-console --endpoint unix:///run/ectobase/eri/machine.sock \
  --id $iid --machine-id $mid --epoch $epoch --timeout 60s -- 'ip -4 addr show dev eth0'
```

To move it (offline: live migration is off by default), annotate it with its current
`status.epoch`. Central picks a cell that `spec.cellSelector` allows, and the cell picks the
host:

```
kubectl -n e2e annotate machines.compute.ectobase.dev demo \
  compute.ectobase.dev/migrate=$(kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.epoch}') \
  compute.ectobase.dev/migrate-mode=Offline
```

Power it off with:

```
kubectl -n e2e patch machines.compute.ectobase.dev demo --type merge -p '{"spec":{"power":"Off"}}'
```

Delete the Machine, then the Volume and the Network, to remove it.

A Lost cell's loss ID in central, and what its operator does with it (core
`docs/operations.md`, "A Lost cell"):

```
kubectl -n ectobase-cells get lease cell-cell-b -o jsonpath='{.metadata.annotations.compute\.ectobase\.dev/lost}'
kubectl annotate computecells.compute.ectobase.dev cell-b compute.ectobase.dev/exclusion-confirmed=<ID>   # recover its Machines elsewhere
kubectl annotate computecells.compute.ectobase.dev cell-b compute.ectobase.dev/readmit=<ID>                # readmit it
```

A kept environment (`E2E_KEEP=1`, `make e2e-up`) works for 7 days: the
cells' certificates expire then.
Remove it with `make e2e-down` and make a new one.

`make e2e-down` succeeds only when the host is clean. If it cannot run,
`hack/cleanup-host.sh` removes the leftovers with docker and kind alone.

## Later stages

The cell architecture's Stage 2e exit test (management Kubernetes
unavailable) will run in this cluster by stopping its control-plane
container, with the cells' brokers stopped first: the cell-apiservers,
cell processes and computelets run on the workers, whose kubelets keep
and restart them without the apiserver (the e2e design spec, §10). It is
not implemented yet.

## Versions

`flake.lock` pins the five repositories (core, provider-ceph,
provider-cloud-hypervisor, provider-evpn, provider-local-ephemeral). Each component image is tagged
with its repository's revision, and its chart comes from the same
revision. `make bump-inputs` moves the pins to the repositories' main
branches.

## Development

- `make test` runs the unit tests.
- `make vet lint` runs the static checks, with and without the `e2e`
  build tag.
- `make guest-smoke` boots the guest (`nix/guest.nix`) in cloud-hypervisor
  as you.
- `make test-vm` crashes and reboots a host under a VM, in NixOS VMs,
  and `make test-vm-ephemeral` tests VMs with a local ephemeral disk in the same ones
  ([nix/vmtest](nix/vmtest/README.md)).
- `make test-kind-ephemeral` runs the volumeplugin of the local ephemeral disks as a pod
  in a kind cluster of its own, and stages a disk. Docker's storage has to be on btrfs or
  XFS (`hack/ephemeral-kind.sh`).

The harness is `internal/harness`, the scenarios `e2e/` (build tag
`e2e`), and the serial-console client `cmd/e2e-console`.
