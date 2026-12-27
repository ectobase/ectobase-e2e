---
title: "Move a VM"
description: "Move a VM inside a cell and to another one, off and while it runs"
---

# Move a VM, also live

You start without any VM. A VM can move **offline**: it is shut down, and starts at its new place. It can move
**live**: its memory is copied, and it runs on. You see the difference with a VM that counts.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
kubectl wait machine/web --for=jsonpath='{.status.state}'=Running --timeout=5m
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

The example allows only cell-a. The last command lets `web` run in any cell. It does not move for that.

## Let it write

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

## Offline, inside its cell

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
[Look inside](inside.md#epochs) explains it.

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

## Live, to another cell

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

## Offline, to another cell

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

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Maintenance](maintenance.md).
