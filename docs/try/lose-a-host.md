---
title: "Lose a host"
description: "Cut a host off, see its VM come back elsewhere, and stop central"
---

# Lose a host, and central

You start without any VM. On this page you break things, and wait: a host counts as lost only
after it was silent for more than two minutes.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
ectoctl start web
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
ectoctl console web -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
node=$(kubectl get machine web -o jsonpath='{.status.host}')
other=$(kubectl --context ectobase-demo-cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
run=$(kubectl get machine web -o jsonpath='{.status.executionEpoch}')
```

## Lose a host

You cut the host off from its cell. That is the harder case than a power failure: the cell hears
nothing, and cannot know that the VM still runs there. (The hosts here share your computer's kernel, so
really killing one would leave things behind on it.)

```sh
ectoctl demo break host "$node"
kubectl --context ectobase-demo-cell-a wait "host/$node" --for=condition=Lost --timeout=5m
```

```text
ectobase-e2e-worker2 no longer reaches the API of cell-a. Its VMs still run.
host.runtime.ectobase.dev/ectobase-e2e-worker2 condition met
```

That took more than two and a half minutes. Now the cell starts the VM on its other host:

```sh
kubectl wait machine/web --for=jsonpath='{.status.host}'="$other" --timeout=5m
ectoctl start web
ectoctl console web -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | head -n 1'
```

```text
machine.compute.ectobase.dev/web condition met
web runs on host ectobase-e2e-worker3 in the cell cell-a
hello
```

The VM is back, with its disk and its address. But the old one still runs too. `ectoctl console web` opens the new
one, so you go to the old host itself, and ask the program there that runs the VMs. `docker exec` stands for the way
to a host that you would take in real life:

```sh
id=$(kubectl --context ectobase-demo-cell-a get machineinstance "web.e$run" -o jsonpath='{.metadata.uid}')
vm=$(kubectl get machine web -o jsonpath='{.metadata.uid}')
docker exec "$node" /opt/e2e/bin/e2e-console --id "$id" --machine-id "$vm" --epoch "$run" -- echo still here
```

```text
still here
```

Two VMs that write to one disk would destroy it. So before the cell started the new one, it had the old one
**fenced**: Ceph refuses the old VM's writes, and the network drops what it sends. The record of that
is a Fence:

```sh
fence=$(kubectl --context ectobase-demo-cell-a get fences -o name)
kubectl --context ectobase-demo-cell-a get "$fence" -o jsonpath='{.metadata.name}: {.spec.reason}{"\n"}'
```

```text
web.e2.5b0c9d3a: HostLost
```

Now the host comes back:

```sh
ectoctl demo repair host "$node"
kubectl --context ectobase-demo-cell-a wait "host/$node" --for=condition=Lost=False --timeout=10m
kubectl --context ectobase-demo-cell-a wait "machineinstance/web.e$run" --for=delete --timeout=5m
```

```text
ectobase-e2e-worker2 reaches the API of cell-a again.
host.runtime.ectobase.dev/ectobase-e2e-worker2 condition met
```

The host learned that its VM runs elsewhere, and ended the old one. Nobody had to clean up. What is left is the
Fence:

```sh
kubectl --context ectobase-demo-cell-a wait "$fence" --for=condition=HostHealthy --timeout=2m
kubectl --context ectobase-demo-cell-a get "$fence" -o jsonpath='{range .status.conditions[*]}{.type}={.status}/{.reason}{"\n"}{end}'
```

```text
…
HostHealthy=True/HostLetGo
…
```

The host is fine again. The Fence stays for up to 5 hours, until Ceph forgets the old VM by itself, or until
the VM leaves the cell. It blocks nothing else, and you have nothing to do about it.

## Stop central

```sh
ectoctl demo break central
kubectl get machines || echo "central does not answer"
```

```text
central is stopped. The cells still run.
…
central does not answer
```

Nobody can create or change a Machine now. But the VM runs, and its cell still looks after it. Its console opens
through the cell too:

```sh
ectoctl --context ectobase-demo-cell-a console web -- uptime
kubectl --context ectobase-demo-cell-a get machineinstances
```

```text
…
web.e3 Execution Running …
```

A cell works without central. Empty the host that has the VM, as in [Maintenance](maintenance.md#empty-a-host):

```sh
ectoctl --context ectobase-demo-cell-a host drain "$other" --yes
ectoctl --context ectobase-demo-cell-a host undrain "$other" --yes
```

```text
ectobase-e2e-worker3 is empty
…
ectobase-e2e-worker3 takes VMs again
```

The cell moved the VM. Start central again, and it learns where the VM is:

```sh
ectoctl demo repair central
kubectl wait machine/web --for=jsonpath='{.status.host}'="$node" --timeout=5m
```

```text
central runs again.
machine.compute.ectobase.dev/web condition met
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Lose a cell](lose-a-cell.md).
