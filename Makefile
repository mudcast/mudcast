# MUDcast build, packaging and verification entry points. `make help` lists targets.
#
#   make site     -> dist/web/ (Svelte app + pair.html + /docs/) and dist/packages/ (staged separately)
#   make server   -> dist/bin/mudcast-server (static, CGO disabled)
#   make smoke    -> boots the hub with production flags and probes public routes
#   make release  -> check + site + server + cli + downloads + verify-downloads + smoke

SHELL := /bin/sh
.DEFAULT_GOAL := help

GO   ?= go
NODE ?= node
NPM  ?= npm
DIST ?= dist

# 1 = a missing packages/client is an error, not a skip (set by `release` and CI).
REQUIRE_INTEGRATED ?= 0
BUILD_CLI := $(firstword $(wildcard scripts/build-cli.sh scripts/build-cli.mjs))

# Targets share dist/ and have ordering dependencies, so never run them in parallel.
.NOTPARALLEL:

SITE_WEB := $(DIST)/web
PKG_DIR  := $(DIST)/packages
SERVER   := $(DIST)/bin/mudcast-server

.PHONY: help build vet test test-node test-browser check-packages check-scripts web-check check \
        test-client web docs stage site server smoke release cli downloads verify-downloads \
        rehearse docker clean run-server run-demo

help: ## List targets
	@awk 'BEGIN{FS=":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# ---- Go (hub, SDK) -------------------------------------------------------------------------
build: ## go build hub and SDK
	$(GO) build ./...
	cd sdk/go && $(GO) build ./...

vet: ## go vet hub and SDK
	$(GO) vet ./...
	cd sdk/go && $(GO) vet ./...

test: ## go test -race hub and SDK
	$(GO) test -race -count=1 ./...
	cd sdk/go && $(GO) test -race -count=1 ./...

# ---- JS packages and tooling ---------------------------------------------------------------
test-node: test-client ## node --test for packages, docs, integrations and staging scripts
	$(NPM) --prefix apps/web test
	$(NODE) --test docs/docs.test.mjs
	$(NODE) --test packages/core/core.test.mjs packages/core/privacy.test.mjs packages/player/mudcast-player.test.mjs packages/player/privacy.test.mjs integrations/integrations.test.mjs tests/tintin/tintin.e2e.test.mjs docs/spec/fixtures/conformance.test.mjs docs/spec/fixtures/standalone-consumer.test.mjs scripts/stage-site.test.mjs scripts/stage-downloads.test.mjs scripts/smoke-downloads.test.mjs scripts/browser-gate.test.mjs scripts/packages-install.test.mjs
	$(MAKE) test-browser

test-browser: ## player browser suite via browser-gate (REQUIRE_BROWSER=1 forbids skips)
	$(NODE) scripts/browser-gate.mjs packages/player/browser.test.mjs

test-client: ## npm test for the JS client SDK (packages/client)
	@if [ -f packages/client/package.json ]; then \
	  if [ -f packages/client/package-lock.json ]; then (cd packages/client && $(NPM) ci --no-audit --no-fund) || exit 1; fi; \
	  $(NPM) --prefix packages/client test; \
	elif [ "$(REQUIRE_INTEGRATED)" = 1 ]; then \
	  echo "test-client: packages/client is missing" >&2; exit 1; \
	else \
	  echo "test-client: SKIPPED, packages/client is not present"; \
	fi

check-packages: ## syntax-check the zero-build packages
	$(NODE) --check packages/core/index.js
	$(NODE) --check packages/player/mudcast-player.js

check-scripts: ## syntax-check build scripts
	$(NODE) --check scripts/stage-site.mjs
	$(NODE) --check scripts/smoke.mjs
	$(NODE) --check scripts/smoke-downloads.mjs
	$(NODE) --check scripts/stage-downloads.mjs
	$(NODE) --check scripts/browser-gate.mjs
	$(NODE) --check scripts/packages-install.test.mjs
	sh -n scripts/preflight-env.sh
	bash -n integrations/mudlet/build.sh
	bash scripts/release-rehearsal.test.sh

web-check: apps/web/node_modules/.package-lock.json ## svelte-check the Svelte app
	cd apps/web && $(NPM) run check

check: vet test test-node check-packages check-scripts web-check ## All non-packaging gates

apps/web/node_modules/.package-lock.json: apps/web/package-lock.json apps/web/package.json
	cd apps/web && $(NPM) ci --no-audit --no-fund
	@touch $@

apps/docs/node_modules/.package-lock.json: apps/docs/package-lock.json apps/docs/package.json
	cd apps/docs && $(NPM) ci --no-audit --no-fund
	@touch $@

# ---- Site packaging ------------------------------------------------------------------------
web: apps/web/node_modules/.package-lock.json ## Build the Svelte app to apps/web/dist
	cd apps/web && $(NPM) run build

docs: apps/docs/node_modules/.package-lock.json ## Build Astro/Starlight docs (base /docs/) to apps/docs/dist
	cd apps/docs && $(NPM) run build

stage: ## Assemble dist/web, dist/packages and dist/manifest.json (fails on broken docs links)
	$(NODE) scripts/stage-site.mjs --dist $(DIST)

site: web docs ## Static site: $(DIST)/web (single tree) and $(DIST)/packages (separate)
	$(NODE) scripts/stage-site.mjs --dist $(DIST)

server: ## Static hub binary at dist/bin/mudcast-server
	mkdir -p $(dir $(SERVER))
	CGO_ENABLED=0 $(GO) build -buildvcs=false -trimpath -ldflags="-s -w" -o $(SERVER) ./cmd/mudcast-server

smoke: server site ## Boot the hub with production flags and probe routes
	$(NODE) scripts/smoke.mjs --bin $(SERVER) --web $(SITE_WEB) --packages $(PKG_DIR) $(SMOKE_FLAGS)

# smoke comes last: `site` wipes staged downloads, and make runs it only once per invocation.
release: REQUIRE_INTEGRATED = 1
release: SMOKE_FLAGS = --require-downloads
release: check site server cli downloads verify-downloads smoke ## Every gate, then the site, downloads and binary

# ---- Player downloads (no publish) ---------------------------------------------------------
cli: ## Build native binaries and npm tarballs into dist/cli (scripts/build-cli.*)
	@[ -n "$(BUILD_CLI)" ] || { echo "cli: no scripts/build-cli.sh or .mjs" >&2; exit 1; }
	$(if $(filter %.mjs,$(BUILD_CLI)),$(NODE),bash) $(BUILD_CLI)

downloads: ## Stage dist/cli + Mudlet/TinTin files into dist/web/downloads (after site, cli)
	$(NODE) scripts/stage-downloads.mjs --dist $(DIST)

verify-downloads: ## Check SHA256SUMS and install the npm tarballs offline
	$(NODE) scripts/stage-downloads.mjs --dist $(DIST) --verify

rehearse: ## Local container rehearsal (needs docker and `make docker`; never pulls)
	bash scripts/release-rehearsal.sh

docker: ## Build the container image locally (mudcast/mudcast:local)
	docker build -t mudcast/mudcast:local .

clean: ## Remove build output
	rm -rf $(DIST) apps/web/dist apps/docs/dist apps/docs/.astro

run-server: ## Run the hub from source (dev)
	$(GO) run ./cmd/mudcast-server

run-demo: ## Run the AI demo streamer from source (dev)
	$(GO) run ./cmd/mudcast-demo
