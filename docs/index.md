---
icon: lucide/play
title: "Home"
description: "A whole ectobase on your own computer, to try it and to test it"
hide:
  - navigation
  - toc
---

<div class="ectobase-hero" markdown="1">
<div class="ectobase-hero__content" markdown="1">

# Try and test ectobase

A whole [ectobase](https://ectobase.dev) on one computer: central, two cells with three hosts, real VMs, a small Ceph and an
EVPN network. Start it to see how ectobase works, or to test a change of it.

[Try it :material-arrow-right:](try/index.md){ .md-button .md-button--primary }
[Run the tests](tests/run.md){ .md-button }

</div>
<div class="ectobase-hero__logo" markdown="1">

![The logo of ectobase, an octopus in an astronaut's helmet](assets/logo.svg)

</div>
</div>

## Two reasons to be here

| You want to | Start with |
|---|---|
| see ectobase work | [Before you start](try/index.md). About an hour, step by step: a VM, its disks, moving it while it runs, and what happens when a host, central or a cell is lost |
| test a change of core or of a provider with real VMs | [Run the tests](tests/run.md) |
| know what is tested end to end | [The scenarios](tests/scenarios.md) |
| find out why a run is red | [When a run is red](tests/red.md) |

## When to use something else

| You want to | Take |
|---|---|
| install ectobase for others to use | [Install central and a cell](https://ectobase.dev/operate/install/). What is here has short time limits and databases that forget everything, and works for one year |
| test a provider or a failure without VMs, KVM or Docker | [the simulator](https://ectobase.dev/providers/simulator/) of core |

## What you need

- Linux on x86_64 with KVM, Docker as root, and [Nix](https://nixos.org/download/). [The details](try/index.md#what-you-need)
- 9 GiB of free memory, and about 37 GiB of free disk space for the first start

!!! warning "It works with your computer's kernel"

    The environment uses privileged containers, so it has the rights of root on your computer. It loads kernel modules and leaves them
    loaded. [What it changes on your computer](try/your-machine.md) has the whole list, and how to undo it.

ectobase is a prototype. Nobody runs it in production yet.
