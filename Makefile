# Copyright Contributors to the kubeadp project
SHELL := /bin/bash

all: build
.PHONY: all

# Version information
VERSION ?= dev
GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_DATE := $(shell date -u '+%Y-%m-%d_%H:%M:%S')

# Image URL to use for building/pushing image targets
IMG_REGISTRY ?= ghcr.io
IMG_ORG ?= kubeadp
IMG_NAME ?= kubeadp
IMG ?= $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):$(VERSION)

# PLATFORMS defines the target platforms for multi-arch build
PLATFORMS ?= linux/arm64,linux/amd64

# Go packages
GO_PACKAGES := $(addsuffix ...,$(addprefix ./,$(filter-out vendor/ test/ hack/ client/,$(wildcard */))))
GO_BUILD_PACKAGES := $(GO_PACKAGES)
GO_BUILD_PACKAGES_EXPANDED := $(GO_BUILD_PACKAGES)
GO_LD_FLAGS := -X main.Version=$(VERSION) -X main.GitCommit=$(GIT_COMMIT) -X main.BuildDate=$(BUILD_DATE)

# Local bin directory for tools
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

# controller-gen setup
CONTROLLER_GEN_VERSION := v0.16.5
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen

# golangci-lint (version auto-detected by ci/lint/run-lint.sh based on Go version)
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint

# Ensure GOPATH is set
check-env:
ifeq ($(GOPATH),)
	$(warning "environment variable GOPATH is empty, auto set from go env GOPATH")
export GOPATH=$(shell go env GOPATH)
endif
.PHONY: check-env

# Download controller-gen locally if not present
.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen if not present
$(CONTROLLER_GEN): $(LOCALBIN)
	@test -s $(CONTROLLER_GEN) || \
		GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION)

# golangci-lint is installed automatically by ci/lint/run-lint.sh

# Vendor dependencies
vendor:
	go mod tidy
	go mod vendor
.PHONY: vendor

# Update scripts
update-scripts:
	hack/update-deepcopy.sh
	hack/update-codegen.sh
.PHONY: update-scripts

# Update all generated code
update: check-env vendor update-scripts update-crds
.PHONY: update

