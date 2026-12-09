BINARY  := allow-chained-allowlist
PKG     := .
GO      ?= go
LINT    := golangci-lint

FUZZTIME          ?= 30s
FUZZ_PARALLEL     ?= 8
MUTATION_WORKERS  ?= 4
MUTATION_EFFICACY ?= 93
MUTATION_COVERAGE ?= 97

.PHONY: all build test mutate lint vet fmt tidy check clean install coverage

all: build test

## build: compile the binary into ./$(BINARY)
build:
	$(GO) build -o $(BINARY) $(PKG)

## test: run the full test suite with the race detector, then fuzz the decision invariants for $(FUZZTIME)
test:
	$(GO) test -race -count=1 -v $(PKG)
	$(GO) test -count=1 -run '^$$' -fuzz=FuzzDecideInvariants -fuzztime=$(FUZZTIME) -parallel $(FUZZ_PARALLEL) $(PKG)

## mutate: mutation testing, fails below $(MUTATION_EFFICACY)% efficacy or $(MUTATION_COVERAGE)% mutant coverage
mutate:
	$(GO) tool gremlins unleash --timeout-coefficient 10 -S lt --workers $(MUTATION_WORKERS) --test-memory-limit 1G \
		--threshold-efficacy $(MUTATION_EFFICACY) --threshold-mcover $(MUTATION_COVERAGE) $(PKG)

## lint: run golangci-lint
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

## check: fmt, vet, build, test, then mutation testing
check: fmt vet build test mutate

## install: install the binary via go install
install:
	$(GO) install .

## clean: remove the built binary
clean:
	rm -f $(BINARY)

coverage:
	mkdir -p /tmp/cov && rm -rf /tmp/cov/*
	GOCOVERDIR=/tmp/cov go test -count=1 ./...
	go tool covdata percent -i=/tmp/cov
