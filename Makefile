# MUDcast build, packaging and verification entry points. `make help` lists targets.
#
#   make site     -> dist/web/ (Svelte app + pair.html + /docs/) and dist/packages/ (staged separately)
#   make server   -> dist/bin/mudcast-server (static, CGO disabled)
#   make smoke    -> boots the hub with production flags and probes public routes
#   make docs-check -> offline documentation tests (links, anchors, guide claims)
#   make release  -> check + site + test-a11y + server + cli + downloads + verify-downloads + smoke + test-staged-site

SHELL := /bin/sh
.DEFAULT_GOAL := help

GO   ?= go
NODE ?= node
NPM  ?= npm
PYTHON ?= python3
DIST ?= dist

# 1 = a missing packages/client is an error, not a skip (set by `release` and CI).
REQUIRE_INTEGRATED ?= 0
BUILD_CLI := $(firstword $(wildcard scripts/build-cli.sh scripts/build-cli.mjs))

# Targets share dist/ and have ordering dependencies, so never run them in parallel.
.NOTPARALLEL:

SITE_WEB := $(DIST)/web
PKG_DIR  := $(DIST)/packages
SERVER   := $(DIST)/bin/mudcast-server

.PHONY: fmt-check verify-server help build vet test test-kit test-node docs-check test-browser test-site test-a11y test-staged-site hosted-privacy check-packages check-scripts web-check check \
        test-client web docs stage site server smoke release cli downloads verify-downloads \
        rehearse docker clean run-server run-demo

help: ## List targets
	@awk 'BEGIN{FS=":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# ---- Go (hub, SDK) -------------------------------------------------------------------------
build: ## go build hub and SDK
	$(GO) build ./...
	cd sdk/go && $(GO) build ./...

fmt-check: ## Check Go formatting across the hub, SDK and examples
	@files=$$(gofmt -l cmd internal sdk/go examples skills) || exit 1; \
	if [ -n "$$files" ]; then echo "Run gofmt -w on these files:"; echo "$$files"; exit 1; fi

vet: ## go vet hub and SDK
	$(GO) vet ./...
	cd sdk/go && $(GO) vet ./...

test: ## go test -race hub and SDK
	$(GO) test -race -count=1 ./...
	cd sdk/go && $(GO) test -race -count=1 ./...

# ---- JS packages and tooling ---------------------------------------------------------------
# Offline documentation gate: links, anchors and guide-vs-code claims.
# No network, browser or npm install. test-node depends on it, so it runs
# once per `make test-node`, `make check` and `make release` invocation.
docs-check: ## offline docs tests (links, anchors, guide claims; no network)
	$(NODE) --test docs/docs.test.mjs apps/docs/regressions.test.mjs

test-node: test-client docs-check ## node --test for packages, docs, integrations and staging scripts
	$(NPM) --prefix apps/web test
	$(NODE) --test examples/web-bridge/bridge.test.mjs examples/web-bridge/bridge.hub.test.mjs
	$(NODE) --test packages/core/core.test.mjs packages/core/privacy.test.mjs packages/player/mudcast-player.test.mjs packages/player/privacy.test.mjs integrations/integrations.test.mjs tests/tintin/tintin.e2e.test.mjs docs/spec/fixtures/conformance.test.mjs docs/spec/fixtures/standalone-consumer.test.mjs scripts/stage-site.test.mjs scripts/pair-page.test.mjs scripts/release-candidate.test.mjs packages/cli/test/launcher.test.mjs scripts/build-cli.test.mjs scripts/stage-chrome.test.mjs scripts/clip-chrome.test.mjs scripts/stage-downloads.test.mjs scripts/smoke-downloads.test.mjs scripts/browser-gate.test.mjs scripts/packages-install.test.mjs scripts/wiring.test.mjs scripts/contribution.test.mjs scripts/hosted-privacy-check.test.mjs
	$(MAKE) test-browser

test-browser: ## player browser suite via browser-gate (REQUIRE_BROWSER=1 forbids skips)
	$(NODE) scripts/browser-gate.mjs packages/player/browser.test.mjs

test-site: site test-staged-site ## rebuild the site, then run the strict staged-site browser gate

# Does not rebuild, so staged downloads survive. A skip (no browser, no staged site) fails.
test-staged-site: ## strict browser gate on the existing $(DIST): shell, themes, focus, mobile
	MUDCAST_DIST="$(DIST)" REQUIRE_BROWSER=1 $(NODE) scripts/browser-gate.mjs apps/web/tests/site.browser.test.mjs

