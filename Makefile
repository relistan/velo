# Velo build and test entry points (TESTING.md §2, §10, §11).
#
# Every target works on a fresh clone. Targets that depend on code that does
# not exist yet (the web app, cmd/velo, the slow tiers, e2e) print a skip
# message and exit 0, so CI can call the whole set from the first commit.
# `make test` is the unit tier and must stay green and under 60s.

SHELL := /bin/bash

GO ?= go
NPM ?= npm

# Test commands follow one outcome contract: exit 0 means green, exit 1 a real
# test, build, or setup failure, and exit 2 a performance-budget-only breach.
# CI may allow only a classified budget exit 2. Only targets with a budget
# classifier call this helper; in the other tiers an unexpected exit 2 is a
# real failure. `make` itself exits 2 for every failed recipe, so normalize the
# captured test status inside each recipe rather than wrapping `make` in the
# workflow.
allow_budget_exit_in_ci = if [ "$$rc" -eq 2 ] && [ "$${VELO_ALLOW_TEST_EXIT_2:-}" = "1" ]; then echo "$(1): allowing performance budget failure (exit 2) in CI" >&2; rc=0; fi

.PHONY: help test test-go test-web test-integration test-interop test-perf \
	test-all lint fmt web build dev docker e2e clean

help: ## Show this help.
	@echo "Velo make targets:"
	@echo "  test              run the unit tier (Go + web) concurrently"
	@echo "  test-go           Go unit tests through the budget checker"
	@echo "  test-web          web unit tests (vitest), skipped until web/ exists"
	@echo "  test-integration  integration tier (-tags integration)"
	@echo "  test-interop      interop tier (-tags interop) against deploy/ containers"
	@echo "  test-perf         perf tier (-tags perf) over the generated 100k mailbox"
	@echo "  test-all          every tier, in order"
	@echo "  lint              go vet + golangci-lint (unit and slow-tier tags)"
	@echo "  fmt               gofmt + golangci-lint --fix"
	@echo "  web               build the SPA, skipped until web/ exists"
	@echo "  build             build the velo binary, skipped until cmd/velo exists"
	@echo "  docker            build the velo:latest container image"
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
	@$(GO) test -race -shuffle=on -timeout 90s -json ./... | ./bin/testbudget -budget 60s; \
		statuses=("$${PIPESTATUS[@]}"); \
		go_rc=$${statuses[0]}; \
		budget_rc=$${statuses[1]}; \
		if [ "$$go_rc" -ne 0 ]; then exit $$go_rc; fi; \
		rc=$$budget_rc; \
		$(call allow_budget_exit_in_ci,test-go); \
		exit $$rc

## test-web runs the web unit tests, or skips cleanly until they exist.
##
## `npm ci` only runs when web/node_modules is missing, so a fresh clone works
## without making an ordinary run hit the network (plan §2.1).
test-web:
	@if [ -f web/package.json ]; then \
		if [ ! -d web/node_modules ]; then \
			( cd web && $(NPM) ci ) || exit 1; \
		fi; \
		marker=$$(mktemp "$${TMPDIR:-/tmp}/velo-web-budget.XXXXXX") || exit 1; \
		trap 'rm -f "$$marker"' EXIT; \
		rc=0; \
		( cd web && VELO_WEB_BUDGET_FILE="$$marker" $(NPM) test ) || rc=$$?; \
		if [ "$$rc" -ne 0 ] && { [ "$$rc" -ne 2 ] || [ ! -s "$$marker" ]; }; then exit $$rc; fi; \
		if [ -s "$$marker" ]; then \
			echo "make test-web: performance budget exceeded:" >&2; \
			cat "$$marker" >&2; \
			rc=2; \
		fi; \
		$(call allow_budget_exit_in_ci,test-web); \
		exit $$rc; \
	else \
		echo "make test-web: skipped, web/package.json does not exist yet" >&2; \
	fi

## test-integration runs the integration tier, or skips until it exists.
test-integration:
	@if compgen -G "test/integration/*.go" > /dev/null; then \
		rc=0; \
		$(GO) test -race -shuffle=on -tags integration ./test/integration/... || rc=$$?; \
		exit $$rc; \
	else \
		echo "make test-integration: skipped, test/integration/ has no Go files yet" >&2; \
	fi

## test-interop starts deploy/ (Dovecot full+minimal, SMTP sink), mints the
## shared harness CA and the per-row account passwd-file, runs the interop
## contract/P1 suites, then tears everything down. It fails fast with diagnostics if the containers never become healthy
## (TESTING §2.3, §11.1, plan §3).
COMPOSE ?= docker compose
COMPOSE_FILE ?= deploy/docker-compose.yml
INTEROP_ENV = INTEROP=1 \
	INTEROP_CA_FILE=$(CURDIR)/deploy/.certs/ca.pem \
	INTEROP_ACCOUNTS_FILE=$(CURDIR)/deploy/.accounts/accounts.txt \
	INTEROP_SINK_DIR=$(CURDIR)/deploy/.sink \
	INTEROP_FULL_HOST=localhost INTEROP_FULL_IMAPS=1993 INTEROP_FULL_STARTTLS=1143 \
	INTEROP_MIN_HOST=localhost INTEROP_MIN_IMAPS=2993 INTEROP_MIN_STARTTLS=2143 \
	INTEROP_SMTP_STARTTLS=2587 INTEROP_SMTP_TLS=2465

