---
title: "The scenarios"
description: "What each end-to-end scenario does and what must hold"
---

# The scenarios

`TestE2E` in `e2e/e2e_test.go` runs these in order, in one environment. They build on each other, so the first failure ends
the run. Two VMs go through most of them: `vm-a`, which is moved and recovered, and `vm-b`, which pings it.

[Live migration](live-migration.md) is off here, as it is in a normal installation, so every move is offline.

| | Scenario | Shows |
|---|---|---|
| 1 | [Environment](#environment) | the hosts are ready, and a cell reaches only what it may |
| 2 | [GoldenPath](#golden-path) | a VM from an image, with a network, through a power cycle |
| 3 | [CellIsolation](#cell-isolation) | a cell reads and writes nothing of another cell or of central |
| 4 | [DrainOffline](#drain-offline) | a drained host is emptied by its cell |
| 5 | [OfflineMigration](#offline-migration) | a new place on request, and a data disk that is added and taken away |
| 6 | [SameHostRecovery](#same-host-recovery) | a VM that died starts again on the same host, without a second writer |
| 7 | [TwoNetworks](#two-networks) | a VM with two interfaces |
| 8 | [ProviderIndependence](#provider-independence) | an outage of one provider blocks only who needs it |
| 9 | [CentralLoss](#central-loss) | the VMs run on without central |
| 10 | [CellRecoversAlone](#cell-recovers-alone) | a cell recovers a VM without central |
| 11 | [HostLoss](#host-loss) | a lost host's VM is cut off and started elsewhere |
| 12 | [CellDisconnect](#cell-disconnect) | a cell that is cut off, lost, given up and taken back |
| 13 | [Cleanup](#cleanup) | nothing is left |

## Environment { #environment }

Every host is Ready through its cell, and each cell's egress policy holds, checked from new pods in its namespace. A cell
reaches its own cell-apiserver and the external address of central. It does not reach the kube-apiserver of the cluster,
except for its agent, nor central's Services in the cluster, nor the cell-apiserver of the other cell.

## GoldenPath { #golden-path }

A Network, boot disks made from an image, DHCP, a ping between two VMs, and data that is still there after a power cycle.
Central has the assignment, and the cell has the run. The run's grant of the disk is authorized for this host as it is
registered now. Its credential is not in the connection context, no other host can read it, and central does not have it.

## CellIsolation { #cell-isolation }

A cell-apiserver accepts only the certificates of its own cell. In central, the certificate that a cell's agent really uses
reads and writes only the objects of that cell: not the other cell's, not its grants, not central's own. No cell changes an
assignment that was made, or says in central which host has a disk or an interface.

A user with the right to it opens the console of vm-a with `ectoctl`, through central. A second session takes over from the
first. A user without the right is refused.

## DrainOffline { #drain-offline }

vm-a moves offline next to vm-b. Then a host is drained, and its cell moves the VM there offline, without central. Neither
leaves a Fence or an entry on Ceph's blocklist. The same goes for every planned move, for a VM that crashed and for one
that is deleted.

## OfflineMigration { #offline-migration }

vm-a gets a new place on request (`compute.ectobase.dev/reschedule`), on any other host of either cell, and is brought back.
Then a data disk is added while it runs. The VM gets it at once, without a reboot, and finds it by its serial number, which
is the beginning of the Volume's UID. After an offline move the disk is there with its data. Then it is taken away while
the VM runs.

## SameHostRecovery { #same-host-recovery }

The process of a VM on cell-b is killed. The one host of cell-b is the only place where it can go. The kernel's mapping of
the disk outlives the process. First the host lets go of the dead run, and only then does the cell grant the next one, on the
same host. There is no Fence and nothing on Ceph's blocklist, and the data is intact. The disk never has two mappings, two
lock owners, or two epochs that watch it.

## TwoNetworks { #two-networks }

A VM with an interface on each of two networks gets the address of each, and reaches another VM over each. Its devices go
with it.

## ProviderIndependence { #provider-independence }

Two new VMs for each outage, one with a disk in Ceph and one with that and an interface of evpn:

| | Ceph is away | evpn is away |
|---|---|---|
| Ceph, no network | waits, and names the VolumePool | runs |
| Ceph and evpn | waits, and names the VolumePool | waits, and names the plugin |

Then the volumeprovider is scaled to 0. And the one host of cell-b loses its volumeplugin: cell-b gives back a VM that may
run only there, and it stays with central until that host is well. The VMs that run notice nothing, and every VM that waited
runs once the provider is back, without anybody touching it.

## CentralLoss { #central-loss }

Central is away for five minutes: its external address is stopped, and its ectobase API server and controller manager are
scaled to 0. For the first two minutes the kube-apiserver under it is stopped as well. The VMs run on and reach each other
across hosts, while the agent of cell-a and a computelet restart. Afterwards everything goes on: no cell is lost, nothing
moved, and a power cycle completes.

## CellRecoversAlone { #cell-recovers-alone }

The ectobase of central is away again, and a host of cell-a is lost. The cell cuts its VM off and runs it on the other host,
with its address and data. The host comes back and lets go. All of that is over before central is back, and then nobody has
anything to do about the cell's Fence.

The Kubernetes cluster under central stays up in this scenario. The controller of evpn keeps its state there, and without it
no cell can cut a network interface off.

## HostLoss { #host-loss }

A host loses the way to its cell-apiserver, and nothing else. The cell makes a Fence and recovers the VM. The old VM still
runs, but is cut off: nothing that it sends reaches vm-b, and it writes nothing. Ceph blocks the clients of its disk and not
the host.

The host comes back by itself, lets go of the VM that runs elsewhere now, and takes VMs again. The Fence says that the host is
lost, and later that it is healthy. `artifacts/record/host-loss.json` says what is left at Ceph then.

## CellDisconnect { #cell-disconnect }

1. A VM moves offline to cell-b. Its instance and grants belong to cell-b alone, and once central retired the old ones, they
   are gone for cell-a too.
2. cell-b is cut off from central for longer than its grace. Its VM runs on. The cell is Lost, nobody fences or recovers
   anything, and a VM that may run only in cell-b is not placed.
3. The connection is back. The cell still runs its VM, also through a power cycle, and stays Lost until the operator acts.
4. A confirmation that names another loss does nothing. The one that names this loss fences the VM and recovers it in cell-a.
   cell-b says on central's Fence that it has nothing left of the VM.
5. cell-b is taken back, and the VM that waited for it runs there.

## Cleanup { #cleanup }

The VMs are deleted, and nobody holds anything any more: not central, the cells' allocation records, evpn's records, Ceph or the
hosts. The Fences go with their VMs, although Ceph still blocks.

This scenario only looks. It removes nothing by itself, so what it finds is a leak.

## About Fences in the tests

A Fence ends by itself ([A Fence that stays](https://ectobase.dev/operate/fences/#a-fence-that-stays)). For a run on a lost host,
Ceph blocks the old client until every OSD shows that it can write no more. That takes up to 5 hours, and the Fence stays as long
as the VM is on that assignment. No scenario waits for it. They check that:

- nobody else has anything to do: `HostHealthy` is `True`, and `Lifted` is `False` with the reason `EndsByItself`;
- a cell's Fence goes once the assignment has left the cell;
- central's goes with the Machine.

So a scenario that must not fence anything looks for *new* Fences, and not for none.

## Not tested here

- **The loss of the Kubernetes under central and the cells for longer.** The control plane node runs only Kubernetes, so that a
  test could stop it alone. There is no such test yet.
- **What needs a power failure of a host.** The [tests in VMs](vms.md) have that.
