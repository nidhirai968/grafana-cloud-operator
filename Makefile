# Image name and tag
IMG ?= ghcr.io/nidhirai968/grafana-cloud-operator:v1.1.0
PLATFORMS ?= linux/amd64,linux/arm64

CONTROLLER_GEN ?= go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@latest
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
SETUP_ENVTEST ?= go run sigs.k8s.io/controller-runtime/tools/setup-envtest@latest
ENVTEST_K8S_VERSION ?= 1.30.x
LOCALBIN ?= $(CURDIR)/bin

.PHONY: all help build test test-integration lint fmt vet vuln check generate manifests \
	docker-build docker-buildx install uninstall deploy undeploy dry-run generate-alert generate-slo

##@ General

all: build

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

build: ## Build the operator binary
	go build -o bin/manager .

test: ## Run unit tests
	go test ./... -count=1

test-integration: ## Run the operator against a real Kubernetes API server (downloads envtest binaries)
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) -p path --bin-dir $(LOCALBIN)/envtest)" \
		go test -tags envtest ./controller/ -run TestOperatorEndToEnd -count=1

lint: ## Run golangci-lint
	$(GOLANGCI_LINT) run ./...

fmt: ## Run go fmt
	go fmt ./...

vet: ## Run go vet
	go vet ./...

vuln: ## Check dependencies for known vulnerabilities
	$(GOVULNCHECK) ./...

check: vet test vuln ## Run vet, tests and the vulnerability check

generate: ## Regenerate deepcopy code after changing api/ types
	$(CONTROLLER_GEN) object paths=./api/...

manifests: ## Regenerate CRD manifests after changing api/ types
	$(CONTROLLER_GEN) crd:allowDangerousTypes=true paths=./api/... output:crd:dir=config/crd/bases

##@ Docker

docker-build: ## Build the image for this machine's architecture
	docker build -t $(IMG) .

docker-buildx: ## Build and push a multi-architecture image
	docker buildx build --platform $(PLATFORMS) -t $(IMG) --push .

##@ Kubernetes

install: ## Install CRDs into the cluster
	kubectl apply -f config/crd/bases/

uninstall: ## Remove CRDs from the cluster (deletes every Grafana CR; run while the operator is still deployed so it can clean up Grafana)
	kubectl delete -f config/crd/bases/

deploy: ## Deploy the operator (create the secret first, see README)
	kubectl apply -f config/manager/namespace.yaml
	kubectl apply -f config/rbac/
	kubectl apply -f config/manager/deployment.yaml

undeploy: ## Remove the operator from the cluster (keeps the namespace and secret)
	kubectl delete -f config/manager/deployment.yaml --ignore-not-found
	kubectl delete -f config/rbac/ --ignore-not-found

##@ Local development

dry-run: ## Print the Grafana payloads for FILE without contacting Grafana
	go run . --dry-run-file $(FILE)

generate-alert: ## Interactively generate an alert YAML
	go run . --generate-alert

generate-slo: ## Interactively generate an SLO YAML
	go run . --generate-slo
