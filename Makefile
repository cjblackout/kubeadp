# Copyright Contributors to the kubeadp project
SHELL := /bin/bash

all: build
.PHONY: all

# Version information
VERSION ?= v0.2.0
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

# Build kubeadp CLI binary
build-cli:
	go build -ldflags '$(GO_LD_FLAGS)' -o bin/kubeoc ./cmd/kubeoc
.PHONY: build-cli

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

# Run webhook server locally
run-webhook:
	go run ./cmd/kubeadp webhook
.PHONY: run-webhook

# Format code
fmt:
	go fmt ./...
.PHONY: fmt

# Lint code (auto-detects and installs compatible golangci-lint version)
lint:
	@LOCALBIN=$(LOCALBIN) ./ci/lint/run-lint.sh
.PHONY: lint

##@ E2E Testing

# Kind cluster name for e2e testing
E2E_CLUSTER_NAME ?= kubeadp-e2e
E2E_IMG_TAG ?= dev

# Create kind cluster for e2e testing
# Uses e2e/kind-config.yaml to expose NodePort 30082 for webhook server
e2e-kind-create: ## Create kind cluster for e2e testing
	@if kind get clusters | grep -q "^$(E2E_CLUSTER_NAME)$$"; then \
		echo "Kind cluster '$(E2E_CLUSTER_NAME)' already exists"; \
	else \
		kind create cluster --name $(E2E_CLUSTER_NAME) --config e2e/kind-config.yaml; \
	fi
.PHONY: e2e-kind-create

# Delete kind cluster
e2e-kind-delete: ## Delete kind cluster
	kind delete cluster --name $(E2E_CLUSTER_NAME)
.PHONY: e2e-kind-delete

# Build docker image for e2e testing
e2e-docker-build: ## Build docker image for e2e testing
	docker build --network=host --build-arg GIT_COMMIT=$(GIT_COMMIT) --build-arg BUILD_TIME=$(BUILD_DATE) -t $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):$(E2E_IMG_TAG) .
.PHONY: e2e-docker-build

# Load docker image into kind cluster
# System image (git-init, context-init) is overridden via KubeadpConfig in e2e-deploy,
# so we only need to load the :dev tag — no :latest workaround needed.
e2e-kind-load: ## Load docker image into kind cluster
	kind load docker-image $(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):$(E2E_IMG_TAG) --name $(E2E_CLUSTER_NAME)
.PHONY: e2e-kind-load

# Verify image in kind cluster
e2e-verify-image: ## Verify image is loaded in kind cluster
	@echo "Verifying image in kind cluster..."
	@docker exec -i $(E2E_CLUSTER_NAME)-control-plane crictl images | grep $(IMG_NAME) || \
		(echo "Error: Image not found in kind cluster" && exit 1)
	@echo "Image verified successfully"
.PHONY: e2e-verify-image

# Deploy controller to kind cluster using Helm (CRDs are in crds/ directory)
# Using uninstall + install instead of upgrade to ensure CRDs are properly installed
# Webhook is exposed as NodePort for E2E testing
e2e-deploy: ## Deploy controller and CRDs to kind cluster using Helm
	@helm uninstall kubeadp --namespace kubeadp-system 2>/dev/null || true
	helm install kubeadp charts/kubeadp \
		--namespace kubeadp-system \
		--create-namespace \
		--set controller.image.repository=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME) \
		--set controller.image.tag=$(E2E_IMG_TAG) \
		--set controller.image.pullPolicy=Never \
		--set server.image.repository=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME) \
		--set server.image.tag=$(E2E_IMG_TAG) \
		--set server.image.pullPolicy=Never \
		--set kubeadpConfig.systemImage.image=$(IMG_REGISTRY)/$(IMG_ORG)/$(IMG_NAME):$(E2E_IMG_TAG) \
		--set kubeadpConfig.systemImage.imagePullPolicy=Never \
		--set webhook.enabled=true \
		--set webhook.service.type=NodePort \
		--set webhook.service.nodePort=30082 \
		--wait
.PHONY: e2e-deploy

# Undeploy controller from kind cluster (CRDs will be removed by Helm)
e2e-undeploy: ## Undeploy controller and CRDs from kind cluster
	helm uninstall kubeadp --namespace kubeadp-system || true
	kubectl delete namespace kubeadp-system --ignore-not-found=true
.PHONY: e2e-undeploy

# Setup e2e environment (create cluster, build images, load images, and deploy)
e2e-setup: e2e-kind-create e2e-docker-build e2e-agent-build e2e-kind-load e2e-agent-load e2e-verify-image e2e-deploy ## Setup complete e2e environment
	@echo "E2E environment setup complete"
.PHONY: e2e-setup

