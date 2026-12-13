# Velo build and test entry points (TESTING.md §2, §10, §11).
#
# Every target works on a fresh clone. Targets that depend on code that does
# not exist yet (the web app, cmd/velo, the slow tiers, e2e) print a skip
# message and exit 0, so CI can call the whole set from the first commit.
# `make test` is the unit tier and must stay green and under 60s.

SHELL := /bin/bash

GO ?= go
NPM ?= npm

.PHONY: help test test-go test-web test-integration test-interop test-perf \
	test-all lint fmt web build dev e2e clean

help: ## Show this help.
	@echo "Velo make targets:"
	@echo "  test              run the unit tier (Go + web) concurrently"
	@echo "  test-go           Go unit tests through the budget checker"
	@echo "  test-web          web unit tests (vitest), skipped until web/ exists"
	@echo "  test-integration  integration tier (-tags integration)"
	@echo "  test-interop      interop tier (-tags interop), skipped until present"
	@echo "  test-perf         perf tier (-tags perf), skipped until present"
	@echo "  test-all          every tier, in order"
	@echo "  lint              go vet + golangci-lint (unit and slow-tier tags)"
	@echo "  fmt               gofmt + golangci-lint --fix"
	@echo "  web               build the SPA, skipped until web/ exists"
	@echo "  build             build the velo binary, skipped until cmd/velo exists"
	@echo "  dev               run in dev mode, skipped until cmd/velo and web/ exist"
	@echo "  e2e               end-to-end tier, skipped until e2e/ exists"
	@echo "  clean             remove build output"

## test runs the two halves of the unit tier concurrently (TESTING.md §2.1).
test:
	$(MAKE) -j2 test-go test-web

## test-go builds the budget checker, then runs the Go unit tier through it.
test-go:
	@mkdir -p bin
	$(GO) build -o bin/testbudget ./tools/testbudget
	@set -o pipefail; $(GO) test -race -shuffle=on -timeout 90s -json ./... | ./bin/testbudget -budget 60s

## test-web runs the web unit tests, or skips cleanly until they exist.
##
## `npm ci` only runs when web/node_modules is missing, so a fresh clone works
## without making an ordinary run hit the network (plan §2.1).
test-web:
	@if [ -f web/package.json ]; then \
		if [ ! -d web/node_modules ]; then \
			( cd web && $(NPM) ci ); \
		fi; \
		cd web && $(NPM) test; \
	else \
		echo "make test-web: skipped, web/package.json does not exist yet" >&2; \
	fi

## test-integration runs the integration tier, or skips until it exists.
test-integration:
	@if compgen -G "test/integration/*.go" > /dev/null; then \
		$(GO) test -race -shuffle=on -tags integration ./test/integration/...; \
	else \
		echo "make test-integration: skipped, test/integration/ has no Go files yet" >&2; \
	fi

## test-interop runs the interop tier, or skips until it exists.
test-interop:
	@if compgen -G "test/interop/*.go" > /dev/null; then \
		$(GO) test -race -shuffle=on -tags interop ./test/interop/...; \
	else \
		echo "make test-interop: skipped, test/interop/ has no Go files yet" >&2; \
	fi

## test-perf runs the perf tier, or skips until it exists.
test-perf:
	@if compgen -G "test/perf/*.go" > /dev/null; then \
		$(GO) test -tags perf -timeout 15m ./test/perf/...; \
	else \
		echo "make test-perf: skipped, test/perf/ has no Go files yet" >&2; \
	fi

## test-all runs every tier in order.
test-all: test test-integration test-interop test-perf e2e

## lint runs go vet and golangci-lint, including the slow-tier build tags.
##
## The web half installs dependencies if web/node_modules is missing (fresh
## clone), then runs ESLint, tsc and a build so the §15.10 bundle-size check
## fires here as well as in `make web` (TESTING.md §10).
lint:
	$(GO) vet ./...
	$(GO) tool golangci-lint run ./...
	$(GO) tool golangci-lint run --build-tags integration,interop,perf ./...
	@if [ -f web/package.json ]; then \
		if [ ! -d web/node_modules ]; then \
			( cd web && $(NPM) ci ); \
		fi; \
		cd web && $(NPM) run lint && npx tsc --noEmit && npx vite build; \
		touch dist/.gitkeep; \
	else \
		echo "make lint: skipped web lint, web/package.json does not exist yet" >&2; \
	fi

## fmt formats Go code and applies safe linter fixes.
fmt:
	gofmt -l -w .
	$(GO) tool golangci-lint run --fix ./...

## web builds the SPA, or skips until it exists.
web:
	@if [ -f web/package.json ]; then \
		cd web && $(NPM) ci && npx vite build; \
		touch dist/.gitkeep; \
	else \
		echo "make web: skipped, web/package.json does not exist yet" >&2; \
	fi

## build builds the velo binary, or skips until cmd/velo exists.
build: web
	@if [ -d cmd/velo ]; then \
		$(GO) build -o bin/velo ./cmd/velo; \
	else \
		echo "make build: skipped, cmd/velo does not exist yet" >&2; \
	fi

## dev runs Velo in development mode, or skips until it can.
dev:
	@if [ -d cmd/velo ] && [ -f web/package.json ]; then \
		$(GO) run ./cmd/velo -config velo.toml; \
	else \
		echo "make dev: skipped, cmd/velo and web/ do not both exist yet" >&2; \
	fi

## e2e runs the end-to-end tier, or skips until it exists.
e2e:
	@if [ -d e2e ]; then \
		echo "make e2e: e2e harness not wired yet" >&2; \
	else \
		echo "make e2e: skipped, e2e/ does not exist yet" >&2; \
	fi

## clean removes build output (the web/dist/* glob spares the committed .gitkeep).
clean:
	rm -rf bin web/dist/*
