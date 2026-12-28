# shellcheck shell=bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The groups of hack/ci.sh in this repository: NAME WHEN MINUTES DESCRIPTION. A draft pull request
# runs those with draft. A ready one and main run those with ready too. Once a week main runs those
# with weekly too. Those with manual run only by name. After the minutes the job is stopped. Those with
# weekly also run each night with the newest main of core and the providers: add a new one to the job
# test of .github/workflows/bump-inputs.yml.
#
# Why a group is not ready:
# - e2e, live-migration and guide make a whole environment, and take one to two hours each.
# - e2e-planned and e2e-outages are e2e in two parts, for the case that it does not fit one job.
# - vm-ephemeral builds core and the providers. Its machines are VMs, and containers on a hosted runner.
# - vm-reboot and vm-loss need VMs as their machines. A hosted runner is a VM itself, so the
#   VMs of the test are three levels deep there. That is too slow with an AMD processor, and which one
#   a runner has is chance.
# shellcheck disable=SC2034 # hack/ci.sh reads it
groups='
lint            draft   30  linters, workflows, scripts
generated       ready   20  go.mod, go.sum and the help of the commands are current
nix             ready   45  the documentation, the charts and the guest build, and every image and VM test evaluates
govulncheck     ready   20  known vulnerabilities that the Go code calls
unit            ready   30  every Go test that needs no environment
guest           ready   30  the guest of the tests boots, in a VM
e2e             weekly  180 the end-to-end scenarios
live-migration  weekly  120 live migration, in an environment with it on
guide           weekly  150 every command of the pages under Try it
e2e-planned     manual  150 half of e2e: planned work, and a provider that is away
e2e-outages     manual  150 half of e2e: central, a host and a cell are away
vm-ephemeral    weekly  90  disks on the host itself: reboots, a process that dies, a move
vm-loss         manual  90  disks on the host itself, and the host loses its power, in VMs
vm-reboot       manual  90  a host loses its power, in VMs
'

# The scenarios of TestE2E in the two halves. Environment and GoldenPath make what the others use,
# and the outages need vm-a and vm-b where OfflineMigration leaves them. A test of the group lint
# checks that every scenario is in one of them.
declare -A parts=(
  [planned]='Environment|GoldenPath|CellIsolation|DrainOffline|OfflineMigration|SameHostRecovery|TwoNetworks|ProviderIndependence|Cleanup'
  [outages]='Environment|GoldenPath|DrainOffline|OfflineMigration|CentralLoss|CellRecoversAlone|HostLoss|CellDisconnect|Cleanup'
)

run_unit() { suite -timeout 25m -- ./...; }
run_guest() { make guest-smoke; }

# The images are left to the jobs that use them: all of them take more room than a runner has.
run_nix() {
  local p set targets=()
  for set in packages checks; do
    say "evaluate the $set"
    nix eval --json ".#$set.x86_64-linux" --apply 'builtins.mapAttrs (_: p: p.drvPath)' >/dev/null
  done
  for p in docs charts guest calico-manifest cert-manager-manifest image-e2e-hostkit image-e2e-registry; do targets+=(".#$p"); done
  nix build --no-link --keep-going --print-build-logs "${targets[@]}"
}

# environment TIMEOUT TARGET... runs make for a group that makes an environment. TIMEOUT is for its
# start, with the build of the images, and the scenarios. The minutes of the group leave room for
# the runner, the logs and the removal.
environment() {
  export E2E_TIMEOUT=$1
  shift
  # shellcheck disable=SC2154 # hack/ci.sh sets it
  make "$@" 2>&1 | tee "$logs/run.log"
}
# The $ of a test's name is doubled for make.
run_e2e() { environment 140m e2e E2E_RUN='^(TestE2E|TestLiveMigrationRefused)$$'; }
run_e2e_planned() { environment 110m e2e E2E_RUN="^TestE2E\$\$/^(${parts[planned]})\$\$"; }
run_e2e_outages() { environment 110m e2e E2E_RUN="^TestE2E\$\$/^(${parts[outages]})\$\$"; }
run_live_migration() { environment 90m e2e-live-migration; }
run_guide() { environment 115m demo-test; }
run_vm_ephemeral() { make test-vm-ephemeral; }
run_vm_loss() { VMTEST_MACHINES=vms make test-vm-ephemeral-loss; }
run_vm_reboot() { VMTEST_MACHINES=vms make test-vm; }

# hack/ci.sh calls prepare before it enters the dev shell. Only a hosted runner is changed.
prepare() {
  case $1 in
    e2e* | live-migration | guide)
      hack/ci-runner.sh
      # Not in memory, which the VMs need.
      export TMPDIR_ROOT=${RUNNER_TEMP:-/tmp}
      ;;
  esac
}
