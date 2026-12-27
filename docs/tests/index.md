---
title: "How the tests are built"
description: "The environment of the end-to-end tests, what runs where, and where the code is"
---

# How the tests are built

The end-to-end tests run the whole of [ectobase](https://ectobase.dev) on one computer: the real Helm charts and images
of core and its providers, real VMs on Cloud Hypervisor, a real Ceph with one node, and a real EVPN network. A program,
the *harness*, makes the environment and removes it. The *scenarios* run in it, in order.

| You want to | Read |
|---|---|
| run them | [Run the tests](run.md) |
| know what they check | [The scenarios](scenarios.md) |
| understand a failure | [When a run is red](red.md) |
| write one | [Add or change a test](add.md) |
| look around by hand | [Work in a kept environment](environment.md) |
| test what kind cannot do, such as a power failure | [Tests in VMs](vms.md) |

## What runs where

Everything is in one kind cluster (`kind/e2e.yaml`). Central and each cell have a namespace of their own:

| Node | Runs |
|---|---|
| `ectobase-e2e-control-plane` | Kubernetes only. It keeps its taint |
| `ectobase-e2e-worker`, called *infra* | **central**: core's API server, controller manager and etcd in `ectobase-system`, the route reflector of evpn in `ectobase-evpn-system`, and the ceph volumeprovider and the evpn controller in `ectobase-providers`. cert-manager, for central and the cells. **Each cell's control plane** in its namespace, `ectobase-cell-a` or `ectobase-cell-b`: its cell-apiserver and etcd, cell agent, cell scheduler and cell controller manager |
| `ectobase-e2e-worker2`, `ectobase-e2e-worker3` | the hosts of cell-a: the computelet, the Cloud Hypervisor runtime, the volumeplugin of Ceph and the evpn agent |
| `ectobase-e2e-worker4` | the host of cell-b, with the same |

The hosts have the taint `ectobase.dev/host` and the label `ectobase.dev/cell`, so no control plane of a cell runs on one.
The table `Cells` in `internal/harness/names.go` names each cell's namespace, hosts and port.

Beside the cluster, on the same Docker network:

| Container | Is |
|---|---|
| `ectobase-e2e-ceph` | Ceph with one node |
| `ectobase-e2e-registry` | a registry, `registry.e2e`, with the disk image of the guest |
| `ectobase-e2e-central` | the external address of central, `central.e2e`: a TCP relay to the kube-apiserver, and the only way from a cell to central |

## One cluster in place of many

In a real installation central and each cell have a Kubernetes cluster of their own. Here a NetworkPolicy stands in for
that. The pods of a cell reach only their own namespace, the DNS of the cluster, `central.e2e:6443`, the port of their
cell-apiserver, and their hosts. They reach neither the kube-apiserver of the cluster nor the Services of central. Only
the cell agent also reaches the kube-apiserver, because it keeps the cell's certificate for central there, in the Secret
`ectobase-cell-central`. So a test fails when a cell begins to need anything else.

The network of the cluster is Calico and not kind's own, because Calico enforces the policy from the first packet of a
pod. kind's lets the first connections of a new pod through.

## Who runs a Machine

Central gives each Machine to a cell with a range of epochs, and the cell runs, recovers and drains it by itself.
[The life of a Machine](https://ectobase.dev/how-it-works/lifecycle/) explains that. The tests read both sides:

- In central there is one MachineInstance, the assignment `<name>.e<status.epoch>`, with grants that hold no credential.
- The run is in the cell alone: `<name>.e<status.executionEpoch>`, with grants of its own.
- `status.responsible` names the cell.

| What happens | Who acts | What changes |
|---|---|---|
| a VM ends, or its host is lost or drained | the cell | the next execution epoch. If the host was lost, there is a Fence in the cell until Ceph has ended its block or the Machine leaves the cell |
| a VM is to start, and no healthy host of the cell takes it | the cell gives it back, and central places it | a new assignment, in another cell if one fits. No Fence |
| `migrate` or `reschedule` | central | a new assignment, in another cell or in the same one |
| a cell is lost, and its operator confirms that | central | a Fence of all epochs that the cell had, until Ceph has ended its block or the Machine is deleted, and a new assignment |

The harness gives each cell its host ranges, and every provider serves every cell directly (`internal/harness/delegation.go`).
The start fails unless each cell lists them as serving it.

## Timing

The values shorten what an outage takes: a heartbeat Lease of 30 s (`heartbeat-duration` of the cell agent,
`cell-lease-duration-max` of central) and a grace of 90 s for a cell (`values/`). So central calls a cell lost about two
minutes after its last heartbeat. That stops nothing in the cell. Only a confirmed loss fences what it runs
([A lost cell](https://ectobase.dev/operate/lost-cell/)).

Both etcds run without storage that persists.

## Certificates

cert-manager issues them, as in [the guide of ectobase](https://ectobase.dev/operate/certificates/). The charts
request their own, which are renewed by themselves. The harness requests one for the admin of each cell, for the kubeconfigs. Nothing
puts a renewed one there, so it is valid for a year (`internal/harness/certmanager.go`). In a real installation each Kubernetes cluster
has a cert-manager of its own. Here one is enough.

## Where the code is

| Path | What is in it |
|---|---|
| `e2e/` | the scenarios, with the build tag `e2e` |
| `internal/harness` | makes, checks, breaks and removes the environment |
| `internal/guide` | reads and runs the commands of the pages under [Try it](../try/index.md) |
| `internal/bench`, `internal/guestload` | the [downtime benchmark](benchmark.md) |
| `cmd/` | small programs: [Commands](../reference/commands.md) |
| `kind/`, `manifests/`, `values/` | the cluster, central's classes and pools, the values of each chart |
| `nix/` | the guest, the images of the harness, Calico, cert-manager, and the [tests in VMs](vms.md) |
| `examples/` | the manifests of the pages under Try it |

`flake.lock` pins core and each provider to a commit. Each image has the commit of its repository as its tag, and its chart
comes from the same commit.
