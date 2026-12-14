# One build contract across sibling repos: no host Go/Node/pnpm toolchain is
# assumed. GO, GOFMT and WEB_RUN stay overridable for hosts that have them.
IMAGE         := app-sandbox-build
IMAGE_WEB     := app-sandbox-build-web
UID_GID       := $(shell id -u):$(shell id -g)
CACHE         := $(CURDIR)/.cache
GOMOD_CACHE   := $(CACHE)/gomod
GOBUILD_CACHE := $(CACHE)/gobuild
PNPM_HOME     := $(CACHE)/pnpm-home

# The race detector needs CGO; the shippable binary does not. Forward the
# value into the container and export it so GO=go overrides behave the same.
CGO_ENABLED ?= 1
export CGO_ENABLED

GO ?= docker run --rm -u $(UID_GID) -e HOME=/tmp \
      -e GOCACHE=/src/.cache/gobuild -e GOMODCACHE=/src/.cache/gomod \
      -e CGO_ENABLED=$(CGO_ENABLED) \
      -v $(CURDIR):/src -w /src $(IMAGE) go
GOFMT ?= docker run --rm -u $(UID_GID) -e HOME=/tmp \
      -e GOCACHE=/src/.cache/gobuild -e GOMODCACHE=/src/.cache/gomod \
      -v $(CURDIR):/src -w /src $(IMAGE) gofmt
# pnpm's store and registry metadata live under .cache so they survive runs.
WEB_RUN ?= docker run --rm -u $(UID_GID) -e HOME=/src/.cache/pnpm-home \
      -v $(CURDIR):/src -w /src/web $(IMAGE_WEB)

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

# Only the repository's own Go sources: .git and .cache hold no sources.
GO_SOURCES = $$(find . -name .git -prune -o -name .cache -prune -o -name '*.go' -print)

$(GOMOD_CACHE) $(GOBUILD_CACHE) $(PNPM_HOME):
	mkdir -p $@

.PHONY: image image-web web web-install web-test build test vet fmt fmt-check lint shim-test ci docker shell clean dev

image:
	docker build -t $(IMAGE) -f Dockerfile.build .

image-web:
	docker build -t $(IMAGE_WEB) -f Dockerfile.build.web .

# --frozen-lockfile, as CI does: a build must not quietly resolve past a stale
# lockfile. `make web-install` is the explicit way to update it.
web: image-web | $(PNPM_HOME)
	$(WEB_RUN) sh -c 'CI=true pnpm install --frozen-lockfile && pnpm build'

web-install: image-web | $(PNPM_HOME)
	$(WEB_RUN) sh -c 'pnpm install'

# Frontend unit suite (vitest). Same container contract as the web build;
# installs first so it also works standalone (in `ci` the install after `web`
# is a no-op). Without this target the 87-test dashboard suite would sit
# outside the only gate.
web-test: image-web | $(PNPM_HOME)
	$(WEB_RUN) sh -c 'CI=true pnpm install --frozen-lockfile && pnpm test:run'

# The only shippable-binary target. No release/build-arm64/build-all aliases:
# cross-architecture builds live in the release matrix.
# Size-oriented flags: -s/-w strip symbols+DWARF, -trimpath removes local paths,
# -buildvcs=false drops VCS metadata, and -gcflags="all=-l" disables inlining
# for a smaller binary (at a small runtime cost).
build: image web | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	$(GO) build -trimpath -buildvcs=false -tags=embedui,tray -gcflags="all=-l" -ldflags "$(LDFLAGS)" -o bin/app-sandbox ./cmd/app-sandbox
build: CGO_ENABLED = 0

# Plain tests use no embed tags and need no web/dist.
test: image | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	$(GO) test ./... -race -count=1

vet: image | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	$(GO) vet ./...

fmt: image | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	$(GOFMT) -l -w $(GO_SOURCES)

fmt-check: image | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	@out=$$($(GOFMT) -l $(GO_SOURCES)); test -z "$$out" || { echo "gofmt needed: $$out"; exit 1; }

lint: fmt-check vet

# Shell-only checks: the compatibility shim must parse and keep forwarding
# to the Go binary. No Docker or Go toolchain needed.
shim-test:
	bash -n sandbox.sh
	bash tests/test_app_sandbox_compat.sh

# Self-contained gate: builds the web artifact first, runs the frontend unit
# suite, then all Go checks, then the shim checks, then the embedui binary.
ci: web web-test fmt-check vet test shim-test build

# The runtime image builds its own web stage; pass the same metadata as build.
docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) -t app-sandbox:latest .

shell: image | $(GOMOD_CACHE) $(GOBUILD_CACHE)
	docker run --rm -it -u $(UID_GID) -e HOME=/tmp \
	  -e GOCACHE=/src/.cache/gobuild -e GOMODCACHE=/src/.cache/gomod \
	  -e CGO_ENABLED=$(CGO_ENABLED) \
	  -v $(CURDIR):/src -w /src $(IMAGE) bash

# Frontend-only dev loop: Vite serves the dashboard with hot reload on :5173
# and proxies /api to a running app-sandbox on 127.0.0.1:3002 — start the
# backend with `./bin/app-sandbox -web-addr 127.0.0.1:3002` (or set
# APP_SANDBOX_API to another host:port). Uses the host's Node/pnpm;
# `make web` / `make build` stay Docker-only.
dev:
	cd web && pnpm dev

clean:
	chmod -R u+w .cache 2>/dev/null || true
	rm -rf bin .cache web/dist
