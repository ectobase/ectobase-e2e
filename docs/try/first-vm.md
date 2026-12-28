---
title: "First VM"
description: "Start a VM, use its console, and switch it off and on"
---

# Your first VM

You start one VM, look at it, and switch it off and on.

## A network and a VM

A VM needs a network. [examples/network.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/network.yaml) is one:

```sh
kubectl apply -f examples/network.yaml
kubectl wait network/demo-net --for=condition=Ready --timeout=1m
```

```text
network.evpn.ectobase.dev/demo-net created
network.evpn.ectobase.dev/demo-net condition met
```

[examples/web.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/web.yaml) has the VM `web` and its boot disk, a Volume:

```sh
kubectl apply -f examples/web.yaml
ectoctl start web
```

```text
volume.storage.ectobase.dev/web-root created
machine.compute.ectobase.dev/web created
…
web runs on host ectobase-e2e-worker2 in the cell cell-a
```

The VM is to be on from the start, so here `ectoctl start` only waits until it runs, and shows what it waits for
meanwhile. Now look at it:

```sh
ectoctl status web
```

```text
web: Running
  Runs on       host ectobase-e2e-worker2 in the cell cell-a (epoch 2)
  Responsible   cell-a, which starts it, and recovers it if its host is lost
  …
  Disks         root: volume web-root, Available …
  Networks      net0: …
```

Central chose the cell. The cell chose the host, made the disk ready there and started the VM. Now
cell-a looks after it. You may have the other host of cell-a.

## Its console

```sh
ectoctl console web -- ip -4 addr show dev eth0
```

```text
…
inet 10.30.0.2/24 …
…
```

This ran one command on the serial console of the VM. It has an address of the network.
To type there yourself, leave the command out. The console follows the VM when it moves, and `ctrl-]` brings you back:

``` { .sh .not-tested }
ectoctl console web
```

The VM is a very small Linux without a file system. It has a shell and the usual small tools,
and it uses its disk as a raw device.

## Switch it off and on

```sh
ectoctl stop web
kubectl get machine web
```

```text
…
web is off
NAME   STATE     HOST                   RESPONSIBLE   AGE
web    Stopped   ectobase-e2e-worker2   cell-a        2m
```

The guest was asked to shut down, as with a power button. The VM keeps its place on the host.

```sh
ectoctl start web
```

```text
…
web runs on host ectobase-e2e-worker2 in the cell cell-a
```

Both commands set `spec.power` of the Machine and wait. This shows how you do the same with kubectl:

```sh
ectoctl stop web --dry-run
```

```text
kubectl … patch machine web --type=merge -p '{"spec":{"power":"Off"}}'
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
kubectl get machines
```

```text
No resources found in e2e namespace.
```

The guest was shut down first. Then the host let the disk go, and Ceph deleted it.

Next: [Disks](disks.md). When you are done with everything, [stop and remove it](remove.md).
