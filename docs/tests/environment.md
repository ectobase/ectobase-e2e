---
title: "Work in a kept environment"
description: "The APIs, a VM of your own, its console and a lost cell, in an environment that stays"
---

# Work in a kept environment

`make e2e-up` and `make e2e E2E_KEEP=1` leave an environment that you can use by hand. `make demo-up` does the same with live migration and the disks on
the hosts on, and adds the contexts `ectobase-demo` (central), `ectobase-demo-cell-a` and `ectobase-demo-cell-b` to your kubeconfig. For the others
this does the same. `make e2e-down` removes the contexts again:

```sh
bin/e2e-env contexts
```

`ectoctl` and its extension `ectoctl demo` are in the shell of `nix develop`.

## The files behind it

Everything is in the directory `.e2e/`. Without the contexts:

```sh
export KUBECONFIG=$PWD/.e2e/ectobase-e2e.kubeconfig    # the cluster: central, and every cell's pods
kubectl -n e2e get machines.compute.ectobase.dev       # central's API: Machines, Volumes, Networks
kubectl get computecells                               # the cells, as central sees them
kubectl -n ectobase-system get pods                    # central
kubectl -n ectobase-providers get pods                 # the ceph volumeprovider and the evpn controller
kubectl -n ectobase-cell-a get pods -o wide            # cell-a's control plane, and what runs on its hosts
```

The API of a cell, with its Hosts, runs, grants, Fences and Leases, as the admin of the cell:

```sh
kubectl --kubeconfig .e2e/cell-a-admin.kubeconfig get hosts.runtime.ectobase.dev
kubectl --kubeconfig .e2e/cell-b-admin.kubeconfig -n e2e get machineinstances.runtime.ectobase.dev
```

As the computelet of a host sees it. It may read only its own Host, and not list them:

```sh
kubectl --kubeconfig .e2e/hypervisor-ectobase-e2e-worker2.kubeconfig get hosts.runtime.ectobase.dev ectobase-e2e-worker2
```

A host itself, and its VMs:

```sh
docker exec -it ectobase-e2e-worker2 bash
systemctl list-units 'ectobase-vm*'
```

| Cell | Namespace | Hosts | cell-apiserver |
|---|---|---|---|
| cell-a | `ectobase-cell-a` | `ectobase-e2e-worker2`, `ectobase-e2e-worker3` | `https://<IP of the infra node>:30443` |
| cell-b | `ectobase-cell-b` | `ectobase-e2e-worker4` | `https://<IP of the infra node>:30444` |

The infra node is `ectobase-e2e-worker`. `.e2e/env.json` has the IP of every node. It also has the password of the registry, so do not publish it.

## A VM of your own

The files in [`examples/`](https://github.com/ectobase/ectobase-e2e/tree/main/examples) are a good start. They are in the namespace `e2e` and select cell-a. This
one may run in any cell:

```sh
kubectl apply -f - <<'YAML'
apiVersion: evpn.ectobase.dev/v1alpha1
kind: Network
metadata: {namespace: e2e, name: demo-net}
spec: {cidr: 10.30.0.0/24}
---
apiVersion: storage.ectobase.dev/v1alpha1
kind: Volume
metadata: {namespace: e2e, name: demo-root}
spec:
  volumeClassRef: {name: ceph}
  size: 1Gi
  source:
    image:
      reference: registry.e2e:5000/e2e/guest:v1
      pullSecretRef: {name: e2e-registry}
---
apiVersion: compute.ectobase.dev/v1alpha1
kind: Machine
metadata: {namespace: e2e, name: demo}
spec:
  power: "On"
  machineClassRef: {name: e2e-small}
  interfaces:
    - name: net0
      attachment:
        className: evpn
        ref: {apiGroup: evpn.ectobase.dev, kind: Network, name: demo-net}
  volumes:
    - name: root
      volumeRef: {name: demo-root}
YAML
kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status}'
```

A host has room for four such VMs. Delete the Machine first, then the Volume and the Network.

## Its console

`ectoctl -n e2e console demo` connects you, and ctrl-] leaves. With `-- 'ip -4 addr'` behind it, it runs one command.

The tests need no API for that. They ask the machine runtime on the host, which also works for a VM whose host is cut off:

```sh
m=machines.compute.ectobase.dev
host=$(kubectl -n e2e get $m demo -o jsonpath='{.status.host}')
epoch=$(kubectl -n e2e get $m demo -o jsonpath='{.status.executionEpoch}')
cell=$(kubectl -n e2e get $m demo -o jsonpath='{.status.responsible.name}')
mid=$(kubectl -n e2e get $m demo -o jsonpath='{.metadata.uid}')
iid=$(kubectl --kubeconfig .e2e/$cell-admin.kubeconfig -n e2e get machineinstances.runtime.ectobase.dev demo.e$epoch -o jsonpath='{.metadata.uid}')
docker exec $host /opt/e2e/bin/e2e-console \
  --id $iid --machine-id $mid --epoch $epoch --timeout 60s -- 'ip -4 addr show dev eth0'
```

A VM has one console: each of these takes it over from the one before.

## Move it and switch it off

Annotate the Machine with its current `status.epoch`. Central picks a cell that `spec.cellSelector` allows, and the cell picks the host:

```sh
kubectl -n e2e annotate machines.compute.ectobase.dev demo \
  compute.ectobase.dev/migrate=$(kubectl -n e2e get machines.compute.ectobase.dev demo -o jsonpath='{.status.epoch}') \
  compute.ectobase.dev/migrate-mode=Offline
```

[Test live migration](live-migration.md#move-a-vm-live-by-hand) has the same for a VM that runs on. This switches it off:

```sh
kubectl -n e2e patch machines.compute.ectobase.dev demo --type merge -p '{"spec":{"power":"Off"}}'
```

## A cell that is lost

A cell that central calls lost stays so until its operator says what happened. [A lost cell](https://ectobase.dev/operate/lost-cell/) explains when to do which. This is
the ID of the loss:

```sh
kubectl -n ectobase-cells get lease cell-cell-b -o jsonpath='{.metadata.annotations.compute\.ectobase\.dev/lost}'
```

Nothing of the cell runs any more, so recover its VMs elsewhere:

```sh
kubectl annotate computecells.compute.ectobase.dev cell-b compute.ectobase.dev/exclusion-confirmed=<ID>
```

The cell is well again, so take it back:

```sh
kubectl annotate computecells.compute.ectobase.dev cell-b compute.ectobase.dev/readmit=<ID>
```

## Remove it

```sh
make e2e-down
```

This succeeds only if your computer is clean afterwards. If it cannot run, `hack/cleanup-host.sh` removes what is left with Docker and kind alone:
[If that fails](../try/remove.md#if-that-fails). An environment works for one year: then the certificates in the
kubeconfigs have expired.
