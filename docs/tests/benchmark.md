---
title: "Measure the downtime"
description: "The benchmark of live migrations, and how to compare two versions"
---

# Measure the downtime

`make e2e-bench` measures how long a guest stands still in a [live migration](live-migration.md), with real guests in an environment of its own. It takes
about 2.5 hours and wants the computer for itself. CI does not run it: on a shared machine the numbers mean nothing.

```sh
make e2e-bench                                      # 60 rounds or 110 minutes, then the removal
make e2e-bench E2E_BENCH_DIR=DIR CORE_DIR=../core   # results to DIR, core from a checkout
make e2e-bench-report E2E_BENCH_DIR=DIR BASELINE=OLD   # the statistics, and how they compare with those of OLD
```

On a kept environment with live migration on, for example five rounds:

```sh
make e2e-test E2E_LIVE_MIGRATION=1 E2E_RUN='^TestLiveMigrationBenchmark$$' E2E_BENCH_ROUNDS=5
```

Without `E2E_BENCH_DIR` the results are in `artifacts/bench/<time>/`. A directory that has results gets more.

## Compare two versions

Measure both in turns: old, new, new, old, with an environment and 30 rounds each. That takes about 4 hours. A drift of the machine then hits both alike, and
the two environments of a side show how much environments differ.

```sh
make e2e-bench-turns E2E_BENCH_DIR=DIR OLD='CEPH_DIR=../old-ceph' NEW='CEPH_DIR=../new-ceph CORE_DIR=../new-core'
make e2e-bench-compare E2E_BENCH_DIR=DIR   # the verdict again
```

The new version passes if its median is at most 1.10 times and its 95th percentile at most 1.20 times that of the old one. A turn that fails ends it.
`E2E_BENCH_TURNS="3-new 4-old"` runs those that are left.

## By the number of disks

```sh
make e2e-bench-volumes E2E_BENCH_DIR=DIR   # 1, 2, 4, 8, 16 and 24 disks, 20 moves each
```

It says how many disks a VM may have before its pause is longer than you accept. That is the number for
`--live-migration-max-volumes` of the two controller managers. The guest writes lightly, as heavy writes to 24 disks measure the computer
and not the move. It takes at most three hours and the environment. `E2E_BENCH_VOLUMES` and `E2E_BENCH_LOADS` choose others.

## What a round is

One migration for each case: a VM with one or with two disks in Ceph that writes lightly (one write of 4 KiB per disk every 10 ms) or heavily (32 writes at
once per disk). Each VM moves to and fro between the hosts of cell-a, because the host that it is on is drained. A drain moves every VM of a host, so the VMs
are measured one after the other, with an equal share of the time each.

The first migration with a problem, such as a lost write, a reboot or a way back, ends the benchmark.

!!! note

    Results from before the cells ran the Machines measured moves that central made. Do not compare with those.

## What is measured

`runs.jsonl` has a line for each migration:

| Field | Is |
|---|---|
| `pauseMS` | **the downtime**: the longest time that the guest did not run, as seen by a process in it that wakes every millisecond |
| `writeStallMS` | the longest time without an acknowledged write |
| `outageMS` | the longest time that a VM on a third host got no answer to a datagram every 5 ms, on that VM's clock |
| `hostPauseMS` | from the last processor time of the source to the first of the target, looked at every 10 ms, on the host's clock |
| `timeline`, `parts` | the steps that the control plane and the storage provider report, on the host's clock |
| `writes` | how many numbered records with a checksum each disk acknowledged, and how many of them are not in Ceph afterwards |
| `blocklisted` | every client that the migration put on Ceph's blocklist, with the times of the OSD maps that added and removed it |
| `blocklistAdded` | those still there 10 s after the provider owed no fence any more, and until when |
| `host` | the load of the machine meanwhile |

With a source that lets go by itself, `blocklisted` and `blocklistAdded` are empty.

The part `handoff` begins when the source is cut off or, for a provider that takes the word of the source's host, with that word. In the second case the letting
go itself is in `switch-to-handoff`. So compare the sum of the two.
