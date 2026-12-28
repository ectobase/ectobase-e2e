---
title: "Commands and variables"
description: "The targets of make, the variables that change them, and the small programs"
---

# Commands and variables

All of them run inside `nix develop`, at the root of the repository.

## make { #make }

--8<-- "docs/reference/make.txt"

## Variables { #variables }

Give them to make: `make e2e E2E_KEEP=1`.

### What is built

| Variable | Does |
|---|---|
| `CORE_DIR`, `CEPH_DIR`, `CH_DIR`, `EVPN_DIR`, `EPHEMERAL_DIR`, `OVN_DIR` | a directory with a checkout to build in place of the pinned commit: [Test a change](../tests/run.md#your-own-core) |
| `LOCAL=1` | all six from the directories beside this one |
| `E2E_NIX_FLAGS` | more flags for every call of `nix`. The variables above add to it |
| `E2E_BUILD_IMAGES=1` | builds every image. Otherwise those that core and the providers have published [are pulled](../tests/run.md#images) |

### The environment and the tests

| Variable | Default | Does |
|---|---|---|
| `E2E_KEEP=1` | off | `make e2e` leaves the environment |
| `E2E_KEEP_ON_FAILURE=1` | off | `make e2e-up` and `make demo-up` leave what a failed start made |
| `E2E_REUSE=1` | off | `make e2e` and `make demo-test` take the environment that runs. `make e2e-test` always does |
| `E2E_RUN` | `^TestE2E$`, `^TestLiveMigration$` with live migration on, and `^TestOVN$` with OVN | which tests run, like `go test -run` |
| `E2E_TIMEOUT` | `120m` | the time for the start and the scenarios together. Logs and removal have their own |
| `E2E_LIVE_MIGRATION=1` | off | [live migration](../tests/live-migration.md) on. Experimental |
| `E2E_LOCAL_EPHEMERAL=1` | off | disks on the hosts too, with the provider local-ephemeral. The registry then asks for no login, as this provider takes only public images |
| `E2E_OVN=1` | off | [OVN](../tests/ovn.md) as a second network provider beside evpn |
| `E2E_MIN_FREE_GIB` | `32` | the free disk space that the check before the start wants |
| `E2E_VERBOSE=1` | off | print every command that the harness runs, and the log of the builds |
| `testargs` | | more flags for `go test` |

### The benchmark

| Variable | Default | Does |
|---|---|---|
| `E2E_BENCH_DIR` | `artifacts/bench/<time>` | where the results go |
| `E2E_BENCH_ROUNDS` | `60` | how many rounds |
| `E2E_BENCH_BUDGET` | `110m` | no round starts later than this after the first |
| `OLD`, `NEW` | | what makes a side of `make e2e-bench-turns`, such as `CORE_DIR=../old-core` |
| `E2E_BENCH_TURNS`, `E2E_BENCH_TURN_ROUNDS` | `1-old 2-new 3-new 4-old`, `30` | the turns, and the rounds of each |
| `BASELINE` | | the directory with which `make e2e-bench-report` compares |

### The tests in VMs

| Variable | Default | Does |
|---|---|---|
| `VMTEST_MACHINES` | `vms`, and `containers` on a runner of GitHub | [what the machines are](../tests/vms.md#containers) |
| `ECTOBASE_VMTEST_UNSEEN=1` | off | [the counter-check](../tests/vms.md#counter-check) of `make test-vm-ephemeral` |

## ectoctl { #ectoctl }

The command line program of ectobase, from the pinned commit. [Use ectoctl](https://ectobase.dev/get-started/ectoctl/) describes it.

## ectoctl demo { #demo }

An extension of ectoctl with what only this environment can do, for the pages under [Try it](../try/index.md). It is not part of ectobase. The shell of
`nix develop` builds it from the sources here.

```text
--8<-- "docs/reference/ectoctl-demo.txt"
```

## e2e-env { #e2e-env }

`make` calls it. It makes and removes the environment:

| Command | Does |
|---|---|
| `e2e-env preflight` | check the computer: tools, devices, Docker, disk space, what an earlier run left |
| `e2e-env up` | make the environment and leave it running |
| `e2e-env contexts` | add its contexts to the kubeconfig that kubectl uses. `make demo-up` does that |
| `e2e-env down` | remove it and these contexts, and check that the computer is clean |
| `e2e-env logs` | collect its logs into `artifacts/<time>/` |
| `e2e-env go-timeout` | print the `-timeout` of `go test` that fits `E2E_TIMEOUT` |

## e2e-console { #e2e-console }

Runs a command on the serial console of a VM, through the machine runtime of its host. It is at `/opt/e2e/bin/e2e-console` on each host.
[Its console](../tests/environment.md#its-console) shows how to call it.

```text
--8<-- "docs/reference/e2e-console.txt"
```

It exits with the status of the command, or with:

| Status | Means |
|---|---|
| 254 | the console failed, or another session took it over, before the command was typed. Run it again |
| 255 | that happened later, or the call was wrong. The command may have run, so look before you run it again |

## Scripts { #scripts }

| Script | Does |
|---|---|
| `hack/cleanup-host.sh` | removes what a run left, with Docker and kind alone |
| `hack/ci.sh` | what [CI](../contribute/ci.md) runs |
| `hack/ci-runner.sh` | makes a runner of GitHub ready. It refuses to run anywhere else |
| `hack/bump-inputs.sh` | moves the pins, and prints what moved |
