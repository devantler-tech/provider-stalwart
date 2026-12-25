# ====================================================================================
# Setup Project
PROJECT_NAME := provider-stalwart
PROJECT_REPO := github.com/devantler-tech/$(PROJECT_NAME)

PLATFORMS ?= linux_amd64 linux_arm64
# A tool download that fails part-way must not leave a file that later runs
# take for the installed tool: remove the target of any recipe that fails.
.DELETE_ON_ERROR:
-include build/makelib/common.mk

# ====================================================================================
# Setup Output

-include build/makelib/output.mk

# ====================================================================================
# Setup Go

# Every go command run by make uses go.mod's own Go version, the same one CI
# sets up, downloading it on first use if the local Go differs. golangci-lint
# in particular is a prebuilt binary that cannot typecheck a standard library
# newer than the Go that built it, and GOTOOLCHAIN=auto only ever upgrades.
# Override with GOTOOLCHAIN=local to use the Go on your PATH instead.

GOTOOLCHAIN ?= go$(shell awk '$$1 == "go" { v = $$2; if (v ~ /^[0-9]+\.[0-9]+$$/) v = v ".0"; print v; exit }' go.mod)
export GOTOOLCHAIN

NPROCS ?= 1
# At least 1: go test refuses -p 0, which half of one CPU would give.
GO_TEST_PARALLEL := $(shell n=$$(( $(NPROCS) / 2 )); [ $$n -ge 1 ] || n=1; echo $$n)
GO_STATIC_PACKAGES = $(GO_PROJECT)/cmd/provider
GO_LDFLAGS += -X $(GO_PROJECT)/internal/version.Version=$(VERSION)
GO_SUBDIRS += cmd internal apis
GO111MODULE = on
GOLANGCILINT_VERSION = 2.16.0
-include build/makelib/golang.mk

# The build submodule's go.clean, which make clean runs, empties the Go build,
# test and module caches. By default other projects share those, so point it at
# caches of this project's own, which it may empty.
go.clean: export GOCACHE := $(CACHE_DIR)/go-build
go.clean: export GOMODCACHE := $(CACHE_DIR)/go-mod

# go.test.unit runs the tests a second time piped into tee, whose exit status
# would hide a failure of that second run: its shell fails a pipeline when any
# command in it fails.
go.test.unit: SHELL := /usr/bin/env bash -o pipefail

# ====================================================================================
# Setup Kubernetes tools

KIND_VERSION = v0.33.0
# For local-deploy, which installs the built package into Crossplane on kind.
CROSSPLANE_VERSION = 2.5.0

# The CLI that builds the package. Never use a 1.x one: it drops
# spec.capabilities when it rebuilds package/crossplane.yaml, and the package
# then installs and reports Healthy but reconciles nothing.
CROSSPLANE_CLI_VERSION ?= v2.5.1
-include build/makelib/k8s_tools.mk

# ====================================================================================
# Setup Images

IMAGES = $(PROJECT_NAME)
# imagelight.mk runs mktemp -d while make reads it, unless IMAGE_TEMP_DIR is
# already set, so every make invocation left an empty directory behind. Here it
# is made only when a recipe first uses it. The image's own Makefile still makes
# one for each image build and removes it with img.done.
IMAGE_TEMP_DIR = $(eval IMAGE_TEMP_DIR := $$(shell mktemp -d))$(IMAGE_TEMP_DIR)
-include build/makelib/imagelight.mk

# ====================================================================================
# Setup XPKG

XPKG_REG_ORGS ?= ghcr.io/devantler-tech
# Channel tags are inferred, so nothing is promoted.
XPKG_REG_ORGS_NO_PROMOTE ?= ghcr.io/devantler-tech
XPKGS = $(PROJECT_NAME)
-include build/makelib/xpkg.mk

# Without the build submodule none of the includes above define a target, so
# the first rule below would become the default goal. Set it up instead.
ifeq ($(wildcard build/makelib/common.mk),)
.DEFAULT_GOAL := fallthrough
endif

# NOTE(hasheddan): we force image building to happen prior to xpkg build so that
# we ensure image is present in daemon.
xpkg.build.provider-stalwart: do.build.images

fallthrough: submodules
	@echo Initial setup complete. Running make again . . .
	@make

