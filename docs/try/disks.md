---
title: "Disks"
description: "Keep, add, grow and lose a disk"
---

# Disks

You start without any VM. A disk is a Volume, an object of its own. Start `web` again:

```sh
kubectl apply -f examples/network.yaml -f examples/web.yaml
ectoctl start web
```

## A disk outlives its VM

Write a word to the disk, 200 MiB behind its start, where the image has nothing:

```sh
ectoctl console web -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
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
ectoctl start web
ectoctl console web -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | head -n 1'
```

```text
volume.storage.ectobase.dev/web-root unchanged
machine.compute.ectobase.dev/web created
…
hello
```

It is a new VM with the old disk, maybe on the other host. The disk is in Ceph, which every host reaches.

## A second disk

[examples/data-volume.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/data-volume.yaml) is an empty disk. Create it, and add it to
the VM's list of disks:

```sh
kubectl apply -f examples/data-volume.yaml
kubectl wait volume/web-data --for=condition=Ready --timeout=2m
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
```

The VM gets it within seconds, while it runs. Wait for it there, write to it, and read:

```sh
ectoctl console web -- 'until [ -b /dev/vdc ]; do sleep 1; done; echo "my data" >/dev/vdc; sync; head -n 1 /dev/vdc'
```

```text
my data
```

The second disk is `/dev/vdc`. `/dev/vdb` is a small read-only disk with the configuration of the VM, which
every VM gets. In a VM with more disks, go by the serial number and not by the letter: it is the beginning of the
Volume's UID, in `/sys/block/vdc/serial`. A Linux with udev has the disk as `/dev/disk/by-id/virtio-<serial>` too.

## Grow it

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

Give it back to the VM, which still runs, and look at its size in GiB and its content:

```sh
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
ectoctl console web -- 'until [ -b /dev/vdc ]; do sleep 1; done; echo "size: $(($(cat /sys/block/vdc/size) / 2097152)) GiB"; head -n 1 /dev/vdc'
```

```text
size: 2 GiB
my data
```

The disk is larger, and the data is still there. A disk never gets smaller.

## A disk that you can lose

[examples/scratch.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/scratch.yaml) is a VM whose disk is a file on its own host.
Such a disk is for VMs that keep nothing, or that copy their data themselves:

```sh
kubectl apply -f examples/scratch.yaml
ectoctl start scratch
ectoctl console scratch -- 'echo hello | dd of=/dev/vda bs=1M seek=200 conv=sync,notrunc 2>/dev/null; sync'
ectoctl restart scratch
ectoctl console scratch -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | grep -q hello && echo "still there" || echo "gone"'
```

```text
…
still there
```

Switching the VM off and on keeps the disk. Now move the VM to the other cell:

```sh
ectoctl move scratch --to cell-b
ectoctl console scratch -- 'dd if=/dev/vda bs=1M skip=200 count=1 2>/dev/null | grep -q hello && echo "still there" || echo "gone"'
```

```text
…
gone
```

The new host made a new disk from the image. The same happens when the host is emptied or lost, and
when the VM crashes. Nobody can bring the old content back.

## Clean up

```sh
kubectl delete -f examples/scratch.yaml -f examples/web.yaml -f examples/data-volume.yaml -f examples/network.yaml
```

Next: [Move a VM](move.md).
