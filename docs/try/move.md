---
title: "Move a VM"
description: "Move a VM inside a cell and to another one, off and while it runs"
---

# Move a VM, also live

You start without any VM. A VM can move **offline**: it is shut down, and starts at its new place. It can move
**live**: its memory is copied, and it runs on. You see the difference with a VM that counts.

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
ectoctl start web
kubectl patch machine web --type=merge -p '{"spec":{"cellSelector":null}}'
```

The example allows only cell-a. The last command lets `web` run in any cell. It does not move for that.

## Let it write

This starts a program in the VM. Every second it counts one up, in memory and on the disk. When it starts, it
goes on from the number on the disk:

```sh
count='n=$(dd if=/dev/vda bs=4096 skip=51200 count=1 2>/dev/null | tr -d "\0"); while :; do n=$((n+1)); echo $n >/tmp/n; echo $n | dd of=/dev/vda bs=4096 seek=51200 conv=sync,notrunc,fsync 2>/dev/null; sleep 1; done'
look='echo "memory: $(cat /tmp/n 2>/dev/null) disk: $(dd if=/dev/vda bs=4096 skip=51200 count=1 2>/dev/null | tr -d "\0")"'
ectoctl demo console web -- "($count) >/dev/null 2>&1 &"
sleep 5
ectoctl demo console web -- "$look"
```

```text
memory: 5 disk: 5
```

Linux makes a new ID at each boot. It tells you later whether the VM ran on or was started again:

```sh
boot() { ectoctl demo console web -- cat /proc/sys/kernel/random/boot_id; }
before=$(boot)
```

## Offline, inside its cell

```sh
ectoctl move web --to cell-a
```

```text
moving web from ectobase-e2e-worker2 to the cell cell-a. …
…
web moved from ectobase-e2e-worker2 to ectobase-e2e-worker3 in the cell cell-a in 13 s
```

You name a cell, and never a host. `web` is in cell-a already, so it went to the other host there. This is what
ectoctl does with the API:

```sh
ectoctl move web --to cell-b --dry-run
```

```text
kubectl … patch machine web …
# Wait until it is at its new place: kubectl … get machine web -w
kubectl … patch machine web …
```

The first command says which cells are allowed (`cellSelector`), and asks for a move (the annotation `migrate`). The
last one gives the Machine its old selector back. If you stop ectoctl with Ctrl-C, it takes the move back. If it is
killed, nobody does that last step: that is why it prints the command before it begins.

```sh
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
ectoctl demo console web -- "$look"
```

```text
it was started again
memory: disk: 21
```

The VM was off for some seconds. What it had in memory is gone, and what it wrote to its disk is there. Start
the program again:

```sh
ectoctl demo console web -- "($count) >/dev/null 2>&1 &"
sleep 10
before=$(boot)
```

## Live, to another cell

```sh
ectoctl move web --to cell-b --live
kubectl get machines
```

```text
…
web moved from ectobase-e2e-worker3 to ectobase-e2e-worker4 in the cell cell-b in 4 s
NAME   STATE     HOST                   RESPONSIBLE   AGE
web    Running   ectobase-e2e-worker4   cell-b        3m
```

```sh
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
ectoctl demo console web -- "$look"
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
ectoctl move web --to cell-a
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
```

```text
…
web moved from ectobase-e2e-worker4 to ectobase-e2e-worker2 in the cell cell-a in 11 s
it was started again
```

## Clean up

```sh
kubectl delete -f examples/web.yaml -f examples/network.yaml
```

Next: [Maintenance](maintenance.md).
