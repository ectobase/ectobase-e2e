# Try ectobase

ectobase runs virtual machines on many hosts and looks after their disks and networks. This guide
starts a small ectobase on your own computer and takes you through it: the first VM, disks, moving
a VM while it runs, maintenance, failures, and where to look when something waits. You need to
know Kubernetes. You need to know nothing about ectobase.

All six parts together take about an hour, and half of that is waiting. After part 1 you can do them in
any order: each part begins without any VM, and removes what it made.

| Part | You do | It takes about |
|---|---|---|
| [1](#part-1-first-steps) | start it, look around, first VM, console, power | 20 min, more the first time |
| [2](#part-2-disks) | keep, add, grow and lose a disk | 10 min |
| [3](#part-3-moving-a-vm) | move a VM inside a cell and to another one, off and running | 5 min |
| [4](#part-4-maintenance) | empty a host, take it away, empty a cell | 10 min |
| [5](#part-5-failures) | lose a host, central and a cell | 15 min |
| [6](#part-6-looking-inside) | see what is stored where, and why a VM waits | 5 min |

## What you need

- Linux on x86_64 with KVM. Your user can read and write `/dev/kvm`.
- Docker as root (not rootless) on cgroup v2, and your user in the group `docker`. The
  environment uses privileged containers, so it has the rights of root on your computer. Use one
  where that is fine.
- [Nix](https://nixos.org/download/) with flakes. It brings every other tool.
- 32 GiB of free disk space for Docker and `/nix/store`, and 5 GiB more the first time.
- 9 GiB of free memory.
- An internet connection.

It loads some kernel modules and leaves them loaded. [What it does to the
host](../README.md#what-it-does-to-the-host) has the list. The environment works for 7 days. After
that its certificates have expired: remove it and make a new one.

## Five words

- A **Machine** is a VM: the object that you create, and that says where the VM runs.
- A **host** is a computer that runs VMs.
- A **cell** is a group of hosts with a control plane of its own. It starts its VMs, watches
  its hosts and restarts VMs without asking anybody.
- **Central** is where you create Machines. It chooses a cell for each, and moves
  Machines between cells.
- A **provider** connects ectobase with something else: here Ceph for disks, disks on the hosts
  themselves, EVPN for networks, and Cloud Hypervisor, which runs the VMs.

Here everything is in one Kubernetes cluster made by kind, and each "host" is a container:

```mermaid
flowchart TB
  central["central<br/>(ectobase-e2e-worker)"]
  central --- a["cell-a"]
  central --- b["cell-b"]
  a --- w2["host ectobase-e2e-worker2"]
  a --- w3["host ectobase-e2e-worker3"]
  b --- w4["host ectobase-e2e-worker4"]
```

## Part 1: First steps

You start the environment and one VM.

### Start it

At the root of this repository:

```sh not-tested
nix develop
```

You are in a shell that has kubectl, kind and the other tools. Then:

```sh not-tested
make demo-up
```

```text
…
2026/12/27 10:12:44 up: charts done in 50s
2026/12/27 10:13:57 up: ready done in 1m13s
2026/12/27 10:13:57 up: ok
Next: . hack/demo-env.sh, then docs/guide.md
```

This takes about 10 minutes. The first time it takes much longer, as it also builds every image. It
made the cluster, a small Ceph, a registry with an image for VMs, central and two cells. It also
turned **live migration** on, which moves a VM while it runs. That is experimental, and off in a
normal installation.

### Connect your terminal

```sh
. hack/demo-env.sh
```

Do this in every new terminal, at the root of the repository and inside `nix develop`. kubectl now has
three contexts: `central`, which is the default, `cell-a` and `cell-b`. Your own kubectl configuration
is not touched. There is also the command `demo`, for what is clumsy with kubectl.

### Look around

```sh
kubectl get computecells
```

```text
NAME     CREATED AT
cell-a   2026-12-27T10:11:50Z
cell-b   2026-12-27T10:11:55Z
```

Central knows two cells. A cell knows its hosts:

```sh
kubectl --context cell-a get hosts
```

```text
NAME                   CREATED AT
ectobase-e2e-worker2   2026-12-27T10:12:50Z
ectobase-e2e-worker3   2026-12-27T10:12:51Z
```

Each cell has an API of its own, and that is where its hosts are. cell-b has only one host,
`ectobase-e2e-worker4`.

### Your first VM

A VM needs a network. [examples/network.yaml](../examples/network.yaml) is one:

```sh
kubectl apply -f examples/network.yaml
kubectl wait network/demo-net --for=condition=Ready --timeout=1m
```

```text
network.evpn.ectobase.dev/demo-net created
network.evpn.ectobase.dev/demo-net condition met
```

[examples/web.yaml](../examples/web.yaml) has the VM `web` and its boot disk, a Volume:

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

### Its console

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

```sh not-tested
demo console web
```

The VM is a very small Linux without a file system. It has a shell and the usual small tools,
and it uses its disk as a raw device.

### Switch it off and on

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

### Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
kubectl get machines
```

```text
No resources found in e2e namespace.
```

The guest was shut down first. Then the host let the disk go, and Ceph deleted it.

When you are done with the whole guide, this removes the environment and checks that nothing is left on
your computer:

```sh not-tested
make demo-down
```

## Part 2: Disks

You start without any VM. A disk is a Volume, an object of its own. Start `web` again:

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
```

### A disk outlives its VM

Write a word to the disk, 200 MiB behind its start, where the image has nothing:

```sh
demo console web -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
```

Now delete the VM, but not its disk:

```sh
kubectl delete machine web
```

```sh
kubectl get volumes
```

```text
NAME       PHASE       HOLDER   AGE
web-root   Available            1m
```

`HOLDER` is the Machine that has the disk. Nobody has it now. Create the VM again, and read:

```sh
kubectl apply -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
demo console web -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | head -n 1'
```

```text
volume.storage.ectobase.dev/web-root unchanged
machine.compute.ectobase.dev/web created
machine.compute.ectobase.dev/web condition met
hello
```

It is a new VM with the old disk, maybe on the other host. The disk is in Ceph, which every host reaches.

### A second disk

[examples/data-volume.yaml](../examples/data-volume.yaml) is an empty disk. Create it, and add it to
the VM's list of disks:

```sh
kubectl apply -f examples/data-volume.yaml
kubectl wait volume/web-data --for=condition=Ready --timeout=2m
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
```

```sh
kubectl wait machineinstance -l runtime.ectobase.dev/machine=web --for=jsonpath='{.status.conditions[?(@.type=="Ready")].reason}'=VolumeNotPlugged --timeout=1m
```

```text
… condition met
```

The host has the disk, but a VM that runs does not get a new one: it needs to be switched off and on.
That comes up a few times in this part, so make a function of it:

```sh
cycle() {
  kubectl patch machine "$1" --type=merge -p '{"spec":{"power":"Off"}}'
  kubectl wait "machine/$1" --for=jsonpath='{.status.state}'=Stopped --timeout=3m
  kubectl patch machine "$1" --type=merge -p '{"spec":{"power":"On"}}'
  kubectl wait "machine/$1" --for=jsonpath='{.status.state}'=Running --timeout=3m
}
cycle web
demo console web -- 'echo "my data" >/dev/vdc; sync; head -n 1 /dev/vdc'
```

```text
…
my data
```

The second disk is `/dev/vdc`. `/dev/vdb` is a small read-only disk with the configuration of the VM, which
every VM gets.

### Grow it

A disk cannot grow while a VM has it, and a VM that is switched off still has its disks. So take it off the VM
first. This works while the VM runs:

```sh
kubectl patch machine web --type=json -p '[{"op":"remove","path":"/spec/volumes/1"}]'
until [ -z "$(kubectl get volume web-data -o jsonpath='{.status.holder.name}')" ]; do sleep 2; done
kubectl get volumes
```

```text
NAME       PHASE       HOLDER   AGE
web-data   Available            3m
web-root   Available   web      8m
```

Once nobody holds it, give it a new size, and wait until Ceph has done it:

```sh
kubectl patch volume web-data --type=merge -p '{"spec":{"size":"2Gi"}}'
kubectl wait volume/web-data --for=jsonpath='{.status.capacity}'=2Gi --timeout=3m
```

```text
volume.storage.ectobase.dev/web-data patched
volume.storage.ectobase.dev/web-data condition met
```

Give it back to the VM, and look at its size in GiB and its content:

```sh
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
cycle web
demo console web -- 'echo "size: $(($(cat /sys/block/vdc/size) / 2097152)) GiB"; head -n 1 /dev/vdc'
```

```text
…
size: 2 GiB
my data
```

The disk is larger, and the data is still there. A disk never gets smaller.

### A disk that you can lose

[examples/scratch.yaml](../examples/scratch.yaml) is a VM whose disk is a file on its own host.
Such a disk is for VMs that keep nothing, or that copy their data themselves:

```sh
kubectl apply -f examples/scratch.yaml
kubectl wait machine/scratch --for=jsonpath='{.status.state}'=Running --timeout=5m
demo console scratch -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
cycle scratch
demo console scratch -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | grep -q hello && echo "still there" || echo "gone"'
```

```text
…
still there
```

Switching the VM off and on keeps the disk. Now move the VM to the other cell:

```sh
demo move scratch --to cell-b
demo console scratch -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | grep -q hello && echo "still there" || echo "gone"'
```

```text
…
gone
```

The new host made a new disk from the image. The same happens when the host is emptied or lost, and
when the VM crashes. Nobody can bring the old content back.

### Clean up

```sh
kubectl delete -f examples/scratch.yaml -f examples/web.yaml -f examples/data-volume.yaml -f examples/network.yaml
```

## Part 3: Moving a VM

You start without any VM. A VM can move **offline**: it is shut down, and starts at its new place. It can move
**live**: its memory is copied, and it runs on. You see the difference with a VM that counts.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

The example allows only cell-a. The last command lets `web` run in any cell. It does not move for that.

### Let it write

This starts a program in the VM. Every second it counts one up, in memory and on the disk. When it starts, it
goes on from the number on the disk:

```sh
count='n=$(dd if=/dev/vda bs=4096 skip=51200 count=1 2>/dev/null | tr -d "\0"); while :; do n=$((n+1)); echo $n >/tmp/n; echo $n | dd of=/dev/vda bs=4096 seek=51200 conv=sync,notrunc,fsync 2>/dev/null; sleep 1; done'
look='echo "memory: $(cat /tmp/n 2>/dev/null) disk: $(dd if=/dev/vda bs=4096 skip=51200 count=1 2>/dev/null | tr -d "\0")"'
demo console web -- "($count) >/dev/null 2>&1 &"
sleep 5
demo console web -- "$look"
```

```text
memory: 5 disk: 5
```

Linux makes a new ID at each boot. It tells you later whether the VM ran on or was started again:

```sh
boot() { demo console web -- cat /proc/sys/kernel/random/boot_id; }
before=$(boot)
```

### Offline, inside its cell

```sh
demo move web --to cell-a
```

```text
+ kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":{"matchLabels":{"e2e.ectobase.dev/cell":"cell-a"}}}}'
+ kubectl annotate machine web --overwrite compute.ectobase.dev/migrate=1 compute.ectobase.dev/migrate-mode=Offline
web moved from ectobase-e2e-worker2 (cell-a) to ectobase-e2e-worker3 (cell-a) in 13 s, epoch 1 to 1003
+ kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

`demo move` prints what it does with kubectl. There is no command "go to that host". You say which cells are
allowed (`cellSelector`), and ask for a move (the annotation `migrate`). At the end the
Machine gets its old selector back. The "epoch" is a number that counts the places a VM has had;
[part 6](#part-6-looking-inside) explains it.

```sh
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
demo console web -- "$look"
```

```text
it was started again
memory: disk: 21
```

The VM was off for some seconds. What it had in memory is gone, and what it wrote to its disk is there. Start
the program again:

```sh
demo console web -- "($count) >/dev/null 2>&1 &"
sleep 10
before=$(boot)
```

### Live, to another cell

```sh
demo move web --to cell-b --live
kubectl get machines
```

```text
…
web moved from ectobase-e2e-worker3 (cell-a) to ectobase-e2e-worker4 (cell-b) in 4 s, epoch 1003 to 2005
…
NAME   STATE     HOST                   RESPONSIBLE   AGE
web    Running   ectobase-e2e-worker4   cell-b        3m
```

```sh
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
demo console web -- "$look"
```

```text
it ran on
memory: 48 disk: 48
```

The VM is on another host in another cell, and never stopped counting. `RESPONSIBLE` changed with it: cell-b
looks after it now. Its network address is the same too.

A VM can move live only if its disks and networks can. A disk on the host itself cannot, for example.
`--live` then ends with the reason, and the VM stays where it is.

### Offline, to another cell

```sh
demo move web --to cell-a
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
```

```text
…
web moved from ectobase-e2e-worker4 (cell-b) to ectobase-e2e-worker2 (cell-a) in 11 s, epoch 2005 to 3007
…
it was started again
```

### Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

## Part 4: Maintenance

You start without any VM.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

### Empty a host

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

### A VM that ectobase does not move

Some VMs should not be moved, but replaced: the nodes of a Kubernetes cluster, for example. A
controller makes a new node, empties the old one and deletes it. [examples/member.yaml](../examples/member.yaml)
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

### Take a host away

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

### Empty a cell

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

### Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

## Part 5: Failures

You start without any VM. In this part you break things, and wait: a host or a cell counts as lost only
after it was silent for more than two minutes.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
demo console web -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
node=$(kubectl get machine web -o jsonpath='{.status.host}')
other=$(kubectl --context cell-a get hosts -o name | grep -v "$node\$" | cut -d/ -f2)
run=$(kubectl get machine web -o jsonpath='{.status.executionEpoch}')
```

### Lose a host

You cut the host off from its cell. That is the harder case than a power failure: the cell hears
nothing, and cannot know that the VM still runs there. (The hosts here share your computer's kernel, so
really killing one would leave things behind on it.)

```sh
demo break host "$node"
kubectl --context cell-a wait "host/$node" --for=condition=Lost --timeout=5m
```

```text
ectobase-e2e-worker2 no longer reaches the API of cell-a. Its VMs still run.
host.runtime.ectobase.dev/ectobase-e2e-worker2 condition met
```

That took more than two and a half minutes. Now the cell starts the VM on its other host:

```sh
kubectl wait machine/web --for=jsonpath='{.status.host}'="$other" --timeout=5m
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
demo console web -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | head -n 1'
```

```text
machine.compute.ectobase.dev/web condition met
machine.compute.ectobase.dev/web condition met
hello
```

The VM is back, with its disk and its address. But the old one still runs too:

```sh
demo console web --epoch "$run" -- echo still here
```

```text
still here
```

Two VMs that write to one disk would destroy it. So before the cell started the new one, it had the old one
**fenced**: Ceph refuses the old VM's writes, and the network drops what it sends. The record of that
is a Fence:

```sh
fence=$(kubectl --context cell-a get fences -o name)
kubectl --context cell-a get "$fence" -o jsonpath='{.metadata.name}: {.spec.reason}{"\n"}'
```

```text
web.e2.5b0c9d3a: HostLost
```

Now the host comes back:

```sh
demo repair host "$node"
kubectl --context cell-a wait "host/$node" --for=condition=Lost=False --timeout=10m
kubectl --context cell-a wait "machineinstance/web.e$run" --for=delete --timeout=5m
```

```text
ectobase-e2e-worker2 reaches the API of cell-a again.
host.runtime.ectobase.dev/ectobase-e2e-worker2 condition met
```

The host learned that its VM runs elsewhere, and ended the old one. Nobody had to clean up. What is left is the
Fence:

```sh
kubectl --context cell-a get "$fence" -o jsonpath="$CONDITIONS"
```

```text
…
HostHealthy=True HostLetGo: …
…
```

The host is fine again. The Fence stays for up to 5 hours, until Ceph forgets the old VM by itself, or until
the VM leaves the cell. It blocks nothing else, and you have nothing to do about it.

### Stop central

```sh
demo break central
kubectl get machines || echo "central does not answer"
```

```text
central is stopped. The cells still run.
…
central does not answer
```

Nobody can create or change a Machine now. But the VM runs, and its cell still looks after it:

```sh
demo console web -- uptime
kubectl --context cell-a get machineinstances
```

```text
…
web.e3 Execution Running …
```

A cell works without central. Empty the host that has the VM, as in part 4:

```sh
kubectl --context cell-a patch host "$other" --type=merge -p '{"spec":{"drain":true}}'
kubectl --context cell-a wait "host/$other" --for=condition=Drained --timeout=5m
kubectl --context cell-a patch host "$other" --type=merge -p '{"spec":{"drain":false}}'
```

```text
host.runtime.ectobase.dev/ectobase-e2e-worker3 patched
host.runtime.ectobase.dev/ectobase-e2e-worker3 condition met
host.runtime.ectobase.dev/ectobase-e2e-worker3 patched
```

The cell moved the VM. Start central again, and it learns where the VM is:

```sh
demo repair central
kubectl wait machine/web --for=jsonpath='{.status.host}'="$node" --timeout=5m
```

```text
central runs again.
machine.compute.ectobase.dev/web condition met
```

### Cut a cell off from central

Now central runs, and cell-b does not reach it. Put the VM there first:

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

### Give a cell up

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

### Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

## Part 6: Looking inside

You start without any VM.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
```

### What is in central, and what in the cell

```sh
kubectl get machineinstances
```

```text
NAME     ROLE         STATE     CELL     HOST                   RESPONSIBLE   AGE
web.e1   Assignment   Running   cell-a   ectobase-e2e-worker2   cell-a        40s
```

```sh
kubectl --context cell-a get machineinstances
```

```text
NAME     ROLE         …
web.e1   Assignment   …
web.e2   Execution   Running   …
```

You write a Machine. Central writes an **assignment**: "cell-a has this VM". The cell copies it, and makes the
**execution** from it: the VM on one host. Only the cell knows what a host needs to run the VM, such as the
password for its disk.

The same goes for disks and networks. In both places there is one object for each disk and interface that
the VM may use:

```sh
kubectl --context cell-a get volumeattachments.runtime.ectobase.dev,networkattachments.runtime.ectobase.dev
```

```text
…
volumeattachment.runtime.ectobase.dev/web.e2.root …
…
networkattachment.runtime.ectobase.dev/web.e2.net0 …
```

### Epochs

The number after `.e` is the **epoch**. Every time a VM gets a new place, it gets a higher one. Disks and
networks take only the highest epoch, which is how an old VM is kept out. With an assignment
central gives the cell a thousand of them, so that the cell can restart the VM without asking:

```sh
kubectl get machine web -o jsonpath='assignment {.status.epoch}, runs at {.status.executionEpoch}, the cell may go up to {.status.delegatedUpToEpoch}{"\n"}'
```

```text
assignment 1, runs at 2, the cell may go up to 1001
```

Move it to the other cell, and look again:

```sh
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
demo move web --to cell-b
kubectl get machine web -o jsonpath='assignment {.status.epoch}, runs at {.status.executionEpoch}, the cell may go up to {.status.delegatedUpToEpoch}{"\n"}'
```

```text
…
assignment 1003, runs at 1004, the cell may go up to 2003
```

cell-b got a new range. Nothing in cell-a can use it.

If the move took a minute, the VM had only just started: a guest that is still booting misses the request to
shut down, and is switched off after 60 seconds.

### Fences

```sh
kubectl get fences
```

```text
No resources found in e2e namespace.
```

A Fence cuts an old VM off that nobody can ask to stop, as in [part 5](#part-5-failures). A move needs none, as the
old host says itself that it let go. The Fence of a lost host is in its cell
(`kubectl --context cell-a get fences`). That of a lost cell is in central.

### Why does it wait?

The conditions of the Machine say it. [examples/nowhere.yaml](../examples/nowhere.yaml) asks for a cell that does not
exist:

```sh
kubectl apply -f examples/nowhere.yaml
```

```sh
kubectl get machine nowhere -o jsonpath="$CONDITIONS"
```

```text
…
HostScheduled=False Unschedulable: no cell fits, of 2 looked at: 2 excluded by cell selector
…
```

Let it run anywhere, and it starts:

```sh
kubectl patch machine nowhere --type=merge -p '{"spec":{"cellSelector":null}}'
kubectl wait machine/nowhere --for=jsonpath='{.status.state}'=Running --timeout=5m
```

```text
machine.compute.ectobase.dev/nowhere patched
machine.compute.ectobase.dev/nowhere condition met
```

[examples/second.yaml](../examples/second.yaml) wants the disk that `web` has:

```sh
kubectl apply -f examples/second.yaml
```

```sh
kubectl get machine second -o jsonpath="$CONDITIONS"
```

```text
VolumesReady=False VolumeInUse: volume root: Volume web-root is held by Machine web
…
```

Only one VM has a disk at a time. Delete `web`, and `second` starts by itself:

```sh
kubectl delete machine web
kubectl wait machine/second --for=jsonpath='{.status.state}'=Running --timeout=5m
```

```text
…
machine.compute.ectobase.dev/second condition met
```

If the conditions are not enough, look at the events of the Machine, and at the logs of who is
responsible for it, central or its cell:

```sh
kubectl describe machine second
kubectl -n ectobase-system logs deployment/ectobase-controller-manager --tail=5
kubectl -n ectobase-cell-a logs deployment/ectobase-cell-controller-manager --tail=5
```

The [operations guide of ectobase](https://github.com/ectobase/ectobase/blob/main/docs/operations.md) explains the
conditions and what to do about each.

### Clean up

```sh
kubectl delete -f examples/second.yaml -f examples/nowhere.yaml -f examples/web.yaml --ignore-not-found
kubectl delete -f examples/network.yaml
```

You are through. `make demo-down` removes the environment, or leave it and try your own things: the files in
[examples](../examples) are a good start.
