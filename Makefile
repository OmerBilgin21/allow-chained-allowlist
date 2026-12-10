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
	hooks verify spec approve land specs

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
## specs: every spec directory has the required files and format
specs:
	$(GO) run ./tools/guard spec specs/*/

precommit: fmt vet lint guard specs
	$(GO) test -count=1 ./...

## fmt-check: fail if any file is not formatted, without rewriting it
fmt-check:
	@$(LINT) fmt --diff ./... || { echo "not formatted: run make fmt"; exit 1; }

## hook-checks: what the pre-commit hook runs after the guard built from main
hook-checks: fmt-check vet lint specs
	$(GO) test -count=1 ./...

## hooks: install the git hooks from $(HOOKS_REF) (owner only)
hooks:
	@for hook in pre-commit reference-transaction; do \
		git show $(HOOKS_REF):scripts/hooks/$$hook > "$$(git rev-parse --git-path hooks)/$$hook" && \
		chmod +x "$$(git rev-parse --git-path hooks)/$$hook" && echo "installed $$hook from $(HOOKS_REF)"; \
	done

## verify: guard from main + make check on BRANCH in a temporary worktree
verify:
	@script=$$(mktemp) && git show main:scripts/verify > "$$script" && \
		FACTORY_OWNER_OVERRIDE=$(OVERRIDE) bash "$$script" $(BRANCH); status=$$?; rm -f "$$script"; exit $$status

## spec: on main, turn the drafted specs/NAME into branch agent/NAME with the spec committed and approved (owner only)
spec:
	@test -n "$(NAME)" || { echo "usage: make spec NAME=<id>-<slug>"; exit 1; }
	@test "$$(git branch --show-current)" = main || { echo "spec: run this on main"; exit 1; }
	@test -d specs/$(NAME) || { echo "spec: specs/$(NAME) does not exist"; exit 1; }
	@test -z "$$(git status --porcelain -- ':!specs/$(NAME)')" || \
		{ echo "spec: uncommitted changes outside specs/$(NAME), commit or stash them first"; exit 1; }
	$(GO) run ./tools/guard spec specs/$(NAME)
	git switch -c agent/$(NAME)
	git add specs/$(NAME)
	FACTORY_OWNER=1 git commit --quiet -m "spec $(NAME)"
	FACTORY_OWNER=1 git update-ref refs/factory/specs/agent/$(NAME) HEAD
	@echo "spec $(NAME) approved on agent/$(NAME). Start an implementer here: implement spec $(NAME)"

## approve: mark the spec committed at HEAD as approved for the current branch (owner only)
approve:
	FACTORY_OWNER=1 git update-ref refs/factory/specs/$$(git branch --show-current) HEAD
	@echo "approved specs/ and research/ at $$(git rev-parse --short HEAD) for $$(git branch --show-current)"

## land: fast-forward main to BRANCH, runs no checks (owner only, on main)
land:
	@script=$$(mktemp) && git show main:scripts/land > "$$script" && \
		bash "$$script" $(BRANCH); status=$$?; rm -f "$$script"; exit $$status

## check: the decisive gate, a change is done only when this passes
check: fmt vet build lint guard specs test coverage mutate

## install: install the binary via go install (owner only, from main)
install:
	$(GO) install .

## clean: remove the built binary and coverage data
clean:
	rm -rf $(BINARY) $(COVER_DIR)
