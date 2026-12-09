BINARY  := allow-chained-allowlist
PKG     := .
GO      ?= go
LINT    := golangci-lint

FUZZTIME          ?= 30s
FUZZ_PARALLEL     ?= 8
MUTATION_WORKERS  ?= 4
MUTATION_EFFICACY ?= 95
MUTATION_COVERAGE ?= 97
COVERAGE_MIN      ?= 90
GUARD_BASE        ?= main
GUARD_FLAGS       ?=
COVER_DIR         := .cover
HOOKS_REF         ?= main
BRANCH            ?=
OVERRIDE          ?=

.PHONY: all build test mutate lint vet fmt tidy check clean install coverage guard precommit fmt-check hook-checks \
	hooks land

all: build test

## build: compile the binary into ./$(BINARY)
build:
	$(GO) build -o $(BINARY) $(PKG)

## test: run the full test suite with the race detector, then fuzz the decision invariants for $(FUZZTIME)
test:
	$(GO) test -race -count=1 -v ./...
	$(GO) test -count=1 -run '^$$' -fuzz=FuzzDecideInvariants -fuzztime=$(FUZZTIME) -parallel $(FUZZ_PARALLEL) $(PKG)

## mutate: mutation testing, fails below $(MUTATION_EFFICACY)% efficacy or $(MUTATION_COVERAGE)% mutant coverage
mutate:
	$(GO) tool gremlins unleash --timeout-coefficient 10 -S lt --workers $(MUTATION_WORKERS) --test-memory-limit 1G \
		--threshold-efficacy $(MUTATION_EFFICACY) --threshold-mcover $(MUTATION_COVERAGE) $(PKG)

## coverage: unit plus binary statement coverage, fails below $(COVERAGE_MIN)%
coverage:
	rm -rf $(COVER_DIR) && mkdir -p $(COVER_DIR)/bin
	GOCOVERDIR=$(CURDIR)/$(COVER_DIR)/bin $(GO) test -count=1 $(PKG)
	$(GO) tool covdata textfmt -i=$(COVER_DIR)/bin -o $(COVER_DIR)/bin.txt
	$(GO) test -count=1 -coverprofile=$(COVER_DIR)/unit.txt ./...
	{ cat $(COVER_DIR)/bin.txt; tail -n +2 $(COVER_DIR)/unit.txt; } > $(COVER_DIR)/all.txt
	$(GO) run ./tools/guard coverage --profile $(COVER_DIR)/all.txt --min $(COVERAGE_MIN)

## guard: protected paths, tests only grow, no comments, no new t.Skip, compared against $(GUARD_BASE)
guard:
	$(GO) run ./tools/guard diff --base $(GUARD_BASE) $(GUARD_FLAGS)

## lint: run golangci-lint (includes the ruleguard rules in lint/rules.go)
lint:
	$(LINT) run ./...

## vet: run go vet
vet:
	$(GO) vet ./...

## fmt: format all Go sources (gofumpt + goimports via golangci-lint)
fmt:
	$(LINT) fmt ./...

## tidy: format, vet, then tidy go.mod / go.sum
tidy: fmt vet
	$(GO) mod tidy

## precommit: the fast gate, run before every commit
precommit: fmt vet lint guard
	$(GO) test -count=1 ./...

## fmt-check: fail if any file is not formatted, without rewriting it
fmt-check:
	@$(LINT) fmt --diff ./... || { echo "not formatted: run make fmt"; exit 1; }

## hook-checks: what the pre-commit hook runs after the guard built from main
hook-checks: fmt-check vet lint
	$(GO) test -count=1 ./...

## hooks: install the git hooks from $(HOOKS_REF) (owner only)
hooks:
	@for hook in pre-commit reference-transaction; do \
		git show $(HOOKS_REF):scripts/hooks/$$hook > "$$(git rev-parse --git-path hooks)/$$hook" && \
		chmod +x "$$(git rev-parse --git-path hooks)/$$hook" && echo "installed $$hook from $(HOOKS_REF)"; \
	done

## land: run the full gate on BRANCH in a temporary worktree, then fast-forward main (owner only, on main)
land:
	FACTORY_OWNER_OVERRIDE=$(OVERRIDE) scripts/land $(BRANCH)

## check: the decisive gate, a change is done only when this passes
check: fmt vet build lint guard test coverage mutate

## install: install the binary via go install (owner only, from main)
install:
	$(GO) install .

## clean: remove the built binary and coverage data
clean:
	rm -rf $(BINARY) $(COVER_DIR)
