---
title: "Maintenance"
description: "Empty a host, take it away, and empty a cell"
---

# Maintenance

You start without any VM.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

## Empty a host

A host needs a new kernel, so its VMs have to leave. That is the cell's business, so you tell the cell. First
note which host has the VM, and which is the other one:

```sh
node=$(kubectl get machine web -o jsonpath='{.status.host}')
other=$(kubectl --context cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
echo "web is on $node, and can go to $other"
```

```text
web is on ectobase-e2e-worker2, and can go to ectobase-e2e-worker3
```

```sh
kubectl --context cell-a patch host "$node" --type=merge -p '{"spec":{"drain":true}}'
kubectl --context cell-a wait "host/$node" --for=condition=Drained --timeout=5m
kubectl wait machine/web --for=jsonpath='{.status.host}'="$other" --timeout=1m
```

```text
host.runtime.ectobase.dev/ectobase-e2e-worker2 patched
host.runtime.ectobase.dev/ectobase-e2e-worker2 condition met
machine.compute.ectobase.dev/web condition met
```

The cell moved the VM to its other host, live if it could, and puts no new VM on the drained one. Central was
not asked. Now you could restart the host. Then take it back into service:

```sh
kubectl --context cell-a patch host "$node" --type=merge -p '{"spec":{"drain":false}}'
```

## A VM that ectobase does not move

Some VMs should not be moved, but replaced: the nodes of a Kubernetes cluster, for example. A
controller makes a new node, empties the old one and deletes it. [examples/member.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/member.yaml)
is such a VM. It has `evictionStrategy: External`:

```sh
kubectl apply -f examples/member.yaml
kubectl wait machine/member --for=jsonpath='{.status.state}'=Running --timeout=5m
node=$(kubectl get machine member -o jsonpath='{.status.host}')
other=$(kubectl --context cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
kubectl --context cell-a patch host "$node" --type=merge -p '{"spec":{"drain":true}}'
```

```sh
kubectl get machine member -o jsonpath="$CONDITIONS"
```

```text
…
EvictionRequested=True HostDrain: host ectobase-e2e-worker3 is drained, and waits for the controller of the Machine to replace and delete it
```

`$CONDITIONS` comes from `hack/demo-env.sh` and prints the conditions of an object. The VM runs on, and says that it
should go. The host waits for it:

```sh
kubectl --context cell-a get host "$node" -o jsonpath="$CONDITIONS"
```

```text
…
Drained=False Draining: 1 instance(s) are still bound to the host; 1 of them stay until their controllers replace and delete the Machines (evictionStrategy External): e2e/member
…
```

You are the controller here. Delete the VM, and the host is empty:

```sh
kubectl delete -f examples/member.yaml
kubectl --context cell-a wait "host/$node" --for=condition=Drained --timeout=5m
```

## Take a host away

A Host is an object that you can delete, but only when nothing needs it any more. Try it with the other
host, which is in use:

```sh
kubectl --context cell-a delete host "$other"
```

```text
Error … something still depends on host … it is in service: set spec.drain, wait until it is Drained, and shut the machine down. …
```

The one that you just emptied can go. Shut the machine down first, or it registers again at once. Here a
"machine" is a container, so stop the program that speaks for the host, the computelet:

```sh
kubectl -n ectobase-cell-a scale deployment "ectobase-computelet-$node" --replicas=0
kubectl -n ectobase-cell-a wait --for=delete pod -l "ectobase.dev/computelet-host=$node" --timeout=2m
kubectl --context cell-a delete host "$node"
kubectl --context cell-a get hosts
```

```text
…
NAME                   CREATED AT
ectobase-e2e-worker2   2026-12-27T10:12:50Z
```

One host is left. Switch the other one on again. It registers itself as a new host:

```sh
kubectl -n ectobase-cell-a scale deployment "ectobase-computelet-$node" --replicas=1
until kubectl --context cell-a get host "$node" >/dev/null 2>&1; do sleep 2; done
kubectl --context cell-a wait "host/$node" --for=condition=Ready --timeout=5m
```

```text
…
host.runtime.ectobase.dev/ectobase-e2e-worker3 condition met
```

## Empty a cell

To empty a whole cell, tell central:

```sh
kubectl patch computecell cell-a --type=merge -p '{"spec":{"lifecycle":"Cordoned"}}'
```

A cell that is `Cordoned` gets no new VMs. Those that it has stay until you ask for a new place for
them. (To take a cell away for good, it goes on to `Draining` and then `Retired`.) You can ask for
many Machines at once, for example with a label. The value is any text, and a new value asks again:

```sh
kubectl annotate machines --all --overwrite compute.ectobase.dev/reschedule="$(date +%s)"
kubectl wait machine/web --for=jsonpath='{.status.host}'=ectobase-e2e-worker4 --timeout=5m
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=2m
```

```text
machine.compute.ectobase.dev/web annotated
machine.compute.ectobase.dev/web condition met
machine.compute.ectobase.dev/web condition met
```

`web` is in cell-b now. Put cell-a back into service:

```sh
kubectl patch computecell cell-a --type=merge -p '{"spec":{"lifecycle":"Active"}}'
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Lose a host](lose-a-host.md).
