---
title: "When something is wrong"
description: "What to do when the environment does not start, does not work or does not go away"
---

# When something is wrong

## It does not start

`preflight failed` means that the check of your computer found something. Nothing was made yet. It lists every problem at
once:

| It says | Do |
|---|---|
| `… is not on PATH (run inside nix develop)` | run `nix develop` first |
| `/dev/kvm: permission denied` | add your user to the group that owns the device, mostly `kvm`, and log in again |
| `/dev/kvm: no such file or directory` | turn virtualization on in the firmware (VT-x or AMD-V). In a VM, turn nested virtualization on |
| `docker info: …` | start Docker, and add your user to the group `docker` |
| `docker is rootless` or `docker remaps user namespaces` | use Docker as root, without remapped users |
| `docker uses cgroup v1` | start Linux with cgroup v2, the default of every current distribution |
| `… GiB free; the suite needs 32 GiB` | free some space. `E2E_MIN_FREE_GIB=25 make demo-up` changes the limit: an environment took 23 GiB when it was measured |
| `… exists: a previous run's environment` | [remove it](remove.md) |
| `kind clusters exist: …` | remove the cluster, if you do not need it, with `kind delete cluster --name <name>` |
| `krbd mappings of pool ectobase exist` or `device-mapper devices of provider-ceph exist` | `make demo-down`, and `hack/cleanup-host.sh` if they are still there |
| `network agents' devices in the host's network namespace` | `hack/cleanup-host.sh` |

`another ectobase-e2e run holds …` means that somebody on this computer makes, removes or tests an environment right now.
Wait for it.

## It starts, and then fails

A line `up: <step>: …` names the step that failed. What was made is removed again. To keep it and look at it:

``` { .sh .not-tested }
E2E_KEEP_ON_FAILURE=1 make demo-up
```

| Step | What is often wrong |
|---|---|
| `build` | the connection, the disk space, or not enough memory for the build |
| `modules` | your kernel has no such module. Some distributions have them in a package of their own, such as `linux-modules-extra-$(uname -r)` on Ubuntu |
| `cluster` | too few inotify instances: containers of kind stop with `too many open files`. Set `fs.inotify.max_user_instances=512` and `fs.inotify.max_user_watches=524288` with `sysctl` |
| `ceph`, `registry` | the message has the container's log |
| `ready` | it says which host, pod or cell is not ready, and why. Too little memory or a very busy computer makes this slow |

## It runs, and a command does not work

| You see | Do |
|---|---|
| `there is no environment` | run `make demo-up` first |
| `ectoctl: command not found`, or `there is no command "demo"` | enter `nix develop` in this terminal, at the root of the repository |
| `context "ectobase-demo" does not exist` | `KUBECONFIG` is another one here than where you ran `make demo-up`. `bin/e2e-env contexts` adds the contexts to the one of this terminal |
| `there is no Machine`, or you see other objects than yours | another context is the current one: `kubectl config use-context ectobase-demo` |
| a VM does not start or move | `ectoctl status <name>` says what it waits for. [Look inside](inside.md#why-does-it-wait) shows how to read that |
| a move takes a minute | the VM had only just started: a guest that is still booting misses the request to shut down, and is switched off after 60 seconds |
| certificates have expired | the environment is older than a year. [Remove it](remove.md) and make a new one |
| you stopped in the middle of a page | delete the VMs with `kubectl delete machines --all`, undo what you broke with `ectoctl demo repair`, and begin the page again |

Put everything back that a page changed:

``` { .sh .not-tested }
ectoctl demo repair central
ectoctl demo repair cell cell-b
ectoctl demo repair host ectobase-e2e-worker2
ectoctl demo repair host ectobase-e2e-worker3
kubectl delete machines,volumes,networks --all
```

After [Maintenance](maintenance.md) also put the cell and its hosts back into service:

``` { .sh .not-tested }
ectoctl cell activate cell-a --yes
for h in ectobase-e2e-worker2 ectobase-e2e-worker3; do
  kubectl -n ectobase-cell-a scale deployment "ectobase-computelet-$h" --replicas=1
  ectoctl --context ectobase-demo-cell-a host undrain "$h" --yes
done
```

If central calls a cell lost, take it back as in [Lose a cell](lose-a-cell.md#cut-a-cell-off-from-central). If that is not
enough, remove the environment and make a new one: nothing in it has to be kept.

## It does not go away

See [If that fails](remove.md#if-that-fails).

## Report it

Collect the logs of the environment while it runs:

``` { .sh .not-tested }
make e2e-logs
```

They are in `artifacts/<time>/`. [What a run leaves behind](../tests/red.md#what-a-run-leaves-behind) says what each file is.
Then open an [issue](https://github.com/ectobase/ectobase-e2e/issues). Leave out what is private: the logs have the names and
addresses of your environment, but no keys.
