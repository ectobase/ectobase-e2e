# The tests in VMs

`make test-vm` and `make test-vm-ephemeral` run ectobase in three NixOS VMs, for what kind's containers cannot do: a host that
loses its power, and disks on the host itself. [Tests in VMs](https://e2e.ectobase.dev/tests/vms/) says what each does, what it
needs and what it does not show.

| File | Is |
|---|---|
| `default.nix` | the three VMs |
| `charts.nix` | the containers' command lines as systemd units |
| `pki.sh` | the certificates |
| `setup.py` | the installation, and what the tests share |
| `reboot.py`, `ephemeral.py` | the tests |
