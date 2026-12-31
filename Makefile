# Nebula build targets. `make help` lists them.
SHELL := /bin/bash
VERSION ?= $(shell cat VERSION 2>/dev/null || echo 0.0.0-dev)$(shell git describe --tags --always --dirty 2>/dev/null | sed -n "s/^v[0-9.]*\(-.*\)/\1/p")
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
DIST ?= dist
# Reproducible: static, no cgo, -trimpath, no VCS stamping, empty build id, fixed ldflags.
GOBUILD = CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$(VERSION)"

# DIST-1 (docs/RELEASING.md): three distributions, each built on every CI run and attached to every release.
#   core      nebula-core-OS-ARCH        the platform alone, no extension packages (what tests/vanilla runs)
#   allinone  nebula-allinone-OS-ARCH    the platform plus every shipped extension as a signed tree compiled in; put into the catalog at start, no network
#   center    nebula-extensions-V.tgz    the signed extension tree as a static registry, the offline bootstrap source and the first party catalog
# Signing: with NEBULA_RELEASE_SIGNING_KEY in the environment (a CI secret, never in the repo) the tree is signed with it and labelled release;
# without it a throwaway key is made for the build and the tree is labelled ci-ephemeral. RELEASE=1 refuses the throwaway key.
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 1)
export SOURCE_DATE_EPOCH
HOST_BIN := $(DIST)/.host/nebula
TREE := $(DIST)/tree
STAGE := cmd/nebula/allinone/tree
PACK := nebula-extensions-$(VERSION)
SHIP := $(shell node scripts/dist/extensions.mjs 2>/dev/null)
ifneq ($(NEBULA_RELEASE_SIGNING_KEY),)
SIGN_ARGS := --key-env NEBULA_RELEASE_SIGNING_KEY
else ifneq ($(RELEASE),)
$(error RELEASE=1 needs NEBULA_RELEASE_SIGNING_KEY in the environment (the repository secret): a release is never signed with a throwaway key)
else
SIGN_ARGS := --ephemeral
endif

.PHONY: help build dist dist-assets dist-host dist-core dist-tree dist-center dist-allinone dist-sbom checksums smoke smoke-dist test docker compose-init
help:
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/\t/'

build: ## build ./bin/nebula for this machine
	$(GOBUILD) -o bin/nebula ./cmd/nebula

dist: dist-core dist-allinone dist-center dist-sbom ## all three distributions, SBOMs and one SHA256SUMS in dist/
	$(MAKE) checksums

# A binary without the shell would show a placeholder page, and an extension without its bundle does not validate: stop before building them.
dist-assets:
	@test -f core/server/shellassets/dist/index.html || { echo "the shell is not built: run npm run build:shell first" >&2; exit 1; }
	@test -n "$(SHIP)" || { echo "no extension list (scripts/dist/extensions.json)" >&2; exit 1; }

dist-host: ## the host tool that packs and signs (dist/.host/nebula)
	mkdir -p $(DIST)/.host
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o $(HOST_BIN) ./cmd/nebula

dist-core: dist-assets ## nebula-core-OS-ARCH: the vanilla platform
	mkdir -p $(DIST)
	@set -e; for p in $(PLATFORMS); do os=$${p%/*}; arch=$${p#*/}; echo "build core $$os/$$arch"; \
	  GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(DIST)/nebula-core-$$os-$$arch ./cmd/nebula; done

dist-tree: dist-assets dist-host # the signed extension tree in dist/tree, verified
	$(HOST_BIN) ext tree build --out $(TREE) --replace --version "$(VERSION)" --serial $(SOURCE_DATE_EPOCH) $(SIGN_ARGS) \
	  --add README.txt=scripts/dist/README-extensions.txt --add verify.sh=scripts/dist/verify.sh --pub-out $(DIST)/nebula-extensions.pub $(SHIP)
	$(HOST_BIN) ext tree verify $(TREE) --index-key $(DIST)/nebula-extensions.pub

