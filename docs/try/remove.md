---
title: "Stop and remove it"
description: "Remove the environment and check that nothing is left on your computer"
---

# Stop and remove it

This removes the environment, with every VM and disk in it, and its contexts in your kubeconfig. It checks that nothing is
left on your computer:

``` { .sh .not-tested }
make demo-down
```

```text
…
2026/12/27 11:20:31 down: the host is clean
2026/12/27 11:20:31 down: ok
```

There is no pause. An environment that you want to go on with stays running, and works for **one year**. After that
the certificates in its contexts have expired: remove it and make a new one.

## If that fails

`make demo-down` says what is still there. Run it again first. If it cannot run at all, or still leaves something, this
script does the same with Docker and kind alone:

``` { .sh .not-tested }
hack/cleanup-host.sh
```

It ends with `cleanup-host: the host is clean`. It leaves the contexts in your kubeconfig, and says how to remove them. It
removes no Docker images either. This lists them:

``` { .sh .not-tested }
docker images 'localhost/ectobase-e2e/*'
```

## What stays

The kernel modules stay loaded until you restart the computer, and the images and tools stay in `/nix/store`, so that the
next start is quick. [What it changes on your computer](your-machine.md) has the whole list and how to undo the rest.
To get the disk space back, leave the shell of `nix develop`, delete the repository and run:

``` { .sh .not-tested }
nix-collect-garbage
```

This removes everything in `/nix/store` that nothing on your computer uses, not only what came from here.
