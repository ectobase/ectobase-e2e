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
| a page under Try it, `examples/` or `cmd/demo` | `make test`, then `make demo-test` |
| another page | `nix run .#docs-serve` to see it, and `nix build .#docs` to check the links |
| a target of make, the help of a command, or `go.mod` | `make generated` |
| `nix/vmtest` | `make test-vm`, `make test-vm-ephemeral` |

A pull request does not start the end-to-end tests by itself. Give it the label `e2e` if it changes the harness, a scenario, the
values, a page under Try it or a pin: [Continuous integration](ci.md).

## Follow core and the providers { #follow }

`flake.lock` pins core and each provider to a commit. Each Monday the workflow `bump-inputs` opens a pull request that moves all of them to
their `main`. It says which commits it moves, and it has the label `e2e`, so the tests run with the new commits. By hand:

```sh
make bump-inputs
```

This also moves core's ERI module in `go.mod`. If the tests are red with the new pins, find the repository first: put one back at a time with
`CORE_DIR=` and the [other variables](../tests/run.md#your-own-core), or read the list of commits in the pull request.

`make bump-inputs` cannot take a commit that is on no branch at GitHub. Test such a one with `CORE_DIR=`.

The workflow `update-flake` moves nixpkgs, and with it Go and the other tools of this repository. The images of core and the providers are built with
the nixpkgs of their own repository.
