# VERSION defines the project version for the bundle.
# Update this value when you upgrade the version of your project.
# To re-generate a bundle for another specific version without changing the standard setup, you can:
# - use the VERSION as arg of the bundle target (e.g make bundle VERSION=0.0.2)
# - use environment variables to overwrite this value (e.g export VERSION=0.0.2)
VERSION ?= ""

# ARGO_CD_TARGET_VERSION is the target version that argocd-operator will install.
# Update this when you upgrade the Argo CD dependencies of the project.
# After updating, call 'make update-dependencies' or `make update-dependencies-argocd`.
# Notes:
# - String should NOT begin with 'v' prefix, e.g. 'v3.1.1'
ARGO_CD_TARGET_VERSION ?= 3.6.2

# GITOPS_PROMOTER_VERSION is the target version that argocd-operator will install.
# Update this when you want to upgrade the dependency in the project.
# When updated, run `make update-dependencies` or `make update-dependencies-gitops-promoter` to
# install everything.
GITOPS_PROMOTER_VERSION ?= 0.49.0

# Try to detect Docker or Podman
CONTAINER_RUNTIME := $(shell command -v docker 2> /dev/null || command -v podman 2> /dev/null)

# If neither Docker nor Podman is found, print an error message and exit
ifeq ($(CONTAINER_RUNTIME),)
$(warning "No container runtime (Docker or Podman) found in PATH. Please install one of them.")
endif
# CHANNELS define the bundle channels used in the bundle.
# Add a new line here if you would like to change its default config. (E.g CHANNELS = "preview,fast,stable")
# To re-generate a bundle for other specific channels without changing the standard setup, you can:
# - use the CHANNELS as arg of the bundle target (e.g make bundle CHANNELS=preview,fast,stable)
# - use environment variables to overwrite this value (e.g export CHANNELS="preview,fast,stable")
CHANNELS = "latest,gitops-1.8"
ifneq ($(origin CHANNELS), undefined)
BUNDLE_CHANNELS := --channels=$(CHANNELS)
endif

# DEFAULT_CHANNEL defines the default channel used in the bundle.
# Add a new line here if you would like to change its default config. (E.g DEFAULT_CHANNEL = "stable")
# To re-generate a bundle for any other default channel without changing the default setup, you can:
# - use the DEFAULT_CHANNEL as arg of the bundle target (e.g make bundle DEFAULT_CHANNEL=stable)
# - use environment variables to overwrite this value (e.g export DEFAULT_CHANNEL="stable")
DEFAULT_CHANNEL = "latest"
ifneq ($(origin DEFAULT_CHANNEL), undefined)
BUNDLE_DEFAULT_CHANNEL := --default-channel=$(DEFAULT_CHANNEL)
endif
BUNDLE_METADATA_OPTS ?= $(BUNDLE_CHANNELS) $(BUNDLE_DEFAULT_CHANNEL)

# IMAGE defines the base image to be used for operator, bundle and catalog.
IMAGE ?= quay.io/redhat-developer/gitops-operator

# IMAGE_TAG_BASE defines the docker.io namespace and part of the image name for remote images.
# This variable is used to construct full image tags for bundle and catalog images.
#
# For example, running 'make bundle-build bundle-push catalog-build catalog-push' will build and push both
# openshift.io/gitops-operator-bundle:$VERSION and openshift.io/gitops-operator-catalog:$VERSION.
IMAGE_TAG_BASE ?= $(IMAGE)

# BUNDLE_IMG defines the image:tag used for the bundle.
# You can use it as an arg. (E.g make bundle-build BUNDLE_IMG=<some-registry>/<project-name-bundle>:<tag>)
BUNDLE_IMG ?= $(IMAGE_TAG_BASE)-bundle:$(VERSION)

# BUNDLE_GEN_FLAGS are the flags passed to the operator-sdk generate bundle command
BUNDLE_GEN_FLAGS ?= -q --overwrite --version $(VERSION) $(BUNDLE_METADATA_OPTS)

# USE_IMAGE_DIGESTS defines if images are resolved via tags or digests
# You can enable this value if you would like to use SHA Based Digests
# To enable set flag to true
USE_IMAGE_DIGESTS ?= false
ifeq ($(USE_IMAGE_DIGESTS), true)
    BUNDLE_GEN_FLAGS += --use-image-digests
endif

# Image URL to use all building/pushing image targets
IMG ?= $(IMAGE):$(VERSION)