# Generate CRDs
update-crds: controller-gen
	$(CONTROLLER_GEN) crd:crdVersions=v1 \
		paths="./api/v1alpha1" \
		output:crd:dir=./deploy/crds
	@echo "Copying CRDs to Helm chart..."
	@mkdir -p ./charts/kubeadp/crds
	@cp -f ./deploy/crds/*.yaml ./charts/kubeadp/crds/
	@echo "CRDs updated successfully in both locations"
.PHONY: update-crds

# Build unified kubeadp binary
build:
	go build -ldflags '$(GO_LD_FLAGS)' -o bin/kubeadp ./cmd/kubeadp
.PHONY: build

# Test runs unit tests only.
# Integration tests are excluded via build tags (//go:build integration).
# This follows the Kubernetes ecosystem convention (kubebuilder, controller-runtime)
# where tests remain alongside code but are separated by build tags.
# See: internal/controller/suite_test.go for detailed explanation.
test:
	go test -v ./internal/...
.PHONY: test

# Integration test runs envtest-based controller tests.
# Requires -tags=integration to include files with //go:build integration.
# envtest provides a local API server and etcd for testing without a full cluster.
# K8s version and setup-envtest version are auto-detected from go.mod.
integration-test:
	KUBEBUILDER_ASSETS="$$(LOCALBIN=$(LOCALBIN) ./ci/envtest/ensure-envtest.sh)" \
		go test -v -tags=integration ./internal/controller/... -coverprofile cover.out
.PHONY: integration-test

# Clean
clean:
	rm -rf bin/
	rm -rf vendor/
.PHONY: clean

# Verify
verify: check-env
	bash -x hack/verify-deepcopy.sh
	bash -x hack/verify-codegen.sh
.PHONY: verify

##@ Docker

# Build the docker image (includes UI build)
# Tags as :VERSION, :latest, and :dev so Kind/local-dev clusters work without extra steps.
# :latest is the production default; :dev is used in Kind clusters (avoids PullAlways).
docker-build: ui-build
	docker build \
		--network=host \
		--build-arg VERSION=$(VERSION) \
		--build-arg GIT_COMMIT=$(GIT_COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_DATE) \
		-t $(IMG) \
		-t $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):latest \
		-t $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):dev \
		.
.PHONY: docker-build

# Push the docker image
docker-push:
	docker push $(IMG)
.PHONY: docker-push

# Build and push docker image for multiple architectures (includes UI build)
docker-buildx: ui-build
	docker buildx create --use --name=kubeadp-builder || true
	docker buildx build \
		--platform=$(PLATFORMS) \
		--build-arg VERSION=$(VERSION) \
		--build-arg GIT_COMMIT=$(GIT_COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_DATE) \
		--tag $(IMG) \
		--push \
		.
.PHONY: docker-buildx

##@ Helm

# Package helm chart
helm-package:
	helm package charts/kubeadp -d dist/
.PHONY: helm-package

# Install helm chart
helm-install:
	helm install kubeadp charts/kubeadp \
		--namespace kubeadp-system \
		--create-namespace \
		--set controller.image.repository=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME) \
		--set controller.image.tag=$(VERSION)
.PHONY: helm-install

# Upgrade helm chart
helm-upgrade:
	helm upgrade kubeadp charts/kubeadp \
		--namespace kubeadp-system \
		--set controller.image.repository=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME) \
		--set controller.image.tag=$(VERSION)
.PHONY: helm-upgrade

# Uninstall helm chart
helm-uninstall:
	helm uninstall kubeadp --namespace kubeadp-system
.PHONY: helm-uninstall

# Template helm chart (dry-run)
helm-template:
	helm template kubeadp charts/kubeadp \
		--namespace kubeadp-system \
		--set controller.image.repository=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME) \
		--set controller.image.tag=$(VERSION)
.PHONY: helm-template

# Chart registry settings
CHART_REGISTRY ?= oci://$(IMG_REGISTRY)/$(IMG_ORG)/helm-charts
CHART_NAME ?= kubeadp

# Login to helm registry
helm-login: ## Login to helm OCI registry
	helm registry login $(IMG_REGISTRY)
.PHONY: helm-login

# Push helm chart to OCI registry
helm-push: helm-package ## Push helm chart to OCI registry
	helm push dist/$(CHART_NAME)-*.tgz $(CHART_REGISTRY)
.PHONY: helm-push

##@ UI

# Check if npm/yarn is available
UI_PACKAGE_MANAGER := $(shell command -v pnpm 2> /dev/null || command -v yarn 2> /dev/null || command -v npm 2> /dev/null)

# Build React UI
ui-install: ## Install UI dependencies
	cd ui && $(UI_PACKAGE_MANAGER) install
.PHONY: ui-install

ui-build: ## Build React UI for production
	@echo "Building React UI..."
	@echo "Syncing UI version to $(VERSION)..."
	@cd ui && npm pkg set version=$(VERSION:v%=%)
	@rm -rf ui/dist
	cd ui && $(UI_PACKAGE_MANAGER) run build
	@echo "UI build complete"
.PHONY: ui-build

ui-test: ## Run UI unit tests
	cd ui && $(UI_PACKAGE_MANAGER) test
.PHONY: ui-test

ui-test-coverage: ## Run UI tests with coverage report
	cd ui && $(UI_PACKAGE_MANAGER) run test:coverage
.PHONY: ui-test-coverage

ui-dev: ## Run UI development server
	cd ui && $(UI_PACKAGE_MANAGER) run dev
.PHONY: ui-dev

ui-dev-mock: ## Run UI dev server with mock API (no backend needed)
	cd ui && $(UI_PACKAGE_MANAGER) run dev:mock
.PHONY: ui-dev-mock

ui-clean: ## Clean UI build artifacts
	rm -rf ui/dist
	rm -rf ui/node_modules
.PHONY: ui-clean

##@ Development

# Run controller locally
run:
	go run ./cmd/kubeadp controller
.PHONY: run

# Run server locally
run-server: ## Run UI server locally
	go run ./cmd/kubeadp server
.PHONY: run-server

# Format code
fmt:
	go fmt ./...
.PHONY: fmt

# Lint code (auto-detects and installs compatible golangci-lint version)
lint:
	@LOCALBIN=$(LOCALBIN) ./ci/lint/run-lint.sh
.PHONY: lint

##@ Local Development

# Kind cluster name for local development
LOCAL_DEV_CLUSTER ?= kubeadp
LOCAL_DEV_IMG_TAG ?= dev
LOCAL_DEV_AGENTS := echo

# All images needed for local dev (controller + agents)
LOCAL_DEV_CONTROLLER_IMG := $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME)
LOCAL_DEV_AGENT_IMGS := $(foreach a,$(LOCAL_DEV_AGENTS),$(IMG_REGISTRY)/$(IMG_ORG)/kubeadp-$(a))

# Verify kubectl context matches the Kind local-dev cluster to prevent
# accidental modification of remote/production clusters (e.g. k3s-prod)
# by helm upgrade / kubectl apply during local-dev targets.
.PHONY: local-dev-check-context
local-dev-check-context:
	@EXPECTED_CTX="kind-$(LOCAL_DEV_CLUSTER)"; \
	CURRENT_CTX=$$(kubectl config current-context 2>/dev/null || echo ""); \
	CLUSTER_EXISTS=""; \
	if kind get clusters 2>/dev/null | grep -q "^$(LOCAL_DEV_CLUSTER)$$"; then CLUSTER_EXISTS=1; fi; \
	if [ -z "$$CLUSTER_EXISTS" ] && [ -z "$$CURRENT_CTX" ]; then \
		echo "kubectl context check: no current context and Kind cluster does not exist yet (will be created)"; \
		exit 0; \
	fi; \
	if [ "$$CURRENT_CTX" != "$$EXPECTED_CTX" ]; then \
		echo ""; \
		echo "ERROR: kubectl context mismatch."; \
		echo "  Current:  $$CURRENT_CTX"; \
		echo "  Expected: $$EXPECTED_CTX"; \
		echo ""; \
		echo "Refusing to run local-dev target against a non-local cluster."; \
		if [ -z "$$CLUSTER_EXISTS" ]; then \
			echo "(The '$(LOCAL_DEV_CLUSTER)' Kind cluster does not exist yet; it will be created by local-dev-setup.)"; \
			echo "Create the cluster and switch context:"; \
			echo "  kind create cluster --name $(LOCAL_DEV_CLUSTER)"; \
		fi; \
		echo "Switch context first:"; \
		echo "  kubectl config use-context $$EXPECTED_CTX"; \
		echo ""; \
		exit 1; \
	fi; \
	echo "kubectl context verified: $$EXPECTED_CTX"

local-dev-setup: local-dev-check-context ## One-command local dev setup: cluster, images, helm, test resources
	@echo "=== kubeadp Local Dev Setup ==="
	@# Step 1: Create Kind cluster (idempotent)
	@if kind get clusters 2>/dev/null | grep -q "^$(LOCAL_DEV_CLUSTER)$$"; then \
		echo "[1/5] Kind cluster '$(LOCAL_DEV_CLUSTER)' already exists, reusing"; \
	else \
		echo "[1/5] Creating Kind cluster '$(LOCAL_DEV_CLUSTER)'..."; \
		kind create cluster --name $(LOCAL_DEV_CLUSTER); \
	fi
	@# Step 2: Build images (controller + agents)
	@echo "[2/5] Building images..."
	@$(MAKE) docker-build
	@for agent in $(LOCAL_DEV_AGENTS); do \
		echo "  Building agent: $$agent"; \
		$(MAKE) agent-build AGENT=$$agent; \
	done
	@# Step 3: Load images into Kind (all images use :dev tag uniformly)
	@echo "[3/5] Loading images into Kind..."
	@kind load docker-image $(LOCAL_DEV_CONTROLLER_IMG):$(LOCAL_DEV_IMG_TAG) --name $(LOCAL_DEV_CLUSTER)
	@for img in $(LOCAL_DEV_AGENT_IMGS); do \
		docker tag $$img:$(VERSION) $$img:$(LOCAL_DEV_IMG_TAG) 2>/dev/null || true; \
		kind load docker-image $$img:$(LOCAL_DEV_IMG_TAG) --name $(LOCAL_DEV_CLUSTER); \
	done
	@# Step 4: Deploy with Helm (all images use :dev tag; systemImage overrides DefaultOperatorImage for init containers)
	@echo "[4/5] Deploying kubeadp with Helm..."
	@helm upgrade --install kubeadp ./charts/kubeadp \
		--namespace kubeadp-system \
		--create-namespace \
		--set controller.image.pullPolicy=Never \
		--set controller.image.tag=$(LOCAL_DEV_IMG_TAG) \
		--set agent.image.pullPolicy=Never \
		--set server.enabled=true \
		--set server.image.tag=$(LOCAL_DEV_IMG_TAG) \
		--set kubeadpConfig.systemImage.image=$(LOCAL_DEV_CONTROLLER_IMG):$(LOCAL_DEV_IMG_TAG) \
		--set kubeadpConfig.systemImage.imagePullPolicy=Never \
		--wait --timeout 120s
	@# Step 5: Deploy local-dev test resources
	@echo "[5/5] Deploying test resources..."
	@kubectl apply -k deploy/local-dev/
	@echo ""
	@echo "=== Setup Complete ==="
	@echo "Controller: kubectl get pods -n kubeadp-system"
	@echo "Agents:     kubectl get agent -n test"
	@echo "Template:   kubectl get agenttemplate -n test"
	@echo "UI:         kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746"
.PHONY: local-dev-setup

local-dev-reload: local-dev-check-context ## Rebuild and reload all images into local dev cluster
	@# Note: KubeadpConfig.systemImage is set during local-dev-setup via Helm
	@# and persists across reloads. No need to re-run helm upgrade here.
	@echo "=== Rebuilding and reloading images ==="
	@$(MAKE) docker-build
	@for agent in $(LOCAL_DEV_AGENTS); do \
		$(MAKE) agent-build AGENT=$$agent; \
	done
	@kind load docker-image $(LOCAL_DEV_CONTROLLER_IMG):$(LOCAL_DEV_IMG_TAG) --name $(LOCAL_DEV_CLUSTER)
	@for img in $(LOCAL_DEV_AGENT_IMGS); do \
		docker tag $$img:$(VERSION) $$img:$(LOCAL_DEV_IMG_TAG) 2>/dev/null || true; \
		kind load docker-image $$img:$(LOCAL_DEV_IMG_TAG) --name $(LOCAL_DEV_CLUSTER); \
	done
	@kubectl rollout restart deployment -n kubeadp-system
	@kubectl rollout status deployment/kubeadp-controller -n kubeadp-system --timeout=90s
	@echo "Reload complete"
.PHONY: local-dev-reload

local-dev-teardown: local-dev-check-context ## Delete Kind cluster and all local dev resources
	@echo "=== Tearing down local dev environment ==="
	@kubectl delete -k deploy/local-dev/ --ignore-not-found=true 2>/dev/null || true
	@helm uninstall kubeadp -n kubeadp-system 2>/dev/null || true
	@kind delete cluster --name $(LOCAL_DEV_CLUSTER) 2>/dev/null || true
	@echo "Teardown complete"
.PHONY: local-dev-teardown

# OpenTelemetry observability images for local-dev testing
OTEL_COLLECTOR_IMG := otel/opentelemetry-collector-contrib:0.119.0
JAEGER_IMG := jaegertracing/all-in-one:latest

load-otel-images: ## Pull and load OTel Collector + Jaeger images into Kind for local-dev testing
	@echo "=== Loading OTel observability images into Kind ==="
	@docker pull $(OTEL_COLLECTOR_IMG)
	@docker pull $(JAEGER_IMG)
	@kind load docker-image $(OTEL_COLLECTOR_IMG) --name $(LOCAL_DEV_CLUSTER)
	@kind load docker-image $(JAEGER_IMG) --name $(LOCAL_DEV_CLUSTER)
	@echo "Images loaded. Deploy the stack with:"
	@echo "  kubectl apply -f deploy/local-dev/otel-observability.yaml"
.PHONY: load-otel-images

##@ Agent

agent-base-build: ## Build universal base image
	$(MAKE) -C agents base-build

agent-base-push: ## Push universal base image
	$(MAKE) -C agents base-push

agent-base-buildx: ## Multi-arch build and push base image
	$(MAKE) -C agents base-buildx

agent-build: ## Build agent image (requires base image)
	$(MAKE) -C agents build

agent-push: ## Push agent image
	$(MAKE) -C agents push

agent-buildx: ## Multi-arch build and push agent image
	$(MAKE) -C agents buildx

agent-build-all: ## Build base and all agent images
	$(MAKE) -C agents build-all

agent-push-all: ## Push base and all agent images
	$(MAKE) -C agents push-all

agent-buildx-all: ## Multi-arch build and push all images
	$(MAKE) -C agents buildx-all

##@ Website

website-install: ## Install website dependencies
	cd website && pnpm install
.PHONY: website-install

website-dev: ## Start website dev server
	cd website && pnpm start
.PHONY: website-dev

website-build: ## Build website for production
	cd website && pnpm build
.PHONY: website-build

stress-selfcheck: ## Run offline self-check for stress and UI suites
	bash tests/stress/test-harness.sh
	bash tests/stress/lint-cases.sh
	bash tests/stress/run.sh --dry-run --per-case-timeout 5 >/dev/null
	node tests/ui/build-mcp.js --check
	@for f in tests/ui/.generated/*.js; do node --check "$$f" || exit 1; done
.PHONY: stress-selfcheck

##@ System Test Suite (tests/system)

# Journey suite for the second-generation test design (KA-106).
# Python 3 standard library only; no pytest, no product builds.
# system-test runs the journeys against a real cluster (kubectl + KUBEADP_API_BASE/TOKEN)
# or offline with --fake. system-selfproof is the negative-control gate: every case
# must FAIL against the fault-injecting stub, so a case that passes there is a
# non-detecting case and the run fails.
system-test: ## Run the system journey suite (real cluster; add --fake for offline)
	python3 tests/system/runner/run.py $(SYSTEM_TEST_ARGS)
.PHONY: system-test

system-selfproof: ## Negative control: every case must fail against the fault-injecting stub
	python3 tests/system/runner/run.py --self-proof
.PHONY: system-selfproof

system-lint: ## Lint journeys + matrix for rules 1 and 4
	python3 tests/system/runner/lint.py
.PHONY: system-lint

##@ Help

# Display this help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)
.PHONY: help
