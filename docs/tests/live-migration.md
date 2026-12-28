---
title: "Test live migration"
description: "Turn live migration on in the test environment, and what its scenarios check"
---

# Test live migration

!!! warning "Experimental"

    No combination of providers is released for [live migration](https://ectobase.dev/operate/live-migration/) yet, and it is off in a normal
    installation. Turn it on only for VMs that you can lose.

```sh
make e2e-live-migration                  # an environment with it on, the scenarios, and the removal
```

Or by hand:

```sh
make e2e-up E2E_LIVE_MIGRATION=1
make e2e-test E2E_LIVE_MIGRATION=1       # the scenarios against it, as often as you like
```

An environment keeps the setting with which it was made. `TestE2E` refuses one with live migration on, and the scenarios here refuse one without.
`make demo-up` has it on.

## What turns it on

| Component | Setting |
|---|---|
| Cloud Hypervisor | `disable-live-migration: false`, and a certificate for each host from the CA of its cell, in the Secret `ectobase-migration-<host>`. Each end checks the other with the CAs of all cells, which come from central. |
| Ceph | `--experimental-volume-writer-handoff` |
| evpn and core | nothing. The classes allow it (`manifests/central.yaml`), and evpn says for each interface whether it can |

The values are in `values/live-*.yaml`, the code in `internal/harness/live.go`. The start fails and names the component, unless every host and
the VolumePool then report that they support it. Every disk that can be written is behind a device-mapper device, which the removal takes away if a
failed run left it.

## Move a VM live by hand

If the host of a VM is drained, its cell moves it live to another host of the cell if it can, and offline if not. To another cell a person moves it.
No annotation names the cell: the selector of the Machine does.

```sh
kubectl -n e2e patch machines.compute.ectobase.dev demo --type merge \
  -p '{"spec":{"cellSelector":{"matchLabels":{"e2e.ectobase.dev/cell":"cell-b"}}}}'
kubectl -n e2e annotate machines.compute.ectobase.dev demo \
  compute.ectobase.dev/migrate=$(kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.epoch}') \
  compute.ectobase.dev/migrate-mode=Live
kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.migration}'
```

The selector counts for a later recovery too, so widen it again once the VM is there:

```sh
kubectl -n e2e patch machines.compute.ectobase.dev demo --type merge -p '{"spec":{"cellSelector":null}}'
```

`ectoctl move <name> --to cell-b --live` does all of that. [Move a VM](../try/move.md) shows it.

## The scenarios

`TestLiveMigration` in `e2e/livemigration_test.go` moves one VM live four times. In three of the moves it writes to its boot disk in Ceph all the
while, and in one to a disk that it got while it ran. In between it moves offline twice, for its interfaces.

### Within a cell

The host of the VM is drained, and the cell moves it to the other host. The test fails unless:

- every write that the disk acknowledged is on it, once and in order. The guest writes a chain of hashes, and the test reads it from Ceph itself;
- the guest keeps its boot ID and its counters in memory;
- a VM on a third host reaches it at the same IP and MAC;
- the processors of the two VMs never run at the same time;
- the target writes nothing before the source let go of the disk: its device and its writable mapping are gone from the host, and the lock and the watch
  of the image have passed over;
- no client is on Ceph's blocklist;
- a user who has the console of the VM open is told that the run is over, and types into the same guest at the target;
- the mapping, the user of Ceph, the units and the network device of the source go by themselves.

The durations, the downtime and the evidence are in `artifacts/record/live-migration-<time>.json`.

### With a disk that came while the VM ran

The VM gets a second disk while it runs (`e2e/livedisk_test.go`) and writes to it. Its host is drained, and it moves live with both disks. Then the disk is
taken away and given back. The VM keeps its boot ID through all of that. It finds the disk by its serial number each time. After the move the disk has every
write that it acknowledged. `arrivedSeconds` in `artifacts/record/live-disk.json` says how long the disk took to arrive.

### When something goes wrong with a disk

Three scenarios with the same VM. In each it is the same guest before and after, at the same epoch, and nothing is fenced.

- **The machine runtime is killed while it plugs a disk.** The host stops the VMM and kills the runtime at the moment in which the runtime has it on
  record that it plugs the disk, and not yet that the disk is in. The next runtime asks the VMM, and the guest has the disk once. The moment is short, so the
  scenario tries up to four times, and fails if it never hits it.
- **The guest does not let go of a disk.** Its ACPI event driver is unbound, so it does not hear that the disk is to leave. The VM runs on and writes to the
  disk, and the Machine says that the disk waits for the guest. Once the driver is back, the disk leaves by itself.
- **As many disks as a Machine may have**: 28 with its interface. The guest gets them all while it runs, the API refuses one more, and they leave again.

### With an interface that comes and goes while the VM runs

The same VM, and a second one on a network of its own (`e2e/liveinterface_test.go`). A VM gets a new interface only at its next start on a host, which a
move brings. So this is about what is said until then, and about taking one away:

- **Added.** The VM runs on without it. The Machine says in `LiveMigratable` that it cannot move live, and names the interface. Its host is drained, and
  the VM moves offline, once. Then it has the interface, and nothing is in the way of a live move any more.
- **Taken away.** The card leaves the guest while it runs, and the address is free. The first interface goes on.
- **Taken away from a guest that keeps the card.** The ACPI event driver is unbound, as for the disk. After about 10 seconds the network of the card is cut
  and the address is free all the same. The VM runs on, also when the guest sends through the dead card. It is switched off and on, and starts again at the
  same epoch, without the card.

`cutSeconds` in `artifacts/record/live-interface.json` says when the network was cut, and `cardLeftSeconds` how long a guest that listens takes.

### With a source that cannot let go

A process on the source keeps the disk open (`e2e/heldsource_test.go`). So the source does not let go within the deadline of the volumeprovider, and is
cut off. Here the source *must* be on the blocklist before the target writes. The cell gives up the source's grant without waiting for its host, and once the
device is closed, the host lets go. Only the block at Ceph is left. It ends by itself, up to 5 hours later. No run waits for that. `make
test-vm-block-ends` in the [Ceph provider](https://github.com/ectobase/ectobase-provider-ceph) shows it.

The guest keeps its memory if the Cloud Hypervisor provider reports that all writes are durable, and else starts again from its disk. `durableWrites` in
`artifacts/record/live-migration-held-source.json` says which it was.

### Between two cells

The VM moves from cell-a to cell-b, because its operator asks central for it. All checks of the first move hold here too. Besides:

- `status.responsible` says who has the VM, by the word of central and of the cells: cell-a before the move, nobody while the guest is on its way, cell-b
  after it;
- nothing of it stays in cell-a or attached at evpn, and nothing was fenced.

`artifacts/record/live-migration-between-cells-<time>.json` has the downtime beside that of the move within the cell. `Seen` in it says what the test read from
both cells at the same moment: the guests, the mappings and Ceph, but not the APIs of the two cells.

### Refused where it is off

`TestLiveMigrationRefused` is the other side: in a normal environment a `Live` move is `Blocked`, the condition says why, and nothing starts. CI runs it after
the other scenarios. By hand, on a kept environment without live migration:

```sh
make e2e-test E2E_RUN='^TestLiveMigrationRefused$$'
```
