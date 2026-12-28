---
title: "Continuous integration"
description: "What runs when, the end-to-end tests on GitHub, and what does not run there"
---

# Continuous integration

`hack/ci.sh` has what CI runs, in groups. A group is one job, and the same command runs it on your computer: `make ci GROUP=<name>`.
`.github/workflows/ci.yml` only chooses the groups. This works as in [core](https://ectobase.dev/contribute/ci/).

| Group | Runs | Checks |
|---|---|---|
| `lint` | always | the linters, the workflows and the scripts |
| `generated` | when ready | `go.mod`, `go.sum` and the help of the commands are current |
| `nix` | when ready | the site, the charts and the guest build. Every image and VM test evaluates |
| `govulncheck` | when ready | no known vulnerability that the code calls |
| `unit` | when ready | every Go test that needs no environment |
| `guest` | when ready | the guest of the tests boots, in a VM |
| `e2e` | weekly, nightly | [the scenarios](../tests/scenarios.md), and that a live move is refused |
| `live-migration` | weekly, nightly | [live migration](../tests/live-migration.md) |
| `guide` | weekly, nightly | [every command](../tests/add.md#the-pages) of the pages under Try it |
| `vm-ephemeral` | when ready, nightly | [disks on the hosts](../tests/vms.md#the-tests-of-local-ephemeral-disks), with containers as the hosts |

- **Always** means also for a draft. The job `result` of a draft fails, so that nobody merges it.
- **When ready** means each pull request that is ready for review, and each push to `main`.
- **Weekly** means Saturday on `main`, a pull request with the label `e2e`, and a run by hand.
- **Nightly** means with the newest `main` of core and the providers instead of the pins, if one of them has moved:
  [Follow core and the providers](index.md#follow).

`e2e`, `live-migration` and `guide` make a whole environment and take one to two hours each, too long for every pull request. A failure on `main` opens an
issue with the label `ci-failure`.

## Start the end-to-end tests { #start }

For a pull request, add the label `e2e`. It has to be ready for review. For `main` or another branch, in the browser: *Actions*, *ci*, *Run workflow*,
and `e2e` as the groups. Or:

```sh
gh workflow run ci.yml --repo ectobase/ectobase-e2e -f groups=e2e
```

`groups` takes several names, such as `e2e guide`, and also `draft`, `ready` and `weekly`.

`-f build-images=true` builds every image of core and the providers. Without it the tests [pull those that are published](../tests/run.md#images).

## The runner { #the-runner }

A hosted runner has 4 processors, 16 GB of memory and `/dev/kvm`, but not every kernel module is loaded, and the disk may be short. `hack/ci-runner.sh` makes it ready:

1. It checks that 37 GiB are free. If they are not, it deletes the preinstalled tools and all Docker images first.
2. It loads the kernel modules. Those that are missing, such as `rbd`, come from the package `linux-modules-extra` of the running kernel.
3. It opens `/dev/kvm` and `/dev/net/tun`, and raises the limits of inotify for five nodes of kind.

!!! danger "Not on your computer"

    The script may delete tools, and changes the kernel's settings as root. It refuses to run unless `GITHUB_ACTIONS` and `RUNNER_ENVIRONMENT` say that this is a
    hosted runner. So `make ci GROUP=e2e` ends at once on your computer. Run `make e2e` there: it needs none of this.

A failed job keeps `artifacts/` for 7 days, as `logs-<group>`. [When a run is red](../tests/red.md) says how to read it. It has no credentials: the harness removes them before
it writes a file.

## If a run does not fit { #split }

`e2e` has 180 minutes, with 140 for the build, the start and the scenarios. If that is too little, two jobs can share it. Each makes an environment of its
own, and together they run every scenario:

| Group | Scenarios |
|---|---|
| `e2e-planned` | CellIsolation, SameHostRecovery, TwoNetworks and ProviderIndependence |
| `e2e-outages` | CentralLoss, CellRecoversAlone, HostLoss and CellDisconnect |

Both also run Environment, GoldenPath, DrainOffline, OfflineMigration and Cleanup, because the others build on them. They run only by name:

```sh
gh workflow run ci.yml --repo ectobase/ectobase-e2e -f groups='e2e-planned e2e-outages'
```

To use them always, write `weekly` in place of `manual` for both in `hack/ci-groups.sh` and `manual` for `e2e`, and change the groups of the label in `ci.yml`.

## Called by core { #called-by-core }

The CI of core checks this repository out beside itself and calls:

```sh
hack/ci.sh ../ectobase
```

This runs the group `e2e` with that core and the pinned commits of the providers, and leaves the logs in `artifacts/`. A second word names another group, such as
`hack/ci.sh ../ectobase e2e-outages`.

## What does not run on GitHub

| Command | Why |
|---|---|
| `make test-vm`, `make test-vm-ephemeral-loss` | [a host loses its power](../tests/vms.md#containers), so the hosts have to be VMs, and the runner is a VM itself. The groups `vm-reboot` and `vm-loss` start them by name |
| `make test-kind-ephemeral` | it needs Docker's storage on btrfs or XFS, and a runner has ext4 |
| `make e2e-bench` | on a shared machine the numbers mean nothing |

[Tests in VMs](../tests/vms.md) and [Measure the downtime](../tests/benchmark.md) say how to run them. Run the first three before you merge a change of `nix/vmtest`, of the disks on the
hosts, or of how a host comes back.

## The pull request { #the-pull-request }

The workflow `pr` checks that the title is a [Conventional Commit](https://www.conventionalcommits.org/) and that every commit is signed off. The rules are those of
[core](https://ectobase.dev/contribute/conventions/).

## The other workflows

| Workflow | Does |
|---|---|
| `bump-inputs` | each night, tests the newest `main` of [core and the providers](index.md#follow), and moves the pins if it passes |
| `update-flake` | each Monday, a pull request that moves nixpkgs |
| `renovate-fixup` | adds the hashes to Renovate's pull request for Calico |
| `docs` | builds and publishes this site on each push to `main` |
| `labels` | creates the labels of `.github/labels.yml` |
| `scorecard` | the checks of OpenSSF |

The first three work as the release GitHub App of ectobase, so that CI runs on their commits. Without its secrets they end with a notice,
`bump-inputs` after the tests.
