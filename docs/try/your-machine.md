---
title: "What it changes on your computer"
description: "Kernel modules, containers, disks and files that the environment makes, and how to undo each"
---

# What it changes on your computer

The environment runs in containers, but some of them are privileged and work with your computer's own kernel. This is
all that it changes outside of its containers. `make demo-down` undoes all of it but the kernel modules and the files in
`/nix/store`, and checks that at the end.

| What | Why | How it goes |
|---|---|---|
| kernel modules `rbd`, `dm_mod`, `vxlan`, `bridge`, `tun`, `sch_ingress`, `cls_bpf`, `act_gact`, `nf_tables`, `nft_ct`, `nft_meta_bridge`, `loop` and `xfs` | disks in Ceph, disks on the hosts, networks | they stay loaded until you restart the computer. They do nothing by themselves |
| disks of Ceph that your kernel has mapped, `/dev/rbd*` | the VMs' disks | `make demo-down` takes them away, by force if it has to |
| device-mapper devices `ectobase-*` | in front of those disks, for live migration | `make demo-down` |
| three loop devices, each with a file of up to 8 GiB in the container of its host | the disks on the hosts themselves | with the containers |
| the kind cluster `ectobase-e2e` and containers whose names begin with `ectobase-e2e-` | the environment itself | `make demo-down` |
| the Docker images `localhost/ectobase-e2e/hostkit` and `registry`, and `localhost/ectobase/ceph-test` | helpers | `make demo-down` removes those that it loaded |
| the Docker image `kindest/node` and the Docker network `kind` | kind | they stay. `docker image rm` and `docker network rm kind` remove them |
| the directory `.e2e/` in the repository | passwords, keys and kubeconfigs of the environment | `make demo-down` |
| the contexts `ectobase-demo`, `ectobase-demo-cell-a` and `ectobase-demo-cell-b`, with a cluster and a user of the same name, in your kubeconfig: the file of `$KUBECONFIG`, or `~/.kube/config`. `ectobase-demo` is made the current context | kubectl and ectoctl work in any terminal | `make demo-down` removes them, and makes the context from before the current one again. Everything else in the file stays as it is |
| the directories `artifacts/` and `bin/` in the repository | logs, and small programs | delete them when you like |
| `/tmp/ectobase-e2e-images-*` | images on their way into the cluster | removed at once, and by `make demo-down` after a crash |
| `/nix/store` | every tool and image | `nix-collect-garbage` removes what nothing uses |

Your kernel may load the modules `ip_set` and `xt_set` too, when the cluster's network asks for them.

Network devices are made only inside the containers. The services are
reachable only from your computer, at `127.0.0.1` and at addresses of the Docker network `kind`.

Only one environment can run at a time. A lock keeps a second one out:
`${XDG_RUNTIME_DIR:-/tmp}/ectobase-e2e.lock`. The tests of this repository make the same environment, so they cannot run
beside it.

!!! warning "Remove it before you restart Docker or the computer"

    The kernel holds disks whose storage is in a container, and nobody has tested that the environment comes back
    from a restart. [Remove it](remove.md) first, and make a new one afterwards.
