---
title: "Test OVN"
description: "Install OVN beside evpn in the test environment, and what its scenarios check"
---

# Test OVN

[ectobase-provider-ovn](https://github.com/ectobase/ectobase-provider-ovn) gives VMs a network in a VPC. The other tests have the networks of evpn. This one adds
OVN beside it, so every host then has both:

```sh
make e2e-ovn                                       # an environment with OVN and live migration, the scenarios, and the removal
make e2e-ovn OVN_DIR=../ectobase-provider-ovn      # with the provider of that directory
```

Or by hand:

```sh
make e2e-up E2E_OVN=1 E2E_LIVE_MIGRATION=1
make e2e-test E2E_OVN=1 E2E_LIVE_MIGRATION=1
```

!!! warning "It changes your kernel"

    The hosts of the environment share the kernel of your computer. The start loads the modules `openvswitch` and `geneve` into it, and they stay until
    the next boot. The devices are in the network namespaces of the hosts and end with them.

## What it installs

| Where | What |
|---|---|
| `ectobase-providers` | the API server for VPCs, Subnets and interfaces with its etcd, and the controller |
| the namespace of each cell | for each host: Open vSwitch, and OVN with its agent |

The class `ovn` is in `manifests/central.yaml` of every environment. Nothing serves it without `E2E_OVN=1`. The values are in `values/ovn-*.yaml`, the code
in `internal/harness/ovn.go`.

## The scenarios

`TestOVN` in `e2e/ovn_test.go` has two VMs on one Subnet, vm-l in cell-a and vm-p in cell-b.

1. Each gets an address of the Subnet, and they reach each other.
2. vm-l gets a security group that lets only the pings of a group in. vm-p does not reach it any more, until it is in that group. This stays so in all moves below.
3. vm-l moves offline to the other host of cell-a. It keeps its address and its MAC, and both reach each other again. Its device on the old host is gone.
4. The host of vm-l is drained, and it moves live. All checks of [the move within a cell](live-migration.md#within-a-cell) hold: vm-p reaches it at the same
   address all the while, except for a short time that is recorded.
   Before it, each of the two opens a connection to the other one through a load balancer of its own. Both connections go on after the move: in one the target has moved, in
   the other the client. New connections get through too.
5. vm-p moves offline to cell-a, and vm-l live to cell-b, with the checks of [the move between two cells](live-migration.md#between-two-cells).
6. The VMs are deleted. The interfaces that OVN made for them go, then the load balancers, the security groups, the Subnet and the VPC.

The durations are in `artifacts/record/ovn-live-migration-<time>.json` and `ovn-live-migration-between-cells-<time>.json`.
