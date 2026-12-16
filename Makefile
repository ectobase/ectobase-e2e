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
	--override-input provider-evpn git+file://$(WORKSPACE)/ectobase-provider-evpn
endif
export E2E_NIX_FLAGS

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

.PHONY: e2e-preflight
e2e-preflight: ## Check the host: tools, /dev/kvm, Docker, free disk, stale state
	$(E2E_ENV_BUILD) && exec bin/e2e-env preflight

.PHONY: e2e-up
e2e-up: ## Make the environment and leave it running (E2E_KEEP_ON_FAILURE=1 keeps a failed one)
	$(E2E_ENV_BUILD) && exec bin/e2e-env up

.PHONY: e2e-down
e2e-down: ## Remove the environment and check that the host is clean
	$(E2E_ENV_BUILD) && exec bin/e2e-env down

# go test's -timeout. Its own alarm starts only at m.Run, after TestMain's
# Up, but the go command kills the test binary (SIGQUIT, with a goroutine
# dump) E2E_TIMEOUT + 1 min after it started: Up and the scenarios get
# that together. Down does not run then; make e2e's own Down does.
E2E_TIMEOUT ?= 120m
export E2E_KEEP

.PHONY: e2e
e2e: ## Up, the scenarios, Down (also after a go test timeout); E2E_KEEP=1 keeps the environment
	@$(E2E_ENV_BUILD) || exit 1; \
	rc=0; $(GO) test -tags e2e ./e2e -run TestE2E -v -count=1 -timeout $(E2E_TIMEOUT) $(testargs) || rc=$$?; \
	if [ "$(E2E_KEEP)" != 1 ]; then bin/e2e-env down || rc=1; fi; \
	exit $$rc

.PHONY: e2e-test
e2e-test: ## The scenarios against the environment make e2e-up made (it stays; the scenarios expect a fresh one)
	E2E_REUSE=1 $(GO) test -tags e2e ./e2e -run TestE2E -v -count=1 -timeout $(E2E_TIMEOUT) $(testargs)

.PHONY: bump-inputs
bump-inputs: ## Move the four repositories' pins to their main branches' heads
	nix flake update ectobase provider-ceph provider-ch provider-evpn

.PHONY: help
help: ## List the targets
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/'
