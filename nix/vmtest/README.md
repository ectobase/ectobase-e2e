# The tests in VMs

These run ectobase on three machines, for what kind's containers cannot do: a host that loses its power, and disks on the
host itself. [Tests in VMs](https://e2e.ectobase.dev/tests/vms/) says what each does, what it needs and what it does not
show. [Tests with several machines](https://ectobase.dev/contribute/vm-tests/) describes the library that runs them, core's `lib.vmtest`.

| Command | Script | Machines |
|---|---|---|
| `make test-vm` | `reboot.py` | VMs only |
| `make test-vm-ephemeral` | `ephemeral.py` | VMs, or containers with `VMTEST_MACHINES=containers` |
| `make test-vm-ephemeral-loss` | `ephemeral-loss.py` | VMs only |

| File | Is |
|---|---|
| `default.nix` | the three machines, and the list of the tests |
| `charts.nix` | the containers' command lines as systemd units |
| `pki.sh` | the certificates |
| `setup.py` | the installation, and what all tests share |
| `disks.py` | what the two tests of disks on the host share |
