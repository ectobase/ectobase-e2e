# ectobase-e2e

The end-to-end suite of [ectobase](https://github.com/ectobase/ectobase).
It runs the whole system in kind clusters on one host, with the real Helm
charts and Nix-built images of core and the three providers, against a
real single-node Ceph (krbd), cloud-hypervisor VMs and the evpn fabric:

| Cluster | Nodes | Runs |
|---|---|---|
| `ectobase-central` | 1 | core's apiserver (all groups) and controller manager, the ceph volumeprovider, the evpn controller and reflector |
| `ectobase-pool-a` | control plane + 2 hosts | the cell: its cell-apiserver, broker, cell scheduler and cell controller manager; on each host the computelet, the krbd volumeplugin, the cloud-hypervisor runtime and the evpn agent |
| `ectobase-pool-b` | control plane + 1 host | the same |

Next to them on the kind network: the Ceph container (`ectobase-e2e-ceph`)
and a registry (`registry.e2e`) with the guest's disk artifact.

The suite is the baseline (Stage 0) of ectobase's cell architecture: it
records how the system behaves today. The scenarios run in order on one
environment:
1. the golden path: Network, imported boot volumes, DHCP, ping, data across a power cycle;
2. live migration within pool-a;
3. offline migration, with a data volume added while the VM runs (staged, not
   plugged: there is no hot-plug yet), present after the move, then
   hot-unplugged;
4. central loss: central's ectobase apiserver and controller manager
   are down for three minutes while the VMs run on and pool-a's broker and
   a computelet restart; reconciliation resumes afterwards and nothing moved;
5. host loss by partition: the Fence and recovery, and a leftover VM that is cut off;
6. cross-pool live migration, then pool loss;
7. the no-leaked-holders check.

The observations a run records (ping losses, timings, what failed while
central was down) are written to `artifacts/record/`.

## Requirements

- Linux x86_64 with KVM: `/dev/kvm` read-write for your user.
- **Rootful** Docker on cgroup v2, and your user in the `docker` group.
  The suite runs privileged containers with the host's root; it needs no
  sudo.
- Nix with flakes. `nix develop` provides go, kind, kubectl, helm, oras
  and cloud-hypervisor.
- About 15 GiB free on the filesystems of Docker's root and `/nix/store`
  (`E2E_MIN_FREE_GIB` changes the check). About 10 GiB of RAM while it
  runs.
- No other ectobase kind cluster (`ectobase-*`) on the host.

## What it does to the host

- **Kernel modules.** It loads `rbd`, `vxlan`, `bridge`, `tun`,
  `sch_ingress`, `cls_bpf`, `act_gact`, `nf_tables`, `nft_ct` and
  `nft_meta_bridge` into the host's kernel from a privileged container (on
  NixOS, from the booted system's module tree), and leaves them loaded.
- **krbd mappings.** It maps Ceph volumes with the host's kernel (krbd).
  The mappings are global: Down unmaps them (forced if need be). The
  preflight refuses to start while one of the suite's pool exists.
- **Network devices.** It creates them only inside the kind nodes' network
  namespaces; they go with the nodes.
- **Images.** It loads `localhost/ectobase-e2e/{hostkit,registry}` (and
  provider-ceph's `localhost/ectobase/ceph-test:20.2.4` when absent) into
  Docker, and removes what it loaded. The component images go straight
  into the kind nodes.
- **Lock.** One run per host, through `${XDG_RUNTIME_DIR:-/tmp}/ectobase-e2e.lock`.

## Running

```
nix develop
make e2e                # Up, the scenarios, Down; logs of a failure in artifacts/
make e2e E2E_KEEP=1     # keep the environment afterwards (make e2e-down removes it)
make e2e LOCAL=1        # build the sibling checkouts (../ectobase, ../ectobase-provider-*)
make e2e CORE_DIR=DIR   # build core from DIR (a linked worktree too), the providers from their pins
```

For iterating:

```
make e2e-preflight      # check the host
make e2e-up             # make the environment, leave it running
make e2e-test           # the scenarios against it (they expect a fresh one)
make e2e-logs           # collect its logs
make e2e-down           # remove it, then check the host is clean
```

A kept environment (`E2E_KEEP=1`, `make e2e-up`) works for 7 days: the
brokers' tokens to central and the hosts' migration certificates expire
then. Remove it with `make e2e-down` and make a new one.

`make e2e-down` succeeds only when the host is clean. If it cannot run,
`hack/cleanup-host.sh` removes the leftovers with docker and kind alone.

## Versions

`flake.lock` pins the four repositories (core, provider-ceph,
provider-cloud-hypervisor, provider-evpn). Each component image is tagged
with its repository's revision, and its chart comes from the same
revision. `make bump-inputs` moves the pins to the repositories' main
branches.

## Development

- `make test` runs the unit tests.
- `make vet lint` runs the static checks, with and without the `e2e`
  build tag.
- `make guest-smoke` boots the guest (`nix/guest.nix`) in cloud-hypervisor
  as you.

The harness is `internal/harness`, the scenarios `e2e/` (build tag
`e2e`), and the serial-console client `cmd/e2e-console`.
