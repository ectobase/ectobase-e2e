# The reboot test

`make test-vm` crashes a host under a running VM and turns it on again, which
kind's containers cannot do. Three NixOS VMs on your machine stand in for the
cluster: `control` (Ceph, central, the cell's control plane), `hosta` and
`hostb`. It needs `/dev/kvm` with nesting, 6 GiB of memory and about 30
minutes, and no root. Run one at a time.

The binaries, charts and values are the suite's, at the pins of `flake.lock`
(`CORE_DIR=` and the others work here too). Only the wrapping differs: systemd
units run the containers' command lines (`charts.nix`), and openssl issues the
certificates (`pki.sh`). `setup.py` installs, `reboot.py` is the test.

Delegation is on in this installation, for case 3. It is off by default in the charts
and in the suite.

## What it shows

After the installation the script makes and deletes a tenant's objects, pulls the
plug of a host, turns it on, and reads. All recovery is the system's own, with
the timings of the kind suite, but for the quarantine of a host that was lost. It is
5 minutes here and 3 hours there, so that the test sees the host take a VM again. A
shorter one is safe: a lost run stays out by its entry on Ceph's blocklist, which does
not run out (until 2106), and not by the quarantine.

1. **The host is back at once, three times.** The VM runs again on it, at the next
   epoch. The test fails if the host was declared lost, as that is case 2.
2. **The host stays away until it is declared lost.** The VM moves to the other
   host. Then the host comes back by itself, starts nothing old and takes a new
   VM once its quarantine is over. One of two hosts does not trip the mass-loss brake.
3. **The same for a delegated Machine**, which its cell recovers by itself, not
   central (`spec.recovery.delegated` of its MachineClass).

After every crash:

- *The data.* The VM writes a chain of records, each with the hash of the one
  before. Another VM is told of every record that Ceph acknowledged. All of them
  are on the image, read from Ceph itself, and nothing else is.
- *The old run's open session.* What ends it is the entry on Ceph's blocklist. The
  entry is older than the new run's key, so it was there before anybody could
  open the disk again.
- *The old run's key.* It opens no new session. This says nothing about an open one.
- *What is left.* On the host no mapping, device, tap, process or record of the old
  run; at Ceph no user, watcher or lock of it; in the APIs no object of it.
  Only the Fence of a run whose host was lost stays, until its Machine is deleted.
  The blocklist has one entry per ended run and nobody else's.
- *A lost host's run: a known gap of case 2.* Its cephx user stays until the volume is
  deleted, as the host's word that would end it has no way to the provider any more. The test
  accepts this one user only, with the caps that provider-ceph names, and tries a
  write with its key from the returned host. Ceph has to refuse it, and to take the
  same write from a user with a live run's caps. The run's block stays too. Once
  provider-ceph ends blocks without anybody's word, this exception goes.
- *A lost host's run of a delegated Machine.* The cell keeps the run's grant until the
  host is back and let go of it. So no user may be left some minutes later (case 3 has
  no exception), and no Fence either. The block stays.
- *The end.* Once the tenants deleted their VMs, only the blocklist entries are left.
- *The network.* The VM keeps its address, and a VM that never stopped reaches it.

The `RESULT` lines have the times: crash, host back, VM back, and when a host
counts as lost. So a slow machine can be told from a fault.

The VM is back about 30 s after the first crash and later after the next ones. That is
core's back-off (`--advance-backoff`): a VM that is lost again soon waits twice the
time between the two losses, 5 minutes at most.

## What it does not show

- **A write that is still on its way inside Ceph** when the host dies. The test has
  no means to hold one there.
- **That the blocklist entries go away.** They last until 2106 today.
- **A host without any trace.** Each provider notes the ids of ended runs, so that it
  never starts them again. The Ceph plugin and evpn drop these marks at the next boot,
  and the test checks that. Cloud-hypervisor keeps them for good (its README says
  so), and they add up. The computelet's journal is a history too, and is not read.
- **Anything about etcd.** Both etcds of `control` run without syncing to the disk
  (`--unsafe-no-fsync`). `control` never crashes here, and on a busy disk every leader
  lost its Lease. Only the hosts crash, and they have no etcd.
- **A cell without central.** Case 3 shows that the cell recovers its Machine by itself,
  but central runs all the time, and evpn's controller keeps its state there.
- **Pods.** After an outage of the ectobase API, evpn's controller works again
  at once, but its pod shows not ready for three more minutes. No Service and no
  rollout rule depends on that today.
