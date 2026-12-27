---
title: "Lose a cell"
description: "Cut a cell off from central, take it back, and give it up"
---

# Lose a cell

You start without any VM. A cell counts as lost only after it was silent for about two minutes, so some commands
here wait.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
demo console web -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
```

## Cut a cell off from central

Central runs, and cell-b does not reach it. Put the VM there first:

```sh
demo move web --to cell-b
boot() { demo console web -- cat /proc/sys/kernel/random/boot_id; }
before=$(boot)
demo break cell cell-b
kubectl wait computecell/cell-b --for=condition=Lost --timeout=5m
```

```text
…
cell-b no longer reaches central. Its hosts and VMs still run.
computecell.compute.ectobase.dev/cell-b condition met
```

After about two minutes central calls the cell lost. It does nothing else:

```sh
kubectl get machine web -o jsonpath="$CONDITIONS"
```

```text
…
Recovery=False AwaitingExclusion: epoch 4009 is not recovered: cell cell-b is Lost (loss 2c4952d6-b896-4d34-8fa3-34a7229ff255); confirm exclusion …
```

Central cannot know whether the cell burned down or only a cable is broken. If it is a cable, the VMs run and
nobody should touch them. So a person decides. Here it was the cable:

```sh
demo repair cell cell-b
kubectl wait computecell/cell-b --for=condition=Connected --timeout=5m
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
```

```text
cell-b reaches central again.
computecell.compute.ectobase.dev/cell-b condition met
it ran on
```

The VM noticed nothing. The cell stays lost until you take it back. Each loss has an ID, and you name it, so that
an old command never answers for a new loss:

```sh
loss() { kubectl -n ectobase-cells get lease cell-cell-b -o jsonpath='{.metadata.annotations.compute\.ectobase\.dev/lost}'; }
kubectl annotate computecell cell-b --overwrite compute.ectobase.dev/readmit="$(loss)"
while [ -n "$(loss)" ]; do sleep 2; done
echo "cell-b is back"
```

```text
computecell.compute.ectobase.dev/cell-b annotated
cell-b is back
```

## Give a cell up

The same again, but this time you decide that the cell is really gone:

```sh
demo break cell cell-b
until [ -n "$(loss)" ]; do sleep 2; done
echo "cell-b is lost: $(loss)"
```

```text
cell-b no longer reaches central. Its hosts and VMs still run.
cell-b is lost: f0a97358-bba6-4fe3-a858-15323ad1370c
```

You tell central that nothing of the cell runs any more. **In real life make sure of that first:** switch its hosts
off. Central believes you:

```sh
kubectl annotate computecell cell-b --overwrite compute.ectobase.dev/exclusion-confirmed="$(loss)"
kubectl wait machine/web --for=jsonpath='{.status.responsible.name}'=cell-a --timeout=10m
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
demo console web -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | head -n 1'
```

```text
computecell.compute.ectobase.dev/cell-b annotated
machine.compute.ectobase.dev/web condition met
machine.compute.ectobase.dev/web condition met
hello
```

Central fenced everything that cell-b could run of this VM, and gave the VM to cell-a. In truth cell-b still
runs, and so does the old VM in it. The fence keeps it from the disk and the network, so nothing is damaged.

When the cell comes back, it removes the old VM:

```sh
demo repair cell cell-b
kubectl wait computecell/cell-b --for=condition=Connected --timeout=5m
```

```sh
kubectl --context cell-b get machineinstances
```

```text
No resources found in e2e namespace.
```

Take the cell back:

```sh
kubectl annotate computecell cell-b --overwrite compute.ectobase.dev/readmit="$(loss)"
while [ -n "$(loss)" ]; do sleep 2; done
echo "cell-b is back"
```

```text
computecell.compute.ectobase.dev/cell-b annotated
cell-b is back
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Look inside](inside.md).
