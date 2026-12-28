| 12 min (an estimate) |---
title: "Tests in VMs"
description: "A power failure of a host, and disks on the host itself, with whole machines as hosts"
---

# Tests in VMs

A container of kind cannot lose its power, and its disks are those of your computer. For that there are three
[tests with several machines](https://ectobase.dev/contribute/vm-tests/):

| Command | Tests | Machines | Takes about |
|---|---|---|---|
| `make test-vm` | crashes a host under a running VM and turns it on again | VMs only | 15 min |
| `make test-vm-ephemeral` | VMs whose disk is on their own host: reboots, a process that dies, a move | VMs or containers | 4 min |
| `make test-vm-ephemeral-loss` | such a VM when its host loses its power | VMs only | 5 min |

Three machines stand in for the cluster: `control` (Ceph, central, the cell's control plane), `hosta` and
`hostb`. On your computer they are NixOS VMs. A test needs `/dev/kvm` with nesting, 6 GiB of memory and no root. Run it in the shell of
`nix develop`.

The programs, charts and values are those of the other tests, at the pins of `flake.lock`
(`CORE_DIR=` and the others work here too). Only the wrapping differs: systemd
units run the containers' command lines (`charts.nix`), and openssl issues the
certificates (`pki.sh`). `setup.py` installs, and has what all tests share.

As there, the cell runs the Machines itself and recovers them. Central
gives one a new assignment only if the cell gave it back, as no healthy host there had room.

## The reboot test

After the installation the script makes and deletes a tenant's objects, pulls the
plug of a host, turns it on, and reads. All recovery is the system's own, with
the timings of the tests in kind. A host that was lost takes VMs again as soon as it is
back. That is safe: a lost run stays out by its entry on Ceph's blocklist, which does
not run out (until 2106).

1. **The host is back at once, three times.** The VM runs again on it, at the next
   epoch. The test fails if the host was declared lost, as that is case 2. The other host is
   full, and this one counts only once its plugins are well again. So the cell may give the
   VM back meanwhile, and then it starts with a new assignment. The `RESULT` lines say how
   often that was.
2. **The host stays away until it is declared lost.** The cell cuts the run off and
   starts the VM on the other host. Then the host comes back by itself, starts nothing
   old and takes a new VM at once. One of two hosts does not trip the mass-loss brake.
   The other host has room, so a new assignment is a failure here.

After every crash:

- *One at a time.* At no look does the VM have two assignments, or two runs with a host.
- *The data.* The VM writes a chain of records, each with the hash of the one
  before. Another VM is told of every record that Ceph acknowledged. All of them
  are on the image, read from Ceph itself, and nothing else is.
- *The old run's open session.* What ends it is the entry on Ceph's blocklist. The
  entry is older than the new run's key, so it was there before anybody could
  open the disk again.
- *The old run's key.* It opens no new session. This says nothing about an open one.
- *What is left.* On the host no mapping, device, tap, process or record of the old
  run; at Ceph no user, watcher or lock of it; in the APIs no object of it, and no Fence.
  The blocklist has one entry per ended run and nobody else's.
- *A lost host's run: a known gap of case 2.* Its cephx user stays for hours, as
  the cell gives the run's grant up once the host is cut off, and the host's word has
  no other way to the provider. The test
  accepts this one user only, with the caps that provider-ceph names, and tries a
  write with its key from the returned host. Ceph has to refuse it, and to take the
  same write from a user with a live run's caps. The run's block stays too, and for that
  the run's Fence in the cell. Nobody has anything to do about it: the host let go, and evpn
  has nothing left. provider-ceph ends the block and the user by itself, 3 to 4 hours later.
- *The end.* Once the tenants deleted their VMs, only the blocklist entries are left.
  The Fences and evpn's records go too.
- *The network.* The VM keeps its address, and a VM that never stopped reaches it.

The `RESULT` lines have the times: crash, host back, VM back, and when a host
counts as lost. So a slow machine can be told from a fault.

The VM is back about 30 s after the first crash and later after the next ones. That is
core's back-off (`--advance-backoff`): a VM that is lost again soon waits twice the
time between the two losses, 5 minutes at most.

### What it does not show

- **A write that is still on its way inside Ceph** when the host dies. The test has
  no means to hold one there.
- **That the blocklist entries go away.** provider-ceph ends them by itself, 3 to 4 hours
  later. The test does not run that long.
- **A host without any trace.** Each provider notes the ids of ended runs, so that it
  never starts them again. The Ceph plugin and evpn drop these marks at the next boot,
  and the test checks that. Cloud-hypervisor keeps them for good (its README says
  so), and they add up. The computelet's journal is a history too, and is not read.
- **Anything about etcd.** Both etcds of `control` run without syncing to the disk
  (`--unsafe-no-fsync`). `control` never crashes here, and on a busy disk every leader
  lost its Lease. Only the hosts crash, and they have no etcd.
- **A cell without central.** The cell recovers its Machine by itself, but central runs all
  the time. [CellRecoversAlone](scenarios.md#cell-recovers-alone) shows it without the ectobase central. evpn's
  controller keeps its state in the Kubernetes cluster under central in both.
- **Pods.** After an outage of the ectobase API, evpn's controller works again
  at once, but its pod shows not ready for three more minutes. No Service and no
  rollout rule depends on that today.

## The tests of local ephemeral disks

The disks of the VolumeClass `local-ephemeral` are files on the VM's own host, made by
[provider-local-ephemeral](https://github.com/ectobase/ectobase-provider-local-ephemeral).
They need XFS or btrfs. So each host has a file with an XFS file system in it. The file systems of your
computer do not matter.

`ephemeral.py` goes through one story with two VMs of the same image, and all hosts stay up:

1. `vm-e` boots from the image in the registry. There is no Ceph volume in this test.
2. `vm-f` starts on the same host while Ceph stands still. All its processes are frozen, so
   it does not refuse, it hangs. The second disk takes nearly nothing of the host's file
   system, and the image is there once.
3. `vm-e` reboots from inside, then is powered off and on. It is the same run, and what the
   guest wrote is there.
4. The process of `vm-f` is killed. The next run has a new disk, and the old one is gone.
5. The host is drained. `vm-e` moves offline, and has a new disk on the other host.
6. The VMs are deleted. The hosts have no disk, only the image, and the APIs and the
   provider no record.

`ephemeral-loss.py` has one VM, and its host crashes:

1. `vm-e` boots, and its guest writes to the disk.
2. The host crashes and stays away until it is lost. `vm-e` runs on the other one with a new
   disk. The Fence stays, only because that host is away: no block stands at any backend here.
3. The lost host comes back. Its plugin begins with empty records, deletes the disk that it finds, and
   keeps the image. The Fence goes, while `vm-e` runs on.
4. The VM is deleted, and nothing is left, as above.

Both check:

- *A new disk* means that the guest read all of it: it has the image's content, and zeros
  behind that. The firmware may write its variables to the image's boot partition, so up to
  four MiB of that may differ. The `RESULT` lines name them.
- *The blocks.* cloud-hypervisor's daemon has to see that a disk is a file. If it does not,
  the disk may have logical blocks of 4096 bytes, and an image partitioned for 512 does not
  boot. In a pod it sees only what its chart mounts. So its unit has the chart's mounts and
  nothing else below `/var/lib/ectobase`, and each new disk must have blocks of 512 bytes.
- *No disk is left* means that a host has exactly the disks and the VMs of the runs that are
  there, after every step.

### With containers as the machines { #containers }

`make test-vm-ephemeral` also runs with containers in place of the VMs `control`, `hosta` and `hostb`. That is how
CI runs it, as the group `vm-ephemeral`. The guests are VMs in both. On your computer the containers are in one VM:

```sh
VMTEST_MACHINES=containers make test-vm-ephemeral
```

Every check is the same. What is left out is [what all containers leave out](https://ectobase.dev/contribute/vm-tests/#containers): both hosts
have one kernel, so `vm-e` moves between two hosts, but not between two kernels.

The other two tests refuse containers. A host has to lose its power, and with it its kernel, what the kernel had
mapped and mounted, and what was not on the disk yet. When a container is stopped, its kernel runs on and keeps all of
that. GitHub's runners are VMs already, so with VMs as machines the guests are three levels deep. With an AMD
processor they are then too slow, and which processor a runner has is chance. So these two run on a developer's computer.
**Run them before a release, and before you change how a host comes back.** The groups `vm-reboot` and `vm-loss` start
them on a runner by name.

### The counter-check { #counter-check }

`ECTOBASE_VMTEST_UNSEEN=1 make test-vm-ephemeral` is the counter-check, to run by hand: the
daemon's unit has none of these mounts. It starts one VM only, and passes if that does
not boot or its disk has other blocks. That shows that the check above can fail.

### What it does not show

- **The container images of the provider, and what its pods mount.** Of all mounts only
  those of cloud-hypervisor's daemon for these disks are the chart's. The containers' command
  lines run as systemd units here. `make test-kind-ephemeral` shows the volumeplugin's. It
  needs a machine whose Docker storage is on btrfs or XFS, and stages one disk, without
  ectobase. The volumeprovider's image and pod are in no test.
- **A host without room.** The [simulator](https://ectobase.dev/providers/simulator/) of core has a scenario for that.
- **What a lost host still does.** It is switched off here. One that is only cut off would run
  its VM on, with a disk that nobody else has.
- **The records' API server away.** No VM with such a disk starts then. The records are in the
  Kubernetes cluster under central, which runs all the time.

## The volumeplugin in a kind cluster

```sh
make test-kind-ephemeral
```

This runs the volumeplugin of the disks on the hosts as a pod, with its real image and chart, in a small kind cluster of its own and without ectobase. It
stages a disk from a qcow2 image, restarts the pod and takes the disk away again. **Docker's storage has to be on btrfs, or on XFS with reflink.** The script looks at that
first. The cluster, the registry and its image go at the end, also after a failure.

## The guest alone

```sh
make guest-smoke
```

This boots the guest of the tests (`nix/guest.nix`) in Cloud Hypervisor as your user, without a network, and checks that it comes up. It takes less than a
minute once the guest is built.