# Keep the development default aligned with version/version.go when VERSION is unset.
OPERATOR_VERSION = $(or $(strip $(subst ",,$(VERSION))),0.0.1)
# Set VERSION or override the full AI controller image.
GITOPS_AI_CONTROLLER_IMG ?= quay.io/redhat-developer/gitops-ai-controller:v$(OPERATOR_VERSION)

# Set the Operator SDK version to use.
# This is useful for CI or a project to utilize a specific version of the operator-sdk toolkit.
OPERATOR_SDK_VERSION ?= v1.35.0
# Set the path to Operator SDK - OPERATOR_SDK_VERSION will be ignored.
OPERATOR_SDK ?= bin/operator-sdk

# K8s version to use for reference documentation.
KUBERNETES_API_VERSION ?= 1.35

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

# GINKGO_VERSION is the version of ginkgo to use.
# Pick ginkgo version from go.mod file.
# Update this command when ginkgo version is updated in go.mod file. 
# example: go list -m -f '{{.Version}}' github.com/onsi/ginkgo/v3
GINKGO_VERSION := $(shell go list -m -f '{{.Version}}' github.com/onsi/ginkgo/v2)

# XKS_LABEL_FILTER is the label filter for XKS tests.
XKS_LABEL_FILTER ?= "!openshift"

# OCP_LABEL_FILTER is the label filter for OCP tests.
OCP_LABEL_FILTER ?= "!xks"

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk commands is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role webhook crd paths="./..." output:crd:artifacts:config=config/crd/bases
	rm -f config/crd/bases/argoproj.io_argocdexports.yaml # TODO: Remove once removed from the argocd-operator subdirectory, when controller-gen stops producing it

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	cd argocd-operator && go fmt ./...
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	cd argocd-operator && go vet ./...
	go vet ./...

.PHONY: update-dependencies
update-dependencies: ## Update Go dependencies and regenerate CRDs, manifests and bundle.
	hack/update-dependencies-script/run.sh

.PHONY: update-dependencies-argocd
update-dependencies-argocd: ## Update only the Argo CD dependency.
	hack/update-dependencies-script/argocd/run.sh

.PHONY: update-dependencies-gitops-promoter
update-dependencies-gitops-promoter: ## Update only the GitOps Promoter dependency.
	hack/update-dependencies-script/gitops-promoter/run.sh

get-image-updater-crd: ## Download Image Updater CRD.
	@echo "downloading image updater crd"
	@curl -sSLo config/crd/bases/argocd-image-updater.argoproj.io_imageupdaters.yaml https://raw.githubusercontent.com/argoproj-labs/argocd-image-updater/master/config/crd/bases/argocd-image-updater.argoproj.io_imageupdaters.yaml

.PHONY: test
test: manifests generate fmt vet ## Run unit tests.
	cd argocd-operator && REDIS_CONFIG_PATH="$(shell pwd)/build/redis" go test $$(go list ./... | grep -E -v '/tests/ginkgo') -coverprofile cover.out

	REDIS_CONFIG_PATH="build/redis" go test $$(go list ./... | grep -v test) -coverprofile cover.out

.PHONY: e2e-tests-ginkgo
e2e-tests-ginkgo: e2e-tests-sequential-ginkgo e2e-tests-parallel-ginkgo  ## Runs Ginkgo e2e sequential and parallel tests

.PHONY: e2e-tests-sequential-ginkgo
e2e-tests-sequential-ginkgo: ginkgo ## Runs Ginkgo e2e sequential tests
	@echo "Running GitOps Operator sequential Ginkgo E2E tests..."
	$(GINKGO_CLI) -vv --trace --label-filter=$(OCP_LABEL_FILTER) --no-color --timeout 360m --flake-attempts 2 -r ./test/openshift/e2e/ginkgo/sequential

.PHONY: e2e-tests-parallel-ginkgo ## Runs Ginkgo e2e parallel tests, (Defaults to 5 runs at a time)
e2e-tests-parallel-ginkgo: ginkgo
	@echo "Running GitOps Operator parallel Ginkgo E2E tests..."
	$(GINKGO_CLI) -p -vv -procs=5 --trace --label-filter=$(OCP_LABEL_FILTER) --no-color --timeout 120m --flake-attempts 2 -r ./test/openshift/e2e/ginkgo/parallel

.PHONY: e2e-tests-upgrade-ginkgo
e2e-tests-upgrade-ginkgo: ginkgo ## Runs the Ginkgo upgrade test. Needs PREVIOUS_CHANNEL and NEW_CHANNEL, and a cluster without the operator: see test/openshift/e2e/ginkgo/upgrade/README.md
	@echo "Running GitOps Operator upgrade Ginkgo E2E test..."
	$(GINKGO_CLI) -vv --trace --no-color --timeout 90m ./test/openshift/e2e/ginkgo/upgrade

.PHONY: e2e-tests-sequential
e2e-tests-sequential:
	CI=prow make e2e-tests-sequential-ginkgo ## Runs Ginkgo e2e sequential tests

.PHONY: e2e-tests-parallel ## Runs Ginkgo e2e parallel tests, (Defaults to 5 runs at a time)
e2e-tests-parallel:
	CI=prow make e2e-tests-parallel-ginkgo

.PHONY: e2e-xks-tests-sequential-ginkgo
e2e-xks-tests-sequential-ginkgo: ginkgo ## Runs Ginkgo e2e sequential tests
	@echo "Running GitOps Operator sequential Ginkgo E2E tests..."
	$(GINKGO_CLI) -vv --trace --label-filter=$(XKS_LABEL_FILTER) --no-color  --timeout 360m --flake-attempts 2 -r ./test/openshift/e2e/ginkgo/sequential

.PHONY: e2e-xks-tests-parallel-ginkgo ## Runs Ginkgo e2e parallel tests, (Defaults to 5 runs at a time)
e2e-xks-tests-parallel-ginkgo: ginkgo
	@echo "Running GitOps Operator parallel Ginkgo E2E tests..."
	$(GINKGO_CLI) -p -vv -procs=5 --trace --label-filter=$(XKS_LABEL_FILTER) --no-color --timeout 300m --flake-attempts 2 -r ./test/openshift/e2e/ginkgo/parallel

##@ Build

.PHONY: build
build: generate fmt vet ## Build manager binary.
	go build -o bin/manager ./cmd/main.go

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	ARGOCD_OPERATOR_NAMESPACE=openshift-gitops-operator CLUSTER_SCOPED_ARGO_ROLLOUTS_NAMESPACES=argo-rollouts,test-rom-ns-1,rom-ns-1,openshift-gitops  ARGOCD_CLUSTER_CONFIG_NAMESPACES="openshift-gitops, argocd-e2e-cluster-config, argocd-test-impersonation-1-046, argocd-agent-principal-1-051, argocd-agent-agent-1-052, argocd-spiffe-1-136, appset-argocd, appset-old-ns, appset-new-ns, ns-hosting-principal, ns-hosting-managed-agent, ns-hosting-autonomous-agent, appset-argocd-clusterrole, gitops-promoter-1-134"  REDIS_CONFIG_PATH="build/redis"   go run ./cmd/main.go

.PHONY: docker-build
docker-build: test ## Build container image with the manager.
	$(CONTAINER_RUNTIME) build --build-arg VERSION="$(OPERATOR_VERSION)" -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push container image with the manager.
	$(CONTAINER_RUNTIME) push ${IMG}

.PHONY: docker-build-gitops-ai-controller
docker-build-gitops-ai-controller: ## Build the gitops-ai-controller container image.
	$(CONTAINER_RUNTIME) build $(if $(PLATFORM),--platform $(PLATFORM)) -f Dockerfile.gitops-ai-controller \
		--build-arg COMMIT=$(shell git rev-parse --short HEAD) \
		-t $(GITOPS_AI_CONTROLLER_IMG) .

.PHONY: docker-push-gitops-ai-controller
docker-push-gitops-ai-controller: ## Push the gitops-ai-controller container image.
	$(CONTAINER_RUNTIME) push $(GITOPS_AI_CONTROLLER_IMG)

##@ Build Dependencies

# Do not use OPERATOR_SDK variable not to overwrite the user provided path
bin/operator-sdk:
	mkdir -p bin
	curl -sSLo bin/operator-sdk \
		https://github.com/operator-framework/operator-sdk/releases/download/$(OPERATOR_SDK_VERSION)/operator-sdk_$(shell go env GOOS)_$(shell go env GOARCH)
	chmod +x bin/operator-sdk

# Install to bin/operator-sdk unless already there or explicit OPERATOR_SDK provided
.PHONY: operator-sdk
operator-sdk: $(OPERATOR_SDK)
	@$(OPERATOR_SDK) version

ifndef ignore-not-found
  ignore-not-found = false
endif

##@ Deployment

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	## TODO: Remove sed usage after all v1alpha1 references are updated to v1beta1 in codebase.
	## For local testing, conversion webhook defined in crd makes call to webhook for each v1alpha1 reference
	## causing failures as we don't set up the webhook for local testing.
	$(KUSTOMIZE) build config/crd | sed '/conversion:/,/- v1beta1/d' |kubectl apply --server-side=true -f -

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build config/crd | kubectl delete --ignore-not-found=true -f -

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && $(KUSTOMIZE) edit set image controller=${IMG}
	$(KUSTOMIZE) build config/default | kubectl apply --server-side=true -f -

.PHONY: undeploy
undeploy: ## Undeploy controller from the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build config/default | kubectl delete --ignore-not-found=true -f -

.PHONY: olm-deploy
olm-deploy: ## Build the operator bundle and deploy it to OpenShift through OLM
	./hack/scripts/olm-deploy.sh

CONTROLLER_GEN = $(shell pwd)/bin/controller-gen
.PHONY: controller-gen
controller-gen: ## Download controller-gen locally if necessary.
	$(call go-get-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen@v0.21.0)

KUSTOMIZE = $(shell pwd)/bin/kustomize
.PHONY: kustomize
kustomize: ## Download kustomize locally if necessary.
	$(call go-get-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v4@v4.5.2)

GINKGO_CLI = $(shell pwd)/bin/ginkgo
.PHONY: ginkgo
ginkgo: ## Download ginkgo locally if necessary.
	$(call go-get-tool,$(GINKGO_CLI),github.com/onsi/ginkgo/v2/ginkgo@$(GINKGO_VERSION))


# go-get-tool will 'go install' any package $2 and install it to $1.
PROJECT_DIR := $(shell dirname $(abspath $(lastword $(MAKEFILE_LIST))))
define go-get-tool
@[ -f $(1) ] || { \
set -e ;\
TMP_DIR=$$(mktemp -d) ;\
cd $$TMP_DIR ;\
go mod init tmp ;\
echo "Downloading $(2)" ;\
currentver=$$(go version | { read _ _ v _; echo $$v; } | sed  's/go//g') ;\
requiredver="1.19" ;\
if [ $$(printf '%s\n' $$requiredver $$currentver | sort -V | head -n1) = $$requiredver ]; then export GOFLAGS=""; GOBIN=$(PROJECT_DIR)/bin go install $(2);  else  GOBIN=$(PROJECT_DIR)/bin go get $(2); fi;\
rm -rf $$TMP_DIR ;\
}
endef

.PHONY: bundle
bundle: operator-sdk manifests kustomize ## Generate bundle manifests and metadata, then validate generated files.
	$(OPERATOR_SDK) generate kustomize manifests -q
	cd config/manager && $(KUSTOMIZE) edit set image controller=$(IMG)
	$(KUSTOMIZE) build config/manifests | $(OPERATOR_SDK) generate bundle $(BUNDLE_GEN_FLAGS)
	$(OPERATOR_SDK) bundle validate ./bundle

.PHONY: bundle-build
bundle-build: ## Build the bundle image.
	$(CONTAINER_RUNTIME) build -f bundle.Dockerfile -t $(BUNDLE_IMG) .

.PHONY: bundle-push
bundle-push: ## Push the bundle image.
	$(MAKE) docker-push IMG=$(BUNDLE_IMG)

.PHONY: opm
OPM = ./bin/opm
opm: ## Download opm locally if necessary.
ifeq (,$(wildcard $(OPM)))
ifeq (,$(shell which opm 2>/dev/null))
	@{ \
	set -e ;\
	mkdir -p $(dir $(OPM)) ;\
	OS=$(shell go env GOOS) && ARCH=$(shell go env GOARCH) && \
	curl -sSLo $(OPM) https://github.com/operator-framework/operator-registry/releases/download/v1.23.0/$${OS}-$${ARCH}-opm ;\
	chmod +x $(OPM) ;\
	}
else
OPM = $(shell which opm)
endif
endif


# A comma-separated list of bundle images (e.g. make catalog-build BUNDLE_IMGS=example.com/operator-bundle:v0.1.0,example.com/operator-bundle:v0.2.0).
# These images MUST exist in a registry and be pull-able.
BUNDLE_IMGS ?= $(BUNDLE_IMG)

# The image tag given to the resulting catalog image (e.g. make catalog-build CATALOG_IMG=example.com/operator-catalog:v0.2.0).
CATALOG_IMG ?= $(IMAGE_TAG_BASE)-catalog:v$(VERSION)

# Set CATALOG_BASE_IMG to an existing catalog image tag to add $BUNDLE_IMGS to that image.
ifneq ($(origin CATALOG_BASE_IMG), undefined)
FROM_INDEX_OPT := --from-index $(CATALOG_BASE_IMG)
endif

# Build a catalog image by adding bundle images to an empty catalog using the operator package manager tool, 'opm'.
# This recipe invokes 'opm' in 'semver' bundle add mode. For more information on add modes, see:
# https://github.com/operator-framework/community-operators/blob/7f1438c/docs/packaging-operator.md#updating-your-existing-operator
.PHONY: catalog-build
catalog-build: opm ## Build a catalog image.
	$(OPM) index add --container-tool $(shell basename $(CONTAINER_RUNTIME)) --mode semver --tag $(CATALOG_IMG) --bundles $(BUNDLE_IMGS) $(FROM_INDEX_OPT)

# Push the catalog image.
.PHONY: catalog-push
catalog-push: ## Push a catalog image.
	$(MAKE) docker-push IMG=$(CATALOG_IMG)


.PHONY: gosec
gosec: go_sec
	$(GO_SEC) --exclude-dir "hack/upgrade-rollouts-manager" --exclude-dir "argocd-operator/hack/"  ./...
	cd argocd-operator && $(GO_SEC) --exclude-dir "hack/" ./...

# Set LINT_AUTOFIX=false to report lint issues without applying fixes.
LINT_AUTOFIX ?= true

.PHONY: lint
lint: golangci_lint
	$(GOLANGCI_LINT) --version
	$(GOLANGCI_LINT) run --fix=$(LINT_AUTOFIX) --verbose --timeout 300s
	cd argocd-operator && $(GOLANGCI_LINT) run --fix=$(LINT_AUTOFIX) --verbose --timeout 300s


GO_SEC = $(shell pwd)/bin/gosec
go_sec: ## Download gosec locally if necessary.
	$(call go-get-tool,$(GO_SEC),github.com/securego/gosec/v2/cmd/gosec@latest)

GOLANGCI_LINT = $(shell pwd)/bin/golangci-lint
golangci_lint: ## Download golangci-lint locally if necessary.
	$(call go-get-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)


# go-get-tool will 'go install' any package $2 and install it to $1.
PROJECT_DIR := $(shell dirname $(abspath $(lastword $(MAKEFILE_LIST))))
define go-get-tool
@[ -f $(1) ] || { \
set -e ;\
TMP_DIR=$$(mktemp -d) ;\
cd $$TMP_DIR ;\
GOFLAGS="" go mod init tmp ;\
echo "Downloading $(2)" ;\
GOFLAGS="" GOBIN=$(PROJECT_DIR)/bin go install $(2) ;\
rm -rf $$TMP_DIR ;\
}
endef

.PHONY: apidocs-gen
apidocs-gen: ## Generate API documentation.
	$(call crd-ref-docs,./api/v1alpha1/,./docs/reference/api-v1alpha1.md)
	$(call crd-ref-docs,./api/v1beta1/,./docs/reference/api-v1beta1.md)

define crd-ref-docs
# The config have the k8s version injected so it does not have to be updated there
go run github.com/elastic/crd-ref-docs@v0.3.0 \
	--config=<(sed 's/__KUBERNETES_API_VERSION__/$(KUBERNETES_API_VERSION)/' ./docs/crd-ref-docs.config.yaml) \
	--source-path=argocd-operator/$(1) \
	--log-level=info \
	--renderer=markdown \
	--output-path=$(2)
endef

.PHONY: serve-docs
serve-docs: apidocs-gen ## Serve documentation locally using mkdocs in a container
	$(CONTAINER_RUNTIME) run --rm -it -p 8000:8000 -v $(PWD):/gitops-operator:Z -w /gitops-operator --name gitops-operator-mkdocs registry.access.redhat.com/ubi9/python-311:latest /bin/bash -c "pip install -r docs/requirements.txt && mkdocs serve -a 0.0.0.0:8000"