dist-center: dist-tree ## nebula-extensions-VERSION.tgz: the Extension Center pack
	tar --sort=name --mtime=@$(SOURCE_DATE_EPOCH) --owner=0 --group=0 --numeric-owner --transform 's,^tree,$(PACK),' -cf - -C $(DIST) tree | gzip -n -9 > $(DIST)/$(PACK).tgz

# The tree is copied next to the code that embeds it, built with the allinone tag, and emptied again whatever happens.
dist-allinone: dist-tree dist-core ## nebula-allinone-OS-ARCH: the platform with every shipped extension
	$(HOST_BIN) ext tree stage $(TREE) $(STAGE)
	@trap '$(CURDIR)/$(HOST_BIN) ext tree stage --clear $(CURDIR)/$(STAGE)' EXIT; set -e; \
	for p in $(PLATFORMS); do os=$${p%/*}; arch=$${p#*/}; echo "build allinone $$os/$$arch"; \
	  GOOS=$$os GOARCH=$$arch $(GOBUILD) -tags allinone -o $(DIST)/nebula-allinone-$$os-$$arch ./cmd/nebula; done

dist-sbom: ## one SPDX SBOM per distribution
	node scripts/dist/sbom.mjs --name nebula-core --version "$(VERSION)" --out $(DIST)/nebula-core.spdx.json $(foreach p,$(PLATFORMS),--bin $(DIST)/nebula-core-$(subst /,-,$(p)))
	node scripts/dist/sbom.mjs --name nebula-allinone --version "$(VERSION)" --out $(DIST)/nebula-allinone.spdx.json --tree $(TREE) $(foreach p,$(PLATFORMS),--bin $(DIST)/nebula-allinone-$(subst /,-,$(p)))
	node scripts/dist/sbom.mjs --name nebula-extensions --version "$(VERSION)" --out $(DIST)/nebula-extensions.spdx.json --tree $(TREE)

# Lists exactly the files of the three distributions, so stale files in dist/ never leak into SHA256SUMS.
checksums:
	cd $(DIST) && sha256sum $(foreach p,$(PLATFORMS),nebula-core-$(subst /,-,$(p)) nebula-allinone-$(subst /,-,$(p))) $(PACK).tgz nebula-extensions.pub nebula-core.spdx.json nebula-allinone.spdx.json nebula-extensions.spdx.json > SHA256SUMS && sha256sum -c SHA256SUMS

smoke: build ## start the built binary, hit /healthz, SIGTERM, require a clean exit
	NEBULA_BIN=$(CURDIR)/bin/nebula go test -count=1 -run TestBinarySmoke ./cmd/nebula

smoke-dist: ## after make dist: the core and all-in-one binaries of this machine start, stop clean, and list none or all extensions
	NEBULA_DIST_DIR=$(CURDIR)/$(DIST) NEBULA_DIST_PLATFORM=$$(go env GOOS)-$$(go env GOARCH) go test -count=1 -run 'TestDist' ./cmd/nebula

test: ## everything CI runs
	npm test

docker: ## build the image (core); see docs/RELEASING.md for the all-in-one target
	docker build --build-arg VERSION=$(VERSION) -t nebula:local .

compose-init: ## create ./data, ./secrets/tokens.json (0600, random token) and .env for docker compose
	@set -e; umask 077; mkdir -p data secrets; \
	if [ ! -f secrets/tokens.json ]; then \
	  tok=$$(head -c 32 /dev/urandom | base64 | tr -d '=+/\n'); \
	  printf '{"%s":{"tenant":"local","user":"local-admin","roles":["admin"],"scopes":["admin"]}}\n' "$$tok" > secrets/tokens.json; \
	  echo "wrote secrets/tokens.json (the token is never printed)"; fi; \
	printf 'NEBULA_UID=%s\nNEBULA_GID=%s\n' "$$(id -u)" "$$(id -g)" > .env
