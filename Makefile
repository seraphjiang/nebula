# Nebula build targets. `make help` lists them.
SHELL := /bin/bash
VERSION ?= $(shell cat VERSION 2>/dev/null || echo 0.0.0-dev)$(shell git describe --tags --always --dirty 2>/dev/null | sed -n "s/^v[0-9.]*\(-.*\)/\1/p")
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
DIST ?= dist
# Reproducible: static, no cgo, -trimpath, no VCS stamping, empty build id, fixed ldflags.
GOBUILD = CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$(VERSION)"

.PHONY: help build dist checksums smoke test docker compose-init
help:
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/\t/'

build: ## build ./bin/nebula for this machine
	$(GOBUILD) -o bin/nebula ./cmd/nebula

dist: ## cross-build dist/nebula-OS-ARCH plus SHA256SUMS
	mkdir -p $(DIST)
	@set -e; for p in $(PLATFORMS); do os=$${p%/*}; arch=$${p#*/}; echo "build $$os/$$arch"; \
	  GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(DIST)/nebula-$$os-$$arch ./cmd/nebula; done
	$(MAKE) checksums

# Lists exactly the PLATFORMS, so stale files in dist/ never leak into SHA256SUMS.
checksums:
	cd $(DIST) && sha256sum $(foreach p,$(PLATFORMS),nebula-$(subst /,-,$(p))) > SHA256SUMS && sha256sum -c SHA256SUMS

smoke: build ## start the built binary, hit /healthz, SIGTERM, require a clean exit
	NEBULA_BIN=$(CURDIR)/bin/nebula go test -count=1 -run TestBinarySmoke ./cmd/nebula

test: ## everything CI runs
	npm test

docker: ## build the image
	docker build --build-arg VERSION=$(VERSION) -t nebula:local .

compose-init: ## create ./data, ./secrets/tokens.json (0600, random token) and .env for docker compose
	@set -e; umask 077; mkdir -p data secrets; \
	if [ ! -f secrets/tokens.json ]; then \
	  tok=$$(head -c 32 /dev/urandom | base64 | tr -d '=+/\n'); \
	  printf '{"%s":{"tenant":"local","user":"local-admin","roles":["admin"],"scopes":["admin"]}}\n' "$$tok" > secrets/tokens.json; \
	  echo "wrote secrets/tokens.json (the token is never printed)"; fi; \
	printf 'NEBULA_UID=%s\nNEBULA_GID=%s\n' "$$(id -u)" "$$(id -g)" > .env
