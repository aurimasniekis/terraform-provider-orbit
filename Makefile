SHELL := /bin/bash
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO ?= go
TFPLUGINDOCS := $(GO) run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0
GOLANGCI := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
ORBIT_APP_DIR ?= ../orbit

.PHONY: build test testacc docs docs-check lint fmt sync-spec check

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/terraform-provider-orbit .

test:
	$(GO) test -count=1 ./...

# Acceptance tests build orbit from $(ORBIT_APP_DIR) (or use $$ORBIT_APP_BIN)
# and run it offline on a loopback port with a temporary data directory.
testacc:
	TF_ACC=1 ORBIT_APP_DIR=$(abspath $(ORBIT_APP_DIR)) $(GO) test -count=1 -timeout 30m ./...

# Copy the API spec from the application checkout.
sync-spec:
	cp $(ORBIT_APP_DIR)/api/openapi.yaml api/openapi.yaml

docs:
	$(TFPLUGINDOCS) generate --provider-name orbit

docs-check: docs
	git diff --exit-code docs/

lint:
	$(GO) vet ./...
	$(GOLANGCI) run ./...

fmt:
	gofmt -w .
	terraform fmt -recursive examples

check: lint test docs-check