# Teardown e2e environment (undeploy controller and delete cluster)
e2e-teardown: e2e-undeploy e2e-kind-delete ## Teardown e2e environment
	@echo "E2E environment teardown complete"
.PHONY: e2e-teardown

# Rebuild and reload controller image (for iterative development)
e2e-reload: e2e-docker-build e2e-kind-load e2e-verify-image ## Rebuild and reload controller image
	@echo "Restarting controller pods..."
	@kubectl rollout restart deployment -n kubeadp-system || true
	@echo "Controller image reloaded successfully"
.PHONY: e2e-reload

# Build agent images for e2e testing
# Uses E2E_IMG_TAG (default: dev) to avoid :latest which triggers PullAlways in Kind
# echo is the executor used by most e2e job tests; the kubeadp-agent image
# (built from the repo root, see docker/kubeadp-agent) provides kubeadp-agent +
# opencode to the kubeadp-init container that provisions /tools.
e2e-agent-build: ## Build agent images for e2e testing (echo + kubeadp-agent)
	docker build --network=host -t ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) agents/echo/
	docker build -f docker/kubeadp-agent/Dockerfile -t ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) .
.PHONY: e2e-agent-build

# Load agent images into kind cluster
e2e-agent-load: ## Load agent images into kind cluster (echo + kubeadp-agent)
	kind load docker-image ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) --name $(E2E_CLUSTER_NAME)
	kind load docker-image ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) --name $(E2E_CLUSTER_NAME)
.PHONY: e2e-agent-load


# Run e2e tests
e2e-test: ## Run e2e tests
	@echo "Running e2e tests..."
	E2E_TEST_NAMESPACE=kubeadp-e2e-test \
	E2E_ECHO_IMAGE=ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) \
	E2E_KUBEADP_IMAGE=ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) \
	go test -v ./e2e/... -timeout 30m -ginkgo.v -ginkgo.flake-attempts=2
.PHONY: e2e-test

# Run specific e2e test by focus string
e2e-test-focus: ## Run specific e2e test (usage: make e2e-test-focus FOCUS="Job")
	@echo "Running focused e2e tests..."
	E2E_TEST_NAMESPACE=kubeadp-e2e-test \
	E2E_ECHO_IMAGE=ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) \
	E2E_KUBEADP_IMAGE=ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) \
	go test -v ./e2e/... -timeout 30m -ginkgo.v -ginkgo.focus="$(FOCUS)" -ginkgo.flake-attempts=2
.PHONY: e2e-test-focus

# Run e2e tests by label (recommended)
# Available labels: job, agent, server, opencode
# Examples:
#   make e2e-test-label LABEL="server"
#   make e2e-test-label LABEL="server || agent"
#   make e2e-test-label LABEL="!opencode"
e2e-test-label: ## Run e2e tests by label (usage: make e2e-test-label LABEL="server")
	@echo "Running e2e tests with label: $(LABEL)..."
	E2E_TEST_NAMESPACE=kubeadp-e2e-test \
	E2E_ECHO_IMAGE=ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) \
	E2E_KUBEADP_IMAGE=ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) \
	go test -v ./e2e/... -timeout 30m -ginkgo.v -ginkgo.label-filter="$(LABEL)" -ginkgo.flake-attempts=2
.PHONY: e2e-test-label

# Run OpenCode e2e tests only (uses free models, no API key needed)
e2e-test-opencode: ## Run OpenCode integration tests with free models
	@echo "Running OpenCode e2e tests (free model: opencode/big-pickle)..."
	E2E_TEST_NAMESPACE=kubeadp-e2e-test \
	E2E_ECHO_IMAGE=ghcr.io/cjblackout/kubeadp-echo:$(E2E_IMG_TAG) \
	E2E_KUBEADP_IMAGE=ghcr.io/cjblackout/kubeadp-agent:$(E2E_IMG_TAG) \
	go test -v ./e2e/... -timeout 30m -ginkgo.v -ginkgo.label-filter="opencode" -ginkgo.flake-attempts=2
.PHONY: e2e-test-opencode

# Full e2e test workflow (setup, test, teardown)
e2e: e2e-setup e2e-test ## Run full e2e test workflow
	@echo "E2E tests complete"
.PHONY: e2e

##@ Local Development

# Kind cluster name for local development
LOCAL_DEV_CLUSTER ?= kubeadp
LOCAL_DEV_IMG_TAG ?= dev
LOCAL_DEV_AGENTS := devbox echo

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

system-matrix: ## Regenerate tests/system/matrix.yaml from the product and check for holes
	python3 tests/system/matrix_gen.py
.PHONY: system-matrix

system-lint: ## Lint journeys + matrix for rules 1 and 4
	python3 tests/system/runner/lint.py
.PHONY: system-lint

##@ Help

# Display this help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)
.PHONY: help
