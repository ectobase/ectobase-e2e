---
title: "Maintenance"
description: "Empty a host, take it away, and empty a cell"
---

# Maintenance

You start without any VM.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
ectoctl start web
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

## Empty a host

A host needs a new kernel, so its VMs have to leave. That is the cell's business, so you tell the cell. First
note which host has the VM, and which is the other one:

```sh
node=$(kubectl get machine web -o jsonpath='{.status.host}')
other=$(kubectl --context ectobase-demo-cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
echo "web is on $node, and can go to $other"
```

```text
web is on ectobase-e2e-worker2, and can go to ectobase-e2e-worker3
```

```sh
ectoctl --context ectobase-demo-cell-a host drain "$node" --yes
kubectl wait machine/web --for=jsonpath='{.status.host}'="$other" --timeout=1m
```

```text
ectobase-e2e-worker2 is empty
…
machine.compute.ectobase.dev/web condition met
```

Without `--yes`, ectoctl says what the command does, and asks. Commands for operators do that.

The cell moved the VM to its other host, live if it could, and puts no new VM on the drained one. Central was
not asked. Now you could restart the host. Then take it back into service:

```sh
ectoctl --context ectobase-demo-cell-a host undrain "$node" --yes
```

## A VM that ectobase does not move

Some VMs should not be moved, but replaced: the nodes of a Kubernetes cluster, for example. A
controller makes a new node, empties the old one and deletes it. [examples/member.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/member.yaml)
is such a VM. It has `evictionStrategy: External`:

```sh
kubectl apply -f examples/member.yaml
ectoctl start member
node=$(kubectl get machine member -o jsonpath='{.status.host}')
other=$(kubectl --context ectobase-demo-cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
ectoctl --context ectobase-demo-cell-a host drain "$node" --yes --wait=false
```

```sh
ectoctl status member
```

```text
member: Running
…
It waits:
- its host waits for this VM's controller to replace it (evictionStrategy: External)
machine member: EvictionRequested=True/HostDrain
…
What to do: check the drain and the VM's current placement with its controller.
```

The VM runs on, and says that it should go. The line with `EvictionRequested=True/HostDrain` is the condition of the
Machine, for those who want to look it up. The host waits for the VM:

```sh
kubectl --context ectobase-demo-cell-a get host "$node" -o jsonpath='{.status.conditions[?(@.type=="Drained")].message}{"\n"}'
```

```text
1 instance(s) are still bound to the host; 1 of them stay until their controllers replace and delete the Machines (evictionStrategy External): e2e/member
```

You are the controller here. Delete the VM, and the host is empty:

```sh
kubectl delete -f examples/member.yaml
kubectl --context ectobase-demo-cell-a wait "host/$node" --for=condition=Drained --timeout=5m
```

## Take a host away

A Host is an object that you can delete, but only when nothing needs it any more. Try it with the other
host, which is in use:

```sh
kubectl --context ectobase-demo-cell-a delete host "$other"
```

```text
Error … something still depends on host … it is in service: set spec.drain, wait until it is Drained, and shut the machine down. …
```

The one that you just emptied can go. Shut the machine down first, or it registers again at once. Here a
"machine" is a container, so stop the program that speaks for the host, the computelet:

```sh
kubectl -n ectobase-cell-a scale deployment "ectobase-computelet-$node" --replicas=0
kubectl -n ectobase-cell-a wait --for=delete pod -l "ectobase.dev/computelet-host=$node" --timeout=2m
kubectl --context ectobase-demo-cell-a delete host "$node"
kubectl --context ectobase-demo-cell-a get hosts
```

```text
…
NAME                   CREATED AT
ectobase-e2e-worker2   2026-12-27T10:12:50Z
```

One host is left. Switch the other one on again. It registers itself as a new host:

```sh
kubectl -n ectobase-cell-a scale deployment "ectobase-computelet-$node" --replicas=1
until kubectl --context ectobase-demo-cell-a get host "$node" >/dev/null 2>&1; do sleep 2; done
kubectl --context ectobase-demo-cell-a wait "host/$node" --for=condition=Ready --timeout=5m
```

```text
…
host.runtime.ectobase.dev/ectobase-e2e-worker3 condition met
```

## Empty a cell

To empty a whole cell, tell central:

```sh
ectoctl cell cordon cell-a --yes
```

A cell that is `Cordoned` gets no new VMs. Those that it has stay until you ask for a new place for
them. (To take a cell away for good, it goes on to `Draining` and then `Retired`.) You can ask for
many Machines at once, for example with a label. The value is any text, and a new value asks again:

```sh
kubectl annotate machines --all --overwrite compute.ectobase.dev/reschedule="$(date +%s)"
kubectl wait machine/web --for=jsonpath='{.status.host}'=ectobase-e2e-worker4 --timeout=5m
ectoctl start web
```

```text
machine.compute.ectobase.dev/web annotated
machine.compute.ectobase.dev/web condition met
web runs on host ectobase-e2e-worker4 in the cell cell-b
```

`web` is in cell-b now. Put cell-a back into service:

```sh
ectoctl cell activate cell-a --yes
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Lose a host](lose-a-host.md).