# Update the submodules, such as the common build scripts.
submodules:
	@git submodule sync
	@git submodule update --init --recursive

# NOTE(hasheddan): the build submodule currently overrides XDG_CACHE_HOME in
# order to force the Helm 3 to use the .work/helm directory. This causes Go on
# Linux machines to use that directory as the build cache as well. We should
# adjust this behavior in the build submodule because it is also causing Linux
# users to duplicate their build cache, but for now we just make it easier to
# identify its location in CI so that we cache between builds.
go.cachedir:
	@go env GOCACHE

go.mod.cachedir:
	@go env GOMODCACHE

# NOTE(hasheddan): we must ensure up is installed in tool cache prior to build
# as including the k8s_tools machinery prior to the xpkg machinery sets UP to
# point to tool cache.
build.init: $(CROSSPLANE_CLI)

# The base URL of the Stalwart management API that run and dev give the
# provider, which has no default: make run SERVER_URL=https://mail.example.com
SERVER_URL ?=
# The recipes read the URL from their environment, so that no character in it
# can break their shell commands. Make itself expands a $ in a value set on its
# command line, so write it as $$ there, or set SERVER_URL in the environment.
export SERVER_URL

server-url.check:
	@if [ -z "$$SERVER_URL" ]; then $(ERR) SERVER_URL is required, such as SERVER_URL=https://mail.example.com; false; fi

# This is for running out-of-cluster locally, and is for convenience. Running
# this make target will print out the command which was used. For more control,
# try running the binary directly with different arguments.
run: go.build server-url.check
	@$(INFO) Running Crossplane locally out-of-cluster . . .
	@# To see other arguments that can be provided, run the command with --help instead
	$(GO_OUT_DIR)/provider --debug --no-leader-election --server-url="$$SERVER_URL"

dev: server-url.check $(KIND) $(KUBECTL)
	@$(INFO) Creating kind cluster
	@$(KIND) create cluster --name=$(PROJECT_NAME)-dev
	@$(KUBECTL) cluster-info --context kind-$(PROJECT_NAME)-dev
	@$(INFO) Installing Stalwart provider CRDs
	@$(KUBECTL) apply -R -f package/crds
	@$(INFO) Starting Stalwart provider controllers
	@$(GO) run cmd/provider/main.go --debug --no-leader-election --server-url="$$SERVER_URL"

dev-clean: $(KIND) $(KUBECTL)
	@$(INFO) Deleting kind cluster
	@$(KIND) delete cluster --name=$(PROJECT_NAME)-dev

# Build the package, install Crossplane on a kind cluster, install the package
# and wait until the provider is healthy and running. The package is installed
# by a sub-make so that make -j cannot start it before the package is built and
# Crossplane runs.
# The provider needs --server-url, which the runtime configuration in
# LOCAL_DRC_FILE gives it; the deploy target needs yq to read that file.
#
# A Deployment is Available as soon as its pod starts, even when the provider
# exits at once, so local-deploy then waits until the provider's pod is
# Ready, gives a crash time to show, and requires the pod still Ready with no
# restart.
#
# A second run on the same kind cluster loads the new image under the same tag
# and applies the same package and DeploymentRuntimeConfig, which leaves the
# old pod running the old image. So local-deploy deletes the provider's pods
# and checks the one the Deployment starts from the image just loaded.
LOCAL_DRC_FILE := cluster/local/runtimeconfig.yaml
CROSSPLANE_NAMESPACE ?= crossplane-system
PROVIDER_POD := -n $(CROSSPLANE_NAMESPACE) pod -l pkg.crossplane.io/provider=$(PROJECT_NAME)

