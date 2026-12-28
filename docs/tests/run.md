---
title: "Run the tests"
description: "Run the end-to-end tests on your computer, with your own core or providers"
---

# Run the tests

Your computer needs what [Try it](../try/index.md#what-you-need) lists, and the tests [change the same things on
it](../try/your-machine.md). The containers take about 4.8 GiB of memory at their peak, VMs included. Keep 9 GiB free.

## A whole run

```sh
nix develop
make e2e
```

This checks your computer, makes the environment, runs [the scenarios](scenarios.md) and removes everything. With the images
built it takes about 45 minutes on a laptop with 16 threads. It ends with `ok` and `down: the host is clean`. After a failure the logs are in
`artifacts/`: see [When a run is red](red.md).

## Test a change of core or of a provider { #your-own-core }

The tests run what `flake.lock` pins. Give the directory of a checkout to build that instead:

```sh
make e2e CORE_DIR=../ectobase
```

| Variable | Repository |
|---|---|
| `CORE_DIR` | ectobase |
| `CEPH_DIR` | ectobase-provider-ceph |
| `CH_DIR` | ectobase-provider-cloud-hypervisor |
| `EVPN_DIR` | ectobase-provider-evpn |
| `EPHEMERAL_DIR` | ectobase-provider-local-ephemeral |
| `OVN_DIR` | ectobase-provider-ovn |

`LOCAL=1` takes all six from the directories beside this one, `../ectobase` and `../ectobase-provider-*`. A linked worktree
works too. Changes that are not committed count, but **files that git does not know are left out**: `git add` them.

`ectoctl` comes with the shell, from the pinned core. To have that of your checkout, enter the shell with
`nix develop --override-input ectobase git+file://$HOME/ectobase`. `hack/ci.sh ../ectobase guide` does both.

## Which images are built { #images }

Core and the providers publish the images of their `main` at `ghcr.io/ectobase`, with the commit as the tag. The start pulls an image
if exactly its commit is there, whether it is the pin or that of your checkout. All others come from Nix, which builds them if it has to:

- a checkout with changes that are not committed, or with a commit that is not on `main`,
- an image that is in `/nix/store` already,
- an image that is not published, or that cannot be read or pulled. That never stops the start.

A line for each image from Nix says why. To build all of them:

```sh
make e2e E2E_BUILD_IMAGES=1
```

Pulled images are not kept: each start loads about 700 MB again. With `E2E_BUILD_IMAGES=1` once, later starts take them from
`/nix/store`, until the pins move.

## While you work on something

An environment takes about 10 minutes to make. Keep one, and run a part of the tests against it:

```sh
make e2e-preflight      # check the computer
make e2e-up             # make the environment, and leave it running
make e2e-test           # the scenarios against it. They expect a new one
make e2e-logs           # collect its logs
make e2e-down           # remove it, and check that the computer is clean
```

`make e2e E2E_KEEP=1` keeps the environment after a whole run. It works for one year, and the tests in it for
90 days: they use the certificates that the hosts had at the start.
[Work in a kept environment](environment.md) says how to look around in it.

`E2E_RUN` chooses the tests, like `go test -run`. A `$` is written twice:

```sh
make e2e-test E2E_RUN='^TestE2E$$/^(Environment|GoldenPath)$$'
```

Some scenarios need an earlier one: most need the two VMs of GoldenPath, and those about outages need vm-a and vm-b on different
hosts, as OfflineMigration leaves them.

## The other tests in the same environment

| Command | Runs | Takes about |
|---|---|---|
| `make e2e-live-migration` | [live migration](live-migration.md), with a source that cannot let go, and between cells | 10 min |
| `make e2e-ovn` | [two VMs in a VPC of OVN](ovn.md), and their moves | 10 min |
| `make e2e-test E2E_RUN='^TestLiveMigrationRefused$$'` | a live move is refused where live migration is off. On a kept default environment | 2 min |
| `make demo-test` | [every command of the pages under Try it](add.md#the-pages) | 30 min |
| `make e2e-bench` | the [downtime benchmark](benchmark.md) | 2.5 hours |

The times are from a laptop with 16 threads and without building the images.

## Limits

`E2E_TIMEOUT`, 120 minutes, is for the start and the scenarios together. When it passes, the scenarios fail and the environment is
removed. An interrupt with ctrl-c does the same, and further ones are ignored until everything is gone.

[Commands and variables](../reference/commands.md) has all of them.