test-interop:
	@if ! compgen -G "test/interop/*.go" > /dev/null; then \
		echo "make test-interop: skipped, test/interop/ has no Go files yet" >&2; exit 0; \
	fi
	@mkdir -p deploy/.sink
	@rm -f deploy/.sink/*.eml
	@echo "==> minting interop CA into deploy/.certs"
	@$(GO) run ./tools/interopcerts deploy/.certs
	@echo "==> writing per-row interop accounts into deploy/.accounts"
	@$(GO) run ./tools/interopaccts deploy/.accounts
	@echo "==> starting deploy/ containers"
	@$(COMPOSE) -f $(COMPOSE_FILE) up -d --wait --wait-timeout 120 || \
		{ echo "interop containers failed to become healthy" >&2; \
		  $(COMPOSE) -f $(COMPOSE_FILE) ps >&2 || true; \
		  $(COMPOSE) -f $(COMPOSE_FILE) logs --no-color >&2 || true; \
		  $(COMPOSE) -f $(COMPOSE_FILE) down -v >&2 || true; exit 1; }
	@set -o pipefail; rc=0; \
		$(INTEROP_ENV) $(GO) test -race -shuffle=on -tags interop ./test/interop/... || rc=$$?; \
		$(COMPOSE) -f $(COMPOSE_FILE) down -v; \
		exit $$rc

## test-perf measures the SPEC §15.10 budgets against the generated 100k
## mailbox (TESTING §2.5, §6.3). VELO_PERF_DIR caches the fixture across runs;
## VELO_PERF_ENFORCE=1 (the dedicated runner) turns budget breaches into exit 2,
## while a developer run records the figures and passes. Real test and build
## failures still exit 1.
test-perf:
	@if compgen -G "test/perf/*.go" > /dev/null; then \
		marker=$$(mktemp "$${TMPDIR:-/tmp}/velo-perf-budget.XXXXXX") || exit 1; \
		trap 'rm -f "$$marker"' EXIT; \
		rc=0; \
		VELO_PERF_BUDGET_FILE="$$marker" $(GO) test -tags perf -timeout 15m ./test/perf/... || rc=$$?; \
		if [ "$$rc" -ne 0 ]; then exit $$rc; fi; \
		if [ -s "$$marker" ]; then \
			echo "make test-perf: performance budget exceeded:" >&2; \
			cat "$$marker" >&2; \
			rc=2; \
		fi; \
		$(call allow_budget_exit_in_ci,test-perf); \
		exit $$rc; \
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
			( cd web && $(NPM) ci ) || exit 1; \
		fi; \
		cd web || exit 1; \
		rc=0; \
		{ $(NPM) run lint && npx tsc --noEmit && npx vite build; } || rc=$$?; \
		touch dist/.gitkeep; \
		exit $$rc; \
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
		cd web || exit 1; \
		rc=0; \
		{ $(NPM) ci && npx vite build; } || rc=$$?; \
		touch dist/.gitkeep; \
		exit $$rc; \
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

## docker builds the distroless shipping image (SPEC §17, §20). The build is
## wall-clock clamped so a stuck registry or compile cannot wedge CI; the image
## name is the one README.md and docs/operator.md use.
DOCKER ?= docker
IMAGE ?= velo:latest
DOCKER_CLAMP ?= 1200
docker:
	timeout $(DOCKER_CLAMP) $(DOCKER) build -f deploy/Dockerfile --load -t $(IMAGE) .

## dev runs Velo in development mode, or skips until it can.
dev:
	@if [ -d cmd/velo ] && [ -f web/package.json ]; then \
		$(GO) run ./cmd/velo -config velo.toml; \
	else \
		echo "make dev: skipped, cmd/velo and web/ do not both exist yet" >&2; \
	fi

## e2e runs the end-to-end tier (TESTING §2.4, §12.6; SPEC §19): it mints the
## harness CA and accounts, starts deploy/ containers with readiness, builds the
## web app and the e2etest-tagged binary, runs Playwright, and tears everything
## down. The whole target is wall-clock clamped so a stuck tool cannot wedge it.
E2E_CLAMP ?= 900
e2e:
	@set -euo pipefail; \
	if [ ! -f e2e/package.json ]; then \
		echo "make e2e: skipped, e2e/package.json does not exist yet" >&2; exit 0; \
	fi; \
	compose="$(COMPOSE)"; \
	if ! $$compose version >/dev/null 2>&1; then \
		if [ -x /opt/homebrew/bin/docker-compose ]; then compose=/opt/homebrew/bin/docker-compose; \
		else echo "make e2e: no docker compose available" >&2; exit 1; fi; \
	fi; \
	mkdir -p deploy/.sink; \
	echo "==> minting harness CA and accounts"; \
	$(GO) run ./tools/interopcerts deploy/.certs; \
	$(GO) run ./tools/interopaccts deploy/.accounts; \
	echo "==> starting deploy/ containers"; \
	$$compose -f $(COMPOSE_FILE) up -d --wait --wait-timeout 120; \
	trap '$$compose -f $(COMPOSE_FILE) down -v >/dev/null 2>&1 || true' EXIT; \
	echo "==> building web"; \
	rc=0; \
	( cd web && $(NPM) ci >/dev/null && npx vite build ) || rc=$$?; \
	mkdir -p web/dist && : > web/dist/.gitkeep; \
	if [ "$$rc" -ne 0 ]; then exit $$rc; fi; \
	echo "==> installing e2e dependencies"; \
	( cd e2e && $(NPM) ci >/dev/null ); \
	echo "==> running Playwright"; \
	rc=0; \
	timeout $(E2E_CLAMP) sh -c 'cd e2e && npx playwright test' || rc=$$?; \
	exit $$rc

## clean removes build output (the web/dist/* glob spares the committed .gitkeep).
clean:
	rm -rf bin web/dist/*
