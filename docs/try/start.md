---
title: "Start it"
description: "Start the environment, and see what is in it"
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
2026/12/27 10:13:57 kubectl and ectoctl use the context ectobase-demo now, in /home/you/.kube/config
2026/12/27 10:13:57 contexts: ok
Next: https://e2e.ectobase.dev/try/start/#look-around
```

This takes about 10 minutes, and [longer the first time](index.md#the-first-time). It
made the cluster, a small Ceph, a registry with an image for VMs, central and two cells. It also
turned **live migration** on, which moves a VM while it runs. That is experimental, and off in a
normal installation.

## Look around { #look-around }

`make demo-up` added three contexts to your kubeconfig, as kind does:

```sh
kubectl config get-contexts -o name
```

```text
ectobase-demo
ectobase-demo-cell-a
ectobase-demo-cell-b
```

`ectobase-demo` is central, and the current one now. The others are the APIs of the two cells. All three have the
namespace `e2e`. `make demo-down` removes them, and makes the context that you had before the current one again.

You use two programs. **kubectl** creates, reads and deletes objects. **ectoctl** says why a VM waits, switches VMs
on and off, moves them, and does an operator's work. `nix develop` brings both, so stay in that shell, and enter it in
every new terminal. [Use ectoctl](https://ectobase.dev/get-started/ectoctl/) has all of its commands.

Central knows two cells:

```sh
ectoctl cell list
```

```text
NAME     LIFECYCLE   CONNECTED   TAKES VMS   HOSTS READY   LOST
cell-a   Active      yes         yes         2/2           -
cell-b   Active      yes         yes         1/1           -
```

A cell knows its hosts:

```sh
ectoctl --context ectobase-demo-cell-a host list
```

```text
NAME                   READY   LOST   DRAIN   CPU   MEMORY
ectobase-e2e-worker2   yes     no     -       …
ectobase-e2e-worker3   yes     no     -       …
```

Each cell has an API of its own, and that is where its hosts are. cell-b has only one host,
`ectobase-e2e-worker4`.

Next: [Your first VM](first-vm.md).
