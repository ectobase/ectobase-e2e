---
title: "Look inside"
description: "What is stored where, and why a VM waits"
---

# Look inside

You start without any VM.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
```

## What is in central, and what in the cell

```sh
kubectl get machineinstances
```

```text
NAME     ROLE         STATE     CELL     HOST                   RESPONSIBLE   AGE
web.e1   Assignment   Running   cell-a   ectobase-e2e-worker2   cell-a        40s
```

```sh
kubectl --context cell-a get machineinstances
```

```text
NAME     ROLE         …
web.e1   Assignment   …
web.e2   Execution   Running   …
```

You write a Machine. Central writes an **assignment**: "cell-a has this VM". The cell copies it, and makes the
**execution** from it: the VM on one host. Only the cell knows what a host needs to run the VM, such as the
password for its disk.

The same goes for disks and networks. In both places there is one object for each disk and interface that
the VM may use:

```sh
kubectl --context cell-a get volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev
```

```text
…
volumeattachment.runtime.ectobase.dev/web.e2.root …
…
networkattachment.runtime.ectobase.dev/web.e2.net0 …
```

## Epochs

The number after `.e` is the **epoch**. Every time a VM gets a new place, it gets a higher one. Disks and
networks take only the highest epoch, which is how an old VM is kept out. With an assignment
central gives the cell a thousand of them, so that the cell can restart the VM without asking:

```sh
kubectl get machine web -o jsonpath='assignment {.status.epoch}, runs at {.status.executionEpoch}, the cell may go up to {.status.delegatedUpToEpoch}{"\n"}'
```

```text
assignment 1, runs at 2, the cell may go up to 1001
```

Move it to the other cell, and look again:

```sh
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
demo move web --to cell-b
kubectl get machine web -o jsonpath='assignment {.status.epoch}, runs at {.status.executionEpoch}, the cell may go up to {.status.delegatedUpToEpoch}{"\n"}'
```

```text
…
assignment 1003, runs at 1004, the cell may go up to 2003
```

cell-b got a new range. Nothing in cell-a can use it.

If the move took a minute, the VM had only just started: a guest that is still booting misses the request to
shut down, and is switched off after 60 seconds.

## Fences

```sh
kubectl get fences
```

```text
No resources found in e2e namespace.
```

A Fence cuts an old VM off that nobody can ask to stop, as in [Lose a host](lose-a-host.md). A move needs none, as the
old host says itself that it let go. The Fence of a lost host is in its cell
(`kubectl --context cell-a get fences`). That of a lost cell is in central.

## Why does it wait?

The conditions of the Machine say it. [examples/nowhere.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/nowhere.yaml) asks for a cell that does not
exist:

```sh
kubectl apply -f examples/nowhere.yaml
```

```sh
kubectl get machine nowhere -o jsonpath="$CONDITIONS"
```

```text
…
HostScheduled=False Unschedulable: no cell fits, of 2 looked at: 2 excluded by cell selector
…
```

Let it run anywhere, and it starts:

```sh
kubectl patch machine nowhere --type=merge -p '{"spec":{"cellSelector":null}}'
kubectl wait machine/nowhere --for=jsonpath='{.status.state}'=Running --timeout=5m
```

```text
machine.compute.ectobase.dev/nowhere patched
machine.compute.ectobase.dev/nowhere condition met
```

[examples/second.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/second.yaml) wants the disk that `web` has:

```sh
kubectl apply -f examples/second.yaml
```

```sh
kubectl get machine second -o jsonpath="$CONDITIONS"
```

```text
VolumesReady=False VolumeInUse: volume root: Volume web-root is held by Machine web
…
```

Only one VM has a disk at a time. Delete `web`, and `second` starts by itself:

```sh
kubectl delete machine web
kubectl wait machine/second --for=jsonpath='{.status.state}'=Running --timeout=5m
```

```text
…
machine.compute.ectobase.dev/second condition met
```

If the conditions are not enough, look at the events of the Machine, and at the logs of who is
responsible for it, central or its cell:

```sh
kubectl describe machine second
kubectl -n ectobase-system logs deployment/ectobase-controller-manager --tail=5
kubectl -n ectobase-cell-a logs deployment/ectobase-cell-controller-manager --tail=5
```

[Operate](https://ectobase.dev/operate/) in the documentation of ectobase explains the conditions and what to do about
each.

## Clean up

```sh
kubectl delete -f examples/second.yaml -f examples/nowhere.yaml -f examples/web.yaml --ignore-not-found
kubectl delete -f examples/network.yaml
```

You are through. [Remove the environment](remove.md), or leave it and try your own things: the files in
[examples](https://github.com/ectobase/ectobase-e2e/tree/main/examples) are a good start.