local-deploy: build controlplane.up $(YQ)
	@$(MAKE) local.xpkg.deploy.provider.$(PROJECT_NAME) DRC_FILE=$(LOCAL_DRC_FILE)
	@$(INFO) running locally built provider
	@$(KUBECTL) wait provider.pkg $(PROJECT_NAME) --for condition=Healthy --timeout 5m
	@$(KUBECTL) -n $(CROSSPLANE_NAMESPACE) wait --for=condition=Available deployment --all --timeout=5m
	@$(KUBECTL) delete $(PROVIDER_POD) --wait=true >/dev/null
	@for i in $$(seq 60); do \
		[ -n "$$($(KUBECTL) get $(PROVIDER_POD) -o name)" ] && exit 0; sleep 5; \
	done; $(ERR) no provider pod started after the old one was deleted; false
	@$(KUBECTL) wait $(PROVIDER_POD) --for=condition=Ready --timeout=5m
	@sleep 30
	@$(KUBECTL) wait $(PROVIDER_POD) --for=condition=Ready --timeout=10s
	@restarts="$$($(KUBECTL) get $(PROVIDER_POD) -o jsonpath='{.items[*].status.containerStatuses[*].restartCount}')"; \
		if [ -z "$$restarts" ] || echo "$$restarts" | grep -q '[1-9]'; then $(ERR) the provider restarted: "$$restarts"; false; fi
	@holder="$$($(KUBECTL) -n $(CROSSPLANE_NAMESPACE) get lease crossplane-leader-election-$(PROJECT_NAME) -o jsonpath='{.spec.holderIdentity}' 2>/dev/null)"; \
		pod="$$($(KUBECTL) get $(PROVIDER_POD) -o jsonpath='{.items[0].metadata.name}')"; \
		if [ -z "$$pod" ] || [ "$${holder%_*}" != "$$pod" ]; then $(ERR) the provider pod does not hold the leader lease: "$$holder"; false; fi
	@$(OK) running locally built provider

# Try the examples on the cluster of local-deploy, as a new user would, against the
# fake Stalwart of the tests.
first-use: $(KIND) $(KUBECTL)
	@$(INFO) trying the examples
	@KIND=$(KIND) KUBECTL=$(KUBECTL) KIND_CLUSTER_NAME=$(KIND_CLUSTER_NAME) ./hack/first-use.sh || $(FAIL)
	@$(OK) trying the examples

# Validate every example manifest against the generated CRDs. Needs kubectl and
# a KUBECONFIG pointing at a disposable cluster.
validate-examples:
	@$(INFO) validating example manifests
	@./hack/validate-examples.sh || $(FAIL)
	@$(OK) validating example manifests

.PHONY: submodules fallthrough server-url.check run dev dev-clean local-deploy first-use validate-examples

# ====================================================================================
# Special Targets

define CROSSPLANE_MAKE_HELP
Crossplane Targets:
    submodules            Update the submodules, such as the common build scripts.
    run                   Run crossplane locally, out-of-cluster. Useful for development.
    dev                   Run the controllers locally against a new kind cluster.
    local-deploy          Build the package and run it in Crossplane on a kind cluster.
    first-use             Try the examples on that cluster, against a fake Stalwart.
    validate-examples     Validate examples/ against the generated CRDs.

endef
# The reason CROSSPLANE_MAKE_HELP is used instead of CROSSPLANE_HELP is because the crossplane
# binary will try to use CROSSPLANE_HELP if it is set, and this is for something different.
export CROSSPLANE_MAKE_HELP

crossplane.help:
	@echo "$$CROSSPLANE_MAKE_HELP"

help-special: crossplane.help

.PHONY: crossplane.help help-special

-include build/makelib/local.xpkg.mk

# local.xpkg.sync does not stop when a package fails to extract, and every
# local build has the same cache name, so it would copy the cache a previous
# run left as if it were this build's. It also extracts every package in the
# output directory, earlier versions included, into that one name, so the last
# one it reaches wins; a package another platform built earlier would too, as
# local-deploy builds only this host's. Start it from an empty cache with only
# this build's package, so it can deploy nothing else, and fails without it.
local.xpkg.sync: local.xpkg.cache.clean
local.xpkg.cache.clean:
	@test -n "$(XPKG_OUTPUT_DIR)" || { $(ERR) XPKG_OUTPUT_DIR is empty; false; }
	@rm -rf "$(XPKG_OUTPUT_DIR)/cache"
	@for f in "$(XPKG_OUTPUT_DIR)"/linux_*/*.xpkg; do \
		case "$$f" in */linux_$(ARCH)/*-$(VERSION).xpkg) ;; *) rm -f "$$f";; esac; \
	done
.PHONY: local.xpkg.cache.clean
-include build/makelib/controlplane.mk

# CI runs these before every build, as provider-upjet-unifi does.
vendor: modules.download
vendor.check: modules.check
