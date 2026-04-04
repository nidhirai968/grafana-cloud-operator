# Image name and tag
IMG ?= ghcr.io/nidhirai968/grafana-cloud-operator:latest

# Go settings
GOBIN ?= $(shell go env GOPATH)/bin

.PHONY: all build test lint docker-build docker-push install uninstall deploy undeploy

##@ General

all: build

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

build: ## Build the operator binary
	go build -o bin/manager main.go

test: ## Run unit tests
	go test ./... -v

lint: ## Run golangci-lint
	golangci-lint run ./...

fmt: ## Run go fmt
	go fmt ./...

vet: ## Run go vet
	go vet ./...

##@ Docker

docker-build: ## Build the Docker image
	docker build -t $(IMG) .

docker-push: ## Push the Docker image
	docker push $(IMG)

##@ Kubernetes

install: ## Install CRDs into the cluster
	kubectl apply -f config/crd/bases/

uninstall: ## Remove CRDs from the cluster
	kubectl delete -f config/crd/bases/

deploy: ## Deploy the operator to the cluster
	kubectl apply -f config/rbac/
	kubectl apply -f config/manager/

undeploy: ## Remove the operator from the cluster
	kubectl delete -f config/manager/ --ignore-not-found
	kubectl delete -f config/rbac/ --ignore-not-found

##@ Local development

dry-run: ## Run a local dry-run test (set FILE=path/to/resource.yaml)
	TEST_LOCAL_ALERT_FILE=$(FILE) go run .

generate-alert: ## Interactively generate an alert YAML
	go run . --generate-alert

generate-slo: ## Interactively generate an SLO YAML
	go run . --generate-slo
