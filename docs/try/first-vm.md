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
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl get machines
```

```text
volume.storage.ectobase.dev/web-root created
machine.compute.ectobase.dev/web created
machine.compute.ectobase.dev/web condition met
NAME   STATE     HOST                   RESPONSIBLE   AGE
web    Running   ectobase-e2e-worker2   cell-a        35s
```

Central chose the cell. The cell chose the host, made the disk ready there and started the VM.
`RESPONSIBLE` says who looks after the VM now: cell-a. You may have the other host of cell-a.

## Its console

```sh
demo console web -- ip -4 addr show dev eth0
```

```text
…
inet 10.30.0.2/24 …
…
```

This ran one command on the serial console of the VM. It has an address of the network.
To type there yourself, leave the command out. `ctrl-]` brings you back:

``` { .sh .not-tested }
demo console web
```

The VM is a very small Linux without a file system. It has a shell and the usual small tools,
and it uses its disk as a raw device.

## Switch it off and on

```sh
kubectl patch machine web --type=merge -p '{"spec":{"power":"Off"}}'
kubectl wait machine/web --for=jsonpath='{.status.state}'=Stopped --timeout=3m
kubectl get machine web
```

```text
machine.compute.ectobase.dev/web patched
machine.compute.ectobase.dev/web condition met
NAME   STATE     HOST                   RESPONSIBLE   AGE
web    Stopped   ectobase-e2e-worker2   cell-a        2m
```

The guest was asked to shut down, as with a power button. The VM keeps its place on the host.

```sh
kubectl patch machine web --type=merge -p '{"spec":{"power":"On"}}'
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=3m
```

```text
machine.compute.ectobase.dev/web patched
machine.compute.ectobase.dev/web condition met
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
