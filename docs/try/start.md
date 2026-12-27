---
title: "Start it"
description: "Start the environment and connect a terminal to it"
---

# Start it

Check [what you need](index.md#what-you-need) first. Then get this repository and enter its shell:

``` { .sh .not-tested }
git clone https://github.com/ectobase/ectobase-e2e
cd ectobase-e2e
nix develop
```

## Start the environment

You are in a shell that has kubectl, kind and the other tools. Then:

``` { .sh .not-tested }
make demo-up
```

```text
…
2026/12/27 10:12:44 up: charts done in 50s
2026/12/27 10:13:57 up: ready done in 1m13s
2026/12/27 10:13:57 up: ok
Next: . hack/demo-env.sh, then https://e2e.ectobase.dev/try/first-vm/
```

This takes about 10 minutes. The first time it takes much longer, as it also builds every image. It
made the cluster, a small Ceph, a registry with an image for VMs, central and two cells. It also
turned **live migration** on, which moves a VM while it runs. That is experimental, and off in a
normal installation.

## Connect your terminal

```sh
. hack/demo-env.sh
```

Do this in every new terminal, at the root of the repository and inside `nix develop`. kubectl now has
three contexts: `central`, which is the default, `cell-a` and `cell-b`. Your own kubectl configuration
is not touched. There is also the command `demo`, for what is clumsy with kubectl.

## Look around

```sh
kubectl get computecells
```

```text
NAME     CREATED AT
cell-a   2026-12-27T10:11:50Z
cell-b   2026-12-27T10:11:55Z
```

Central knows two cells. A cell knows its hosts:

```sh
kubectl --context cell-a get hosts
```

```text
NAME                   CREATED AT
ectobase-e2e-worker2   2026-12-27T10:12:50Z
ectobase-e2e-worker3   2026-12-27T10:12:51Z
```

Each cell has an API of its own, and that is where its hosts are. cell-b has only one host,
`ectobase-e2e-worker4`.

Next: [Your first VM](first-vm.md).
