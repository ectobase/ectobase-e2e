# ectobase-e2e

The end-to-end suite of [ectobase](https://github.com/ectobase/ectobase).
It runs the whole system in three kind clusters on one host, with the
real Helm charts and Nix-built images of core and the three providers
(Ceph with krbd, cloud-hypervisor, the evpn fabric), and checks the golden
path, live and offline migration, host loss, cross-pool migration and pool
loss.

`nix develop` provides the toolchain. The four repositories are flake
inputs pinned by `flake.lock`; `make help` lists the targets.
