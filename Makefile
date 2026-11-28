# Image URL to use all building/deploying image targets
IMG ?= flagsmith-operator:latest
# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by setup-envtest.
ENVTEST_K8S_VERSION = 1.30.0

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# Container engine
CONTAINER_TOOL ?= docker

.PHONY: all
all: test build

##@ General

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role paths="./internal/controller/..." output:rbac:artifacts:config=config/rbac
	$(CONTROLLER_GEN) crd:allowDangerousTypes=true paths="./api/v1alpha1/..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/v1alpha1/..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: lint
lint: fmt vet ## Run static analysis checks.
	go vet ./...

.PHONY: test
test: fmt vet app-test ## Run unit, controller, and app tests.
	go test -v ./... -coverprofile cover.out

##@ Demo App

.PHONY: app-run
app-run: ## Run landing demo app locally on port 8080.
	python apps/landing/app.py

.PHONY: app-test
app-test: ## Run unit tests for landing demo app.
	python -m pytest apps/landing/tests/test_app.py

##@ Build

.PHONY: build
build: fmt vet ## Build manager binary.
	go build -o bin/manager cmd/main.go

.PHONY: run
run: manifests fmt vet ## Run a controller from your host.
	go run ./cmd/main.go

.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

.PHONY: build-installer
build-installer: manifests ## Generate a consolidated YAML with CRDs and deployment.
	@python -c "import os; os.makedirs('dist', exist_ok=True)"
	kubectl kustomize config/default > dist/install.yaml

##@ Deployment

.PHONY: install
install: manifests ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	kubectl apply -k config/crd

.PHONY: uninstall
uninstall: manifests ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config.
	kubectl delete -f config/crd/bases/

.PHONY: deploy
deploy: manifests ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	kubectl apply -k config/default

.PHONY: undeploy
undeploy: ## Undeploy controller from the K8s cluster specified in ~/.kube/config.
	kubectl delete -k config/default

##@ Local Environment

.PHONY: flagsmith-up
flagsmith-up: ## Start local Flagsmith and Postgres via Docker Compose and bootstrap credentials.
	docker compose -f flagsmith/docker-compose.yml up -d
	python hack/bootstrap_flagsmith.py

.PHONY: flagsmith-down
flagsmith-down: ## Stop local Flagsmith and Postgres.
	docker compose -f flagsmith/docker-compose.yml down

.PHONY: kind-up
kind-up: ## Create local Kind cluster.
	kind create cluster --name flagsmith-cluster || true

.PHONY: kind-down
kind-down: ## Delete local Kind cluster.
	kind delete cluster --name flagsmith-cluster || true

##@ Testing & Verification

.PHONY: test-e2e
test-e2e: ## Run unattended full-lifecycle end-to-end test against real Flagsmith.
	python hack/e2e.py

##@ Demo Orchestration

.PHONY: traffic
traffic: ## Run simulated traffic generator against the landing app.
	python hack/traffic/traffic.py --app-url http://localhost:8080 --users 3000 --seed 42

.PHONY: demo
demo: ## Run the full end-to-end demo orchestration.
	python hack/demo.py up

.PHONY: demo-approve-wrong
demo-approve-wrong: ## Annotate demo experiment with wrong variant to demonstrate safety block.
	python hack/demo.py approve-wrong

.PHONY: demo-approve
demo-approve: ## Annotate demo experiment with winning variant to promote rollout.
	python hack/demo.py approve

.PHONY: demo-drift
demo-drift: ## Inject remote drift into demo feature flag to demonstrate auto-correction.
	python hack/demo.py drift

.PHONY: demo-reset
demo-reset: ## Tear down demo resources and processes cleanly.
	python hack/demo.py reset

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
CONTROLLER_GEN ?= controller-gen

.PHONY: controller-gen
controller-gen: ## Ensure controller-gen is installed.
	@which controller-gen > /dev/null 2>&1 || go install sigs.k8s.io/controller-tools/cmd/controller-gen@latest
