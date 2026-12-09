BINARY  := allow-chained-allowlist
PKG     := .
GO      ?= go
LINT    := golangci-lint

FUZZTIME ?= 30s

.PHONY: all build test lint vet fmt tidy clean install

all: build test

## build: compile the binary into ./$(BINARY)
build:
	$(GO) build -o $(BINARY) $(PKG)

## test: run the full test suite with the race detector, then fuzz the decision invariants for $(FUZZTIME)
test:
	$(GO) test -race -count=1 -v -fuzz=FuzzDecideInvariants -fuzztime=$(FUZZTIME) $(PKG)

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

## check: lint, fmt, vet, build, then test
check: fmt vet build test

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
