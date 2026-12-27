---
title: "Before you start"
description: "What your computer needs, how long it takes, and the five words to know"
---

# Before you start

ectobase runs virtual machines on many hosts and looks after their disks and networks. These pages
start a small ectobase on your own computer and take you through it: the first VM, disks, moving
a VM while it runs, maintenance, failures, and where to look when something waits. You need to
know Kubernetes. You need to know nothing about ectobase.

All pages together take about an hour, and half of that is waiting. After the first VM you can do them in
any order: each page begins without any VM, and removes what it made.

| Page | You do | It takes about |
|---|---|---|
| [Start it](start.md) | start the environment, connect a terminal, look around | 15 min, [more the first time](#the-first-time) |
| [Your first VM](first-vm.md) | a network, a VM, its console and its power switch | 5 min |
| [Disks](disks.md) | keep, add, grow and lose a disk | 10 min |
| [Move a VM](move.md) | move a VM inside a cell and to another one, off and running | 5 min |
| [Maintenance](maintenance.md) | empty a host, take it away, empty a cell | 10 min |
| [Lose a host](lose-a-host.md) | cut a host off, then stop central | 10 min |
| [Lose a cell](lose-a-cell.md) | cut a cell off, take it back, give it up | 10 min |
| [Look inside](inside.md) | see what is stored where, and why a VM waits | 5 min |
| [Stop and remove it](remove.md) | remove everything, and check that nothing is left | 5 min |

## What you need

- Linux on x86_64 with KVM. Your user can read and write `/dev/kvm`.
- Docker as root (not rootless) on cgroup v2, and your user in the group `docker`. The
  environment uses privileged containers, so it has the rights of root on your computer. Use one
  where that is fine.
- [Nix](https://nixos.org/download/) with flakes. It brings every other tool.
- 32 GiB of free disk space for Docker and `/nix/store`, and 5 GiB more the first time.
- 9 GiB of free memory.
- An internet connection.
- No other kind cluster of ectobase. Their names begin with `ectobase-`.

Nothing here needs `sudo`. Read [what it changes on your computer](your-machine.md) first: it loads
kernel modules and leaves them loaded.

`make demo-up` checks most of this before it makes anything, and says what is missing. You can run the check
alone, inside `nix develop`, with `make e2e-preflight`. It does not check the memory.

### The first time { #the-first-time }

The first start builds the parts of the environment, and pulls the images of ectobase and its providers, about 700 MB. It builds
those that are [not published](../tests/run.md#images) from source, which can take long. Later starts take what was built from
`/nix/store`.

## Five words

- A **Machine** is a VM: the object that you create, and that says where the VM runs.
- A **host** is a computer that runs VMs.
- A **cell** is a group of hosts with a control plane of its own. It starts its VMs, watches
  its hosts and restarts VMs without asking anybody.
- **Central** is where you create Machines. It chooses a cell for each, and moves
  Machines between cells.
- A **provider** connects ectobase with something else: here Ceph for disks, disks on the hosts
  themselves, EVPN for networks, and Cloud Hypervisor, which runs the VMs.

Here everything is in one Kubernetes cluster made by kind, and each "host" is a container:

```mermaid
flowchart TB
  central["central<br/>(ectobase-e2e-worker)"]
  central --- a["cell-a"]
  central --- b["cell-b"]
  a --- w2["host ectobase-e2e-worker2"]
  a --- w3["host ectobase-e2e-worker3"]
  b --- w4["host ectobase-e2e-worker4"]
```

[How ectobase works](https://ectobase.dev/how-it-works/) has the whole picture.

Next: [Start it](start.md).
