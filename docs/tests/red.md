---
title: "When a run is red"
description: "Read the failure of an end-to-end test, and tell a bug from a slow machine"
---

# When a run is red

## Find the first failure

The scenarios build on each other, so only the first failure counts. Search the output for `--- FAIL`. The line above it says what the
test waited for and what it saw last:

```text
--- FAIL: TestE2E/HostLoss (312.40s)
```

If there is no such line, the environment did not start. The last line `up: <step>: …` names the step:
[It starts, and then fails](../try/troubleshoot.md#it-starts-and-then-fails).

If the scenarios passed and the run is red, the removal failed: `the host is not clean` lists what is left. That can be a bug of
ectobase, such as a disk that no host let go of. Remove it with `hack/cleanup-host.sh`.

## What a run leaves behind { #what-a-run-leaves-behind }

A failure writes `artifacts/<UTC time>/`. `make e2e-logs` does the same for an environment that runs.

| File | What is in it |
|---|---|
| `pods.txt`, `events.txt` | every pod and event of the cluster |
| `certificates.txt` | whether cert-manager issued every certificate |
| `<namespace>-<pod>.log`, `.previous.log` | the log of every pod of ectobase and the providers, and of its container before a restart |
| `central-<resource>.yaml` | central's objects: Machines, assignments, grants, Fences, Volumes, pools |
| `cell-a-<resource>.yaml`, `cell-b-…` | the cell's own objects: the runs, their grants, Fences, Hosts |
| `cell-a-cellconfiguration.yaml`, `cell-a-cell-leases.yaml`, `cell-a-cell-readyz.txt`, `cell-a-cell-metrics.txt` | the settings, Leases, health and metrics of a cell |
| `central-cell-leases.yaml` | the cells' heartbeats, with the marks of a loss |
| `central-provider-leases.yaml` | the providers' reports |
| `networkpolicies.yaml`, `<host>-iptables.txt` | whether a cell or a host is still cut off |
| `<host>-vm-units.log`, `<host>-units.txt` | the VMs of a host as systemd sees them |
| `<host>-links.txt` | the network devices of a host |
| `ceph.txt`, `ceph-container.log` | the state of Ceph, its blocklist, users and namespaces |
| `registry.log`, `central-endpoint.log` | the two helpers |
| `host-rbd.txt` | the disks that your kernel has mapped |

Credentials are replaced by `(removed)`. `artifacts/record/` has what a run measured: pings that were lost, durations, what failed while
central was away. These numbers are observations. No test fails because of them.

## Follow one Machine

1. Read its `status` in `central-machines.compute.ectobase.dev.yaml`: `state`, `host`, `responsible` and the conditions. They say who has
   to act.
2. If the cell is responsible, read `cell-a-machineinstances.runtime.ectobase.dev.yaml` for the run `<name>.e<executionEpoch>`, and the
   log of `ectobase-cell-controller-manager` or `ectobase-cell-scheduler` in the cell's namespace.
3. If a disk or an interface is not ready, read the grants in `cell-a-volumeattachments…` and `cell-a-networkattachments…`, then the log of the
   plugin on that host.
4. If the VM does not start on its host, read the log of its computelet, and `<host>-vm-units.log`.

[Machines that wait](https://ectobase.dev/operate/machines/) explains the conditions.

## A bug, or a slow machine?

| You see | It is mostly |
|---|---|
| `waited …` for something that is there in the logs, shortly later | a slow machine. Compare the durations of the scenarios with [an earlier run](#durations) |
| `E2E_TIMEOUT (…) passed` | a slow machine, or a hang before it: look for the scenario with the longest time |
| a new Fence, a client on Ceph's blocklist, two mappings, lost data | a bug, also when it happens once in many runs. Never retry it away |
| the same failure with the commits of `flake.lock` | a bug that is not from your change |
| `Lost` hosts or cells that nobody cut off, elections that change | the disk or the processor was too slow for a Lease of 30 seconds |

CI does not run these tests a second time, so that a rare failure is seen.

### Durations { #durations }

On a laptop with 16 threads, with the images built: 9 to 14 minutes for the start, and about 31 minutes for twelve of the
scenarios. Each `--- PASS` line has its own time.

## Look at it while it is broken

Run it again and keep the environment:

```sh
make e2e E2E_KEEP=1
```

The VMs stay as the failed scenario left them. [Work in a kept environment](environment.md) has the commands. Remove it with
`make e2e-down` before the next run.

A failed start is removed at once. `E2E_KEEP_ON_FAILURE=1 make e2e-up` keeps that too.

## In CI

A failed job has the same files as an artifact, `logs-<group>`, for 7 days. [Continuous integration](../contribute/ci.md) says how
to run one group again.
