<p align="center"><img src="docs/assets/logo.svg" alt="ectobase" width="240"></p>

# ectobase-e2e

A whole [ectobase](https://github.com/ectobase/ectobase) on one computer: central, two cells with three hosts, real VMs, a small Ceph
and an EVPN network, in one kind cluster. It is there to try ectobase, and it is the environment of its end-to-end tests.

**Documentation: [e2e.ectobase.dev](https://e2e.ectobase.dev)**

| You want to | Read |
|---|---|
| see ectobase work, step by step | [Try it](https://e2e.ectobase.dev/try/) |
| know what it changes on your computer | [What it changes on your computer](https://e2e.ectobase.dev/try/your-machine/) |
| run the tests, also with your own core | [Run the tests](https://e2e.ectobase.dev/tests/run/) |
| know what is tested | [The scenarios](https://e2e.ectobase.dev/tests/scenarios/) |
| find out why a run is red | [When a run is red](https://e2e.ectobase.dev/tests/red/) |
| change something here | [Contribute](https://e2e.ectobase.dev/contribute/) |

ectobase is a prototype. Nobody runs it in production yet.

## The short form

You need Linux on x86_64 with KVM, Docker as root, [Nix](https://nixos.org/download/), 9 GiB of free memory and about 37 GiB of free disk space. **It uses privileged
containers and loads kernel modules on your computer.**

```sh
nix develop
make demo-up           # an environment to try ectobase in; kubectl and ectoctl get its contexts
ectoctl cell list      # look at it
make demo-down         # remove it, and check that nothing is left

make e2e               # or: the end-to-end tests, in an environment of their own
```

## License

[Apache-2.0](LICENSE)
