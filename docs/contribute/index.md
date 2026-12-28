---
title: "Contribute"
description: "Build and check a change of this repository, and where the rules for it are"
---

# Contribute

The rules are those of ectobase: [Conventions](https://ectobase.dev/contribute/conventions/),
[Testing](https://ectobase.dev/contribute/testing/) and [Dependencies](https://ectobase.dev/contribute/dependencies/).
This page has what is different here. The repository releases nothing: the tests and the environment are used from `main`.

## Build and check

[Nix](https://nixos.org/download/) brings every tool:

```sh
nix develop
make build lint vet
make test              # the unit tests, without an environment
make guest-smoke       # boots the guest of the tests. Needs /dev/kvm
```

`make ci` lists what CI runs, and `make ci GROUP=<name>` runs a group as CI does.

| You changed | Run |
|---|---|
| a scenario, or `internal/harness` | the scenario against a kept environment, then `make e2e`: [Add or change a test](../tests/add.md) |
| a page under Try it, `examples/` or `cmd/ectoctl-demo` | `make test`, then `make demo-test` |
| another page | `nix run .#docs-serve` to see it, and `nix build .#docs` to check the links |
| a target of make, the help of a command, or `go.mod` | `make generated` |
| `nix/vmtest` | `make test-vm`, `make test-vm-ephemeral`, `make test-vm-ephemeral-loss` |

A pull request does not start the end-to-end tests by itself. Give it the label `e2e` if it changes the harness, a scenario, the
values, a page under Try it or a pin: [Continuous integration](ci.md).

## Follow core and the providers { #follow }

`flake.lock` pins core and each provider to a commit. `main` always names the last combination that passed the end-to-end tests,
and the workflow `bump-inputs` moves it by itself:

1. Each night it takes the newest `main` of all five repositories. If none of them has moved, or if this combination was tested
   before, it ends. A release of core starts it at once.
2. It runs the groups `e2e`, `live-migration`, `guide` and `vm-ephemeral` with them.
3. If they pass, it opens a pull request that moves the pins, or updates the open one. That merges by itself once its checks
   have passed.
4. If they fail, the pins stay, and an issue says so: [When the newest main fails](#newest-main).

By hand, without the tests:

```sh
make bump-inputs
```

This also moves core's ERI module in `go.mod`. It cannot take a commit that is on no branch at GitHub. Test such a one with
[`CORE_DIR=`](../tests/run.md#your-own-core).

The workflow `update-flake` moves nixpkgs, and with it Go and the other tools of this repository. The images of core and the providers are built with
the nixpkgs of their own repository.

Renovate moves Calico, the network of the cluster (`nix/calico.json`), with the label `e2e`, so that every scenario runs before you merge
it. The workflow `renovate-fixup` adds the hashes; by hand it is `make calico-hashes`. cert-manager comes with core, which
[pins it](https://ectobase.dev/contribute/dependencies/).

### When the newest main fails { #newest-main }

The issue with the label `e2e:newest-main` has the run, and for each repository the list of the commits since the pins. Each night that
fails adds a comment. The issue closes by itself when the newest `main` passes.

1. Read [the logs of the run](../tests/red.md). If it is not clear which repository is the reason, run `make bump-inputs` and put one
   repository back at a time, with `CORE_DIR=` and the [other variables](../tests/run.md#your-own-core).
2. Fix it there, or here if a test has to change with it. The next night tests the fix. To test it at once, or to repeat a
   run with the same commits, start the workflow by hand:

    ```sh
    gh workflow run bump-inputs.yml --repo ectobase/ectobase-e2e
    ```

### What the repository needs { #settings }

The settings are those of [core](https://ectobase.dev/contribute/releasing/#settings). For the pins to move by themselves:

| Setting | Value |
|---|---|
| Release App `ectobase-releaser` | installed on this repository too, with its two secrets. Without them the tests run each night, and the run says that the pins were not moved |
| Pull requests | allow auto-merge |
| Ruleset of `main` | requires the checks `result` and `pull-request`, and the review of a code owner with 0 approvals. `.github/CODEOWNERS` gives the files with the pins no owner, so that nobody has to review them |

If auto-merge or the checks are missing, the pull request waits for somebody to merge it. It is only made after the tests have passed.
