# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0

GO ?= go

# LOCAL=1 builds the sibling checkouts (../ectobase, ../ectobase-provider-*)
# instead of the revisions flake.lock pins: the tracked files of their
# working trees, committed or not (a dirty tree's images are tagged
# <rev>-dirty; untracked files are left out). Every nix call of the
# harness takes E2E_NIX_FLAGS.
WORKSPACE := $(abspath $(CURDIR)/..)
ifeq ($(LOCAL),1)
E2E_NIX_FLAGS += --override-input ectobase git+file://$(WORKSPACE)/ectobase \
	--override-input provider-ceph git+file://$(WORKSPACE)/ectobase-provider-ceph \
	--override-input provider-ch git+file://$(WORKSPACE)/ectobase-provider-cloud-hypervisor \
	--override-input provider-evpn git+file://$(WORKSPACE)/ectobase-provider-evpn \
	--override-input provider-local-ephemeral git+file://$(WORKSPACE)/ectobase-provider-local-ephemeral \
	--override-input provider-ovn git+file://$(WORKSPACE)/ectobase-provider-ovn
endif
# CORE_DIR=<path> builds core from that checkout (a linked worktree too)
# instead of its pin, and CEPH_DIR, CH_DIR, EVPN_DIR, EPHEMERAL_DIR and
# OVN_DIR a provider; the others keep theirs (or LOCAL=1's). For a revision that is on
# no remote branch yet.
override_dir = $(if $($(1)),--override-input $(2) git+file://$(abspath $($(1))))
E2E_NIX_FLAGS += $(call override_dir,CORE_DIR,ectobase) $(call override_dir,CEPH_DIR,provider-ceph) \
	$(call override_dir,CH_DIR,provider-ch) $(call override_dir,EVPN_DIR,provider-evpn) \
	$(call override_dir,EPHEMERAL_DIR,provider-local-ephemeral) $(call override_dir,OVN_DIR,provider-ovn)
export E2E_NIX_FLAGS

# Core and the providers publish the images of each commit of their main at
# ghcr.io/ectobase. The harness pulls those of exactly the pinned or overridden
# commit, and builds the others. E2E_BUILD_IMAGES=1 builds all of them.
E2E_BUILD_IMAGES ?= 0
export E2E_BUILD_IMAGES

# e2e-env is built into bin/ and exec'd, not go run: go run does not pass
# a signal on, so a SIGTERM to make would leave e2e-env running, holding
# the lock, without its Down.
E2E_ENV_BUILD = $(GO) build -o bin/e2e-env ./cmd/e2e-env

.PHONY: all
all: build

.PHONY: build
build: ## Build every package
	$(GO) build ./...

.PHONY: fmt
fmt: ## Format the sources
	$(GO) fmt ./...

.PHONY: vet
vet: ## go vet, without and with the e2e build tag
	$(GO) vet ./...
	$(GO) vet -tags e2e ./...

.PHONY: lint
lint: ## golangci-lint, without and with the e2e build tag
	golangci-lint run ./...
	golangci-lint run --build-tags e2e ./...

.PHONY: test
test: ## The unit tests (no Docker, no clusters)
	$(GO) test ./... $(testargs)

.PHONY: tidy
tidy: ## Tidy go.mod
	GOWORK=off $(GO) mod tidy

.PHONY: guest-smoke
guest-smoke: ## Boot the guest in cloud-hypervisor as you (no network) and check its init
	p=$$(nix build --no-link --print-out-paths $(E2E_NIX_FLAGS) .#guest) && hack/guest-smoke.sh "$$p"

# The tests with several machines (nix/vmtest), run by core's vmtest from the dev shell. The machines are VMs,
# or containers in a VM with VMTEST_MACHINES=containers. e2e-console is built here.
VMTEST_BIN ?= $(CURDIR)/bin/vmtest

.PHONY: test-vm test-vm-ephemeral test-vm-ephemeral-loss
test-vm: ## Crash and reboot a host under a VM, in NixOS VMs (needs /dev/kvm, no root, 6 GiB)
test-vm: VMTEST = reboot
test-vm-ephemeral: ## A VM's local ephemeral disk through reboots and moves, in NixOS VMs, or containers with VMTEST_MACHINES=containers
test-vm-ephemeral: VMTEST = ephemeral
test-vm-ephemeral-loss: ## A VM's local ephemeral disk when its host loses its power, in NixOS VMs
test-vm-ephemeral-loss: VMTEST = ephemeral-loss
test-vm test-vm-ephemeral test-vm-ephemeral-loss:
	CGO_ENABLED=0 GOWORK=off $(GO) build -o $(VMTEST_BIN)/ ./cmd/e2e-console
	ECTOBASE_VMTEST_BIN=$(VMTEST_BIN) vmtest vm-$(VMTEST) $(E2E_NIX_FLAGS)

.PHONY: test-kind-ephemeral
test-kind-ephemeral: ## The local ephemeral disks' volumeplugin as a pod, in a kind cluster of its own (Docker's storage on btrfs or XFS)
	kit="$$(nix build --no-link --print-out-paths $(E2E_NIX_FLAGS) .#ephemeral-kind)" && hack/ephemeral-kind.sh "$$kit"

.PHONY: e2e-preflight
e2e-preflight: ## Check the host: tools, /dev/kvm, Docker, free disk, stale state
	$(E2E_ENV_BUILD) && exec bin/e2e-env preflight

.PHONY: e2e-up
e2e-up: ## Make the environment and leave it running (E2E_KEEP_ON_FAILURE=1 keeps a failed one)
	$(E2E_ENV_BUILD) && exec bin/e2e-env up

.PHONY: e2e-down
e2e-down: ## Remove the environment and check that the host is clean
	$(E2E_ENV_BUILD) && exec bin/e2e-env down

# The demo is the same environment with everything on, for the pages of docs/try: the EXPERIMENTAL
# live migration, and the local ephemeral disks.
DEMO = E2E_LIVE_MIGRATION=1 E2E_LOCAL_EPHEMERAL=1

.PHONY: demo-up demo-down demo-test
demo-up: ## Make the environment to try ectobase in: two cells, every provider, live migration on. kubectl gets its contexts
	$(MAKE) e2e-up $(DEMO)
	@bin/e2e-env contexts
	@echo 'Next: https://e2e.ectobase.dev/try/start/#look-around'

demo-down: e2e-down ## Remove it and its contexts, and check that the host is clean

demo-test: ## Run every command of the pages of docs/try in an environment of its own; E2E_REUSE=1 takes that of make demo-up
	$(MAKE) e2e $(DEMO) E2E_RUN='^TestGuide$$$$'

# E2E_TIMEOUT bounds Up and the scenarios together: TestMain's deadline,
# after which the scenarios fail fast and TestMain still runs Down. go
# test's -timeout (bin/e2e-env go-timeout) adds the watchdog's grace,
# a budget for a failure's logs, Down's and a margin to it,
# so that the go command's kill (SIGQUIT, then SIGKILL, -timeout + 1 min
# after the binary started) never comes before TestMain's Down. make e2e
# runs Down once more for what TestMain cannot catch (a SIGKILL, a panic
# on a goroutine of a scenario's own). It first runs the preflight, so
# that the final Down never removes an environment the preflight refused
# (a kept one, say); with E2E_REUSE=1 it skips both.
E2E_TIMEOUT ?= 120m
export E2E_TIMEOUT E2E_KEEP E2E_REUSE

# E2E_LIVE_MIGRATION=1 makes an environment with the EXPERIMENTAL live
# migration on (internal/harness/live.go, values/live-*.yaml). Off by
# default; the default suite refuses such an environment, and
# TestLiveMigration any other.
E2E_LIVE_MIGRATION ?= 0
export E2E_LIVE_MIGRATION
# E2E_LOCAL_EPHEMERAL=1 adds the local ephemeral disks
# (internal/harness/localephemeral.go). Off by default, like the live migration.
E2E_LOCAL_EPHEMERAL ?= 0
export E2E_LOCAL_EPHEMERAL
# E2E_OVN=1 adds OVN as a second network provider beside evpn, which stays the one of
# the other tests (internal/harness/ovn.go). It loads openvswitch and geneve.
E2E_OVN ?= 0
export E2E_OVN
# E2E_RUN picks the test: the default suite, or the one of this opt-in.
ifeq ($(E2E_OVN),1)
E2E_RUN ?= ^TestOVN$$
else ifeq ($(E2E_LIVE_MIGRATION),1)
E2E_RUN ?= ^TestLiveMigration$$
else
E2E_RUN ?= ^TestE2E$$
endif

.PHONY: e2e
e2e: ## Preflight, Up, the scenarios, Down (also after a timeout); E2E_KEEP=1 keeps the environment
	@$(E2E_ENV_BUILD) || exit 1; \
	to=$$(bin/e2e-env go-timeout) || exit 1; \
	if [ "$(E2E_REUSE)" != 1 ]; then bin/e2e-env preflight || exit 1; fi; \
	rc=0; $(GO) test -tags e2e ./e2e -run '$(E2E_RUN)' -v -count=1 -timeout $$to $(testargs) || rc=$$?; \
	if [ "$(E2E_KEEP)" != 1 ] && [ "$(E2E_REUSE)" != 1 ]; then bin/e2e-env down || rc=1; fi; \
	exit $$rc

.PHONY: e2e-live-migration
e2e-live-migration: ## EXPERIMENTAL: the live migration scenario in an environment of its own, with live migration on
	$(MAKE) e2e E2E_LIVE_MIGRATION=1

.PHONY: e2e-ovn
e2e-ovn: ## EXPERIMENTAL: VMs in a VPC of OVN, and their moves offline and live, in an environment of its own
	$(MAKE) e2e E2E_OVN=1 E2E_LIVE_MIGRATION=1

# The downtime benchmark (https://e2e.ectobase.dev/tests/benchmark/): E2E_BENCH_ROUNDS rounds of one migration
# per case, none started later than E2E_BENCH_BUDGET after the first. There is a Machine
# for each number of volumes in E2E_BENCH_VOLUMES, and each gets an equal share of the
# budget; a case is one of them with one of E2E_BENCH_LOADS. The
# results go to E2E_BENCH_DIR (default: artifacts/bench/<time>); a directory
# that has some gets more.
E2E_BENCH_ROUNDS ?= 60
E2E_BENCH_BUDGET ?= 110m
E2E_BENCH_VOLUMES ?= 1 2
E2E_BENCH_LOADS ?= light heavy
export E2E_BENCH_ROUNDS E2E_BENCH_BUDGET E2E_BENCH_DIR E2E_BENCH_VOLUMES E2E_BENCH_LOADS

.PHONY: e2e-bench
e2e-bench: ## EXPERIMENTAL: measure the downtime of live migrations, in an environment of its own
	$(MAKE) e2e E2E_LIVE_MIGRATION=1 E2E_RUN='^TestLiveMigrationBenchmark$$$$' E2E_TIMEOUT=240m

.PHONY: e2e-bench-volumes
e2e-bench-volumes: ## EXPERIMENTAL: the downtime by the number of disks: 1 to 24, 20 live migrations each
	$(MAKE) e2e-bench E2E_BENCH_VOLUMES="1 2 4 8 16 24" E2E_BENCH_LOADS=light E2E_BENCH_ROUNDS=20 E2E_BENCH_BUDGET=180m

# Old and new code in turns, for a comparison: old, new, new, old, each turn
# in an environment of its own, 30 rounds (60 migrations per case and side).
# OLD and NEW are the overrides that make a side (CEPH_DIR=DIR CORE_DIR=DIR
# ...); empty is the pins. A turn that failed ends it; E2E_BENCH_TURNS="3-new
# 4-old" does the ones that are left. The results are in
# E2E_BENCH_DIR/<n>-<side>.
E2E_BENCH_TURNS ?= 1-old 2-new 3-new 4-old
E2E_BENCH_TURN_ROUNDS ?= 30
comma := ,
empty :=
turn_dirs = $(subst $(empty) $(empty),$(comma),$(strip $(patsubst %/,%,$(wildcard $(E2E_BENCH_DIR)/*-$(1)/))))

.PHONY: e2e-bench-turns
e2e-bench-turns: ## EXPERIMENTAL: the downtime benchmark of OLD='CEPH_DIR=DIR ...' and NEW='...' in turns, into E2E_BENCH_DIR
	@test -n "$(E2E_BENCH_DIR)" || { echo "set E2E_BENCH_DIR"; exit 1; }
	@set -e; for turn in $(E2E_BENCH_TURNS); do \
		case $$turn in \
		*-old) $(MAKE) e2e-bench E2E_BENCH_DIR=$(abspath $(E2E_BENCH_DIR))/$$turn E2E_BENCH_ROUNDS=$(E2E_BENCH_TURN_ROUNDS) $(OLD) ;; \
		*-new) $(MAKE) e2e-bench E2E_BENCH_DIR=$(abspath $(E2E_BENCH_DIR))/$$turn E2E_BENCH_ROUNDS=$(E2E_BENCH_TURN_ROUNDS) $(NEW) ;; \
		*) echo "$$turn: neither old nor new"; exit 1 ;; \
		esac; \
	done
	$(MAKE) e2e-bench-compare

.PHONY: e2e-bench-compare
e2e-bench-compare: ## How e2e-bench-turns' new side compares with its old one
	$(GO) run ./cmd/e2e-bench-report $(call turn_dirs,new) $(call turn_dirs,old)

.PHONY: e2e-bench-report
e2e-bench-report: ## The statistics of E2E_BENCH_DIR's results; BASELINE=DIR compares them with DIR's
	$(GO) run ./cmd/e2e-bench-report $(E2E_BENCH_DIR) $(BASELINE)

.PHONY: e2e-test
e2e-test: ## The scenarios against the environment make e2e-up made (it stays; the scenarios expect a fresh one)
	@$(E2E_ENV_BUILD) || exit 1; \
	to=$$(bin/e2e-env go-timeout) || exit 1; \
	E2E_REUSE=1 $(GO) test -tags e2e ./e2e -run '$(E2E_RUN)' -v -count=1 -timeout $$to $(testargs)

.PHONY: e2e-logs
e2e-logs: ## Collect the logs of the environment make e2e-up made into artifacts/<time>/
	$(E2E_ENV_BUILD) && exec bin/e2e-env logs

.PHONY: calico-hashes
calico-hashes: ## Set the hashes in nix/calico.json to those of the version there
	hack/update-calico.sh

.PHONY: bump-inputs
bump-inputs: ## Move the pins of core and the providers to their main branches, and go.mod with them
	hack/bump-inputs.sh

.PHONY: generated
generated: docs-reference tidy ## Bring every generated file up to date (CI checks it)

.PHONY: docs-reference
docs-reference: ## Write the help of the commands and the targets of make to docs/reference
	hack/docs-reference.sh

.PHONY: ci
ci: ## Run a group of CI, GROUP=NAME, or list the groups
	hack/ci.sh $(if $(GROUP),run $(GROUP),list)

.PHONY: help
help: ## List the targets
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/'