# Offline gate on the existing staged tree (all routes incl. docs and pair): no
# analytics tags, trackers/beacons, remote fonts or remote profile loads, plus
# source retention/opt-in defaults. Does not rebuild; missing dist fails.
hosted-privacy: ## hosted-privacy gate on the staged site + source defaults (no network)
	$(NODE) scripts/hosted-privacy-check.mjs --staged $(DIST)

test-a11y: web ## speech, keyboard, contrast and forced-colors browser suite (needs Node 22 and Chrome)
	REQUIRE_BROWSER=1 $(NODE) scripts/browser-gate.mjs tests/at/a11y.browser.test.mjs tests/at/surfaces.browser.test.mjs tests/at/pairing.browser.test.mjs apps/web/tests/demo.browser.test.mjs docs/guides.browser.test.mjs

# The integration kit, SDK consumer example and compatibility kit: separate Go
# modules and Python suites that `go test ./...` at the root never reaches.
test-kit: ## integration kit, SDK consumer and compatibility kit tests (needs Go and Python 3)
	cd skills/mudcast-integration/assets/telnet-starter && $(GO) vet ./... && $(GO) test -race -count=1 ./...
	cd skills/mudcast-integration/assets/glassharbor-example && $(GO) vet ./... && $(GO) test -race -count=1 ./...
	cd examples/sdk-consumer && $(GO) vet ./... && $(GO) test -race -count=1 ./...
	$(PYTHON) -I -B tests/compatibility/test_compat.py
	REQUIRE_GO=1 $(PYTHON) -I -B tests/compatibility/test_bridge_cadence.py
	$(PYTHON) -I -B tests/compatibility/compat.py validate tests/compatibility/samples/synthetic-a.result.json tests/compatibility/samples/synthetic-b.result.json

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
	$(NODE) --check scripts/sync-clip-chrome.mjs
	$(NODE) --check scripts/smoke.mjs
	$(NODE) --check scripts/smoke-downloads.mjs
	$(NODE) --check scripts/stage-downloads.mjs
	$(NODE) --check scripts/browser-gate.mjs
	$(NODE) --check scripts/packages-install.test.mjs
	$(NODE) --check scripts/ops-rehearsal.mjs
	$(NODE) --check scripts/hosted-privacy-check.mjs
	$(NODE) scripts/hosted-privacy-check.mjs --source-only
	$(NODE) --test scripts/ops-rehearsal.test.mjs
	sh -n scripts/preflight-env.sh
	sh scripts/preflight-env.test.sh
	bash -n integrations/mudlet/build.sh
	bash scripts/release-rehearsal.test.sh
	$(PYTHON) -I -B -m unittest discover -s deploy/bandwidth -p 'test_*.py'
	$(PYTHON) -I -B -m unittest discover -s deploy/rollback -p 'test_*.py'
	$(PYTHON) -I -B -m unittest discover -s deploy/retention -p 'test_*.py'

web-check: apps/web/node_modules/.package-lock.json ## svelte-check the Svelte app
	cd apps/web && $(NPM) run check

check: fmt-check vet test test-kit docs-check test-node check-packages check-scripts web-check ## All non-packaging gates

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

verify-server: server ## Repeat the static build and compare the binaries
	@set -eu; tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	GOCACHE="$$tmp/cache" $(MAKE) server SERVER="$$tmp/mudcast-server"; \
	cmp "$(SERVER)" "$$tmp/mudcast-server"

smoke: server site ## Boot the hub with production flags and probe routes
	$(NODE) scripts/smoke.mjs --bin $(SERVER) --web $(SITE_WEB) --packages $(PKG_DIR) $(SMOKE_FLAGS)

# smoke comes last: `site` wipes staged downloads, and make runs it only once per invocation.
release: REQUIRE_INTEGRATED = 1
release: SMOKE_FLAGS = --require-downloads
release: check site hosted-privacy test-a11y server verify-server cli downloads verify-downloads smoke test-staged-site ## Every gate, then the site, downloads and binary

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

ops-rehearse: server ## Offline B5/B6 ops rehearsal on loopback (backup/restore, read-only, operator stop/metrics; no docker, no pulls)
	$(NODE) scripts/ops-rehearsal.mjs --bin $(SERVER) --web web --packages packages

docker: ## Build the container image locally (mudcast/mudcast:local)
	docker build -t mudcast/mudcast:local .

clean: ## Remove build output
	rm -rf $(DIST) apps/web/dist apps/docs/dist apps/docs/.astro

run-server: ## Run the hub from source (dev)
	$(GO) run ./cmd/mudcast-server

run-demo: ## Run the AI demo streamer from source (dev)
	$(GO) run ./cmd/mudcast-demo
