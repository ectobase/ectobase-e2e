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

[examples/data-volume.yaml](https://github.com/ectobase/ectobase-e2e/blob/main/examples/data-volume.yaml) is an empty disk.
Create it, save the VM's boot ID and add the disk to the running VM.

```sh
kubectl apply -f examples/data-volume.yaml
kubectl wait volume/web-data --for=condition=Ready --timeout=2m
boot() { ectoctl console web -- cat /proc/sys/kernel/random/boot_id; }
before=$(boot)
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
```

`Ready` means that Ceph has made the disk. Wait for the Machine to report `attached` for `data` and take
its serial number from the same entry. It is the first 20 characters of the Volume's UID. The device name
can change, and the VM also has a small read-only disk with its configuration.

```sh
on_data_disk() {
  local data='.status.volumes[?(@.name=="data")]' serial
  serial=$(kubectl wait machine/web --timeout=2m --for="jsonpath={$data.attached}=true" \
    -o "jsonpath={$data.serial}") || return
  [ -n "$serial" ] || { echo "web-data has no serial number"; return 1; }
  ectoctl console web -- "serial=$serial;" \
    'for how in hotplug rescan; do' \
    '  if [ "$how" = rescan ]; then echo 1 >/sys/bus/pci/rescan; fi;' \
    '  for try in 0 1 2 3 4 5; do' \
    '    [ "$try" = 0 ] || sleep 1;' \
    '    name=$(grep -lFx "$serial" /sys/block/vd*/serial | cut -d/ -f4);' \
    '    disk=/dev/$name; [ -b "$disk" ] && break 2;' \
    '  done;' \
    'done; [ -b "$disk" ] || { echo "no disk with serial $serial"; exit 1; };' \
    'echo "web-data ($how)";' "$1"
}
```

The function runs your command in the guest only when it finds the right disk, with its path in `$disk`.
Write to it, read back and check that the VM kept its boot ID.

```sh
on_data_disk 'echo "my data" >"$disk" && sync && head -n 1 "$disk"'
after=$(boot)
[ -n "$after" ] && [ "$after" = "$before" ] && echo "it ran on"
```

```text
web-data (hotplug)
my data
it ran on
```

`hotplug` means Linux noticed the disk on its own. If it has not done so after five seconds, the function
asks Linux to scan the PCI bus once and waits up to five more seconds. If that finds the disk, you see
`web-data (rescan)` and can go on. The guide test expects `hotplug` both times.

If you see `rescan` or either wait times out, save the output of `ectoctl status web` and
`kubectl get machine web -o yaml` before restarting the VM. Compare the serial numbers with
`ectoctl console web -- 'grep . /sys/block/vd*/serial'`. On Linux with udev you can also use
`/dev/disk/by-id/virtio-<serial>`.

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

Give it back to the running VM and find it again by its serial number. Linux reports the size in
512-byte sectors, so 2,097,152 of them make one GiB.

```sh
kubectl patch machine web --type=json -p '[{"op":"add","path":"/spec/volumes/-","value":{"name":"data","volumeRef":{"name":"web-data"}}}]'
on_data_disk 'sectors=$(cat "/sys/block/$name/size") && echo "size: $((sectors / 2097152)) GiB" && head -n 1 "$disk"'
[ "$(boot)" = "$before" ] && echo "it ran on" || echo "it was started again"
```

```text
web-data (hotplug)
size: 2 GiB
my data
it ran on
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
