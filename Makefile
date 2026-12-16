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

.PHONY: bump-inputs
bump-inputs: ## Move the four repositories' pins to their main branches' heads
	nix flake update ectobase provider-ceph provider-ch provider-evpn

.PHONY: help
help: ## List the targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/'
