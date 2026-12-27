---
title: "Add or change a test"
description: "Write a scenario, or a page under Try it whose commands are tested"
---

# Add or change a test

## Is it the right place?

An end-to-end run takes about an hour, so only what needs real parts belongs here: the charts, the certificates between the
components, the kernel, Ceph, the network and the hypervisor together. Core tests its decisions with models, unit tests and the
[simulator](https://ectobase.dev/providers/simulator/), and each provider tests its own backend.
[Testing](https://ectobase.dev/contribute/testing/) has the whole list.

## A scenario

1. Write `e2e/<name>_test.go` with the build tag `e2e` and one function `test<Name>`. Its comment says what the scenario does and,
   line by line, what must hold.
2. Add it to the list in `TestE2E` (`e2e/e2e_test.go`), at a place where what it needs is there. Before `CentralLoss` the scenarios are about
   planned work, from there on about outages.
3. Add it to `parts` in `hack/ci-groups.sh`, for the [split over two jobs](../contribute/ci.md#split). A check of the group `lint` fails if you
   forget that.
4. Run it alone against an environment that `make e2e-up` made, then all of them once:

    ```sh
    make e2e-test E2E_RUN='^TestE2E$$/^(Environment|GoldenPath|Name)$$'
    make e2e
    ```

5. Describe it in [The scenarios](scenarios.md).

### Rules

- **Leave the environment as you found it.** The next scenario finds vm-a and vm-b running, and on different hosts from OfflineMigration on.
  Give your own VMs names of their own, and delete them. `Cleanup` finds what is left.
- **Look at the backend.** The status of an object says what ectobase believes. Read the mappings in the kernel, the locks and the blocklist of
  Ceph, the processes on the host, and the data in the guest.
- **Wait for a condition, with a limit.** `eventually` and `waitMachine` say what they waited for and what they saw last. A fixed
  sleep is right only to show that nothing happens.
- **Look for new Fences, not for none.** A Fence of an earlier scenario may still be there for hours. `nothingFenced` compares with
  what was there before.
- **Undo an outage in `t.Cleanup`**, so that a failure in the middle does not take the logs and the removal with it.
- **Record durations, do not check them.** `record` writes them to `artifacts/record/`. A slow machine must not make a test red.

`e2e/helpers_test.go` and `e2e/release_test.go` have what most scenarios need:

| You want to | Use |
|---|---|
| make a network, a disk or a VM | `networkYAML`, `volumeYAML`, `machineYAML`, `pinnedMachineYAML` with `apply` |
| wait for a VM | `waitMachine` with `running`, `waitMigrated`, `waitNextRun` |
| run a command in a guest | `guest`, then `run` or `runRC` |
| check the data and the network | `writeData`, `readData`, `ping`, `bootID` |
| move a VM | `moveWithin`, `moveToCell` |
| look at mappings and users of Ceph | `waitMappings`, `mappingsOn`, `waitUser` |
| look at Fences | `fencedNow`, then `nothingFenced` or `onlyNewFence` |
| break and repair something | `PartitionHost`, `PartitionCell`, `StopCentral`, `CutVolumeProvider` of the harness, and their opposites |

## The pages under Try it { #the-pages }

Every command of the pages under [Try it](../try/index.md) is tested. `make demo-test` runs them in an environment of its own, and
compares what they print with what the page says (`TestGuide` in `e2e/guide_test.go`). `make demo-test E2E_REUSE=1` takes the environment of
`make demo-up`, which must have no VM.

Each page is one shell, and the pages run in the order of `Pages` in `internal/guide/guide.go`. In a page:

- A block `sh` is run, and the block `text` after it is what it prints. A failure of a command is a failure of the page, unless the text
  begins with `Error`.
- A block `{ .sh .not-tested }` is not run. The unit test has the list of those, so that no other command is left out by mistake.
- Each line of the text has to be there, in this order. Other lines may stand between them.
- A word with a digit stands for any word with a digit, and `…` for any words.
- A block with only `kubectl get` or `kubectl describe` is repeated until it fits, for up to 3 minutes.
- No comments in a block: zsh does not take them in a terminal.
- A block begins at the start of the line. In a list it would not be seen, and the unit test refuses it.

`make test` checks all of that without an environment. It also fails if a page uses an example that does not exist, or if no page uses a file of
`examples/`.

## A part of the environment

`UpSteps` in `internal/harness/up.go` has the steps of the start in order, and `downSteps` in `down.go` those of the removal. What the start
makes outside of the containers, the removal has to undo and `VerifyClean` has to check. Write it into [What it changes on your
computer](../try/your-machine.md) too, and into `hack/cleanup-host.sh`, which works without Go.
