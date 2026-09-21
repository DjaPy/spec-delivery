GO ?= $(shell command -v go 2>/dev/null || command -v go1.27.0 2>/dev/null || echo go)
BIN := bin/sdd

export GOTOOLCHAIN ?= auto

export GOROOT := $(shell GOROOT= $(GO) env GOROOT)
export PATH := $(GOROOT)/bin:$(PATH)

.PHONY: build test lint fmt clean

build:
	$(GO) build -o $(BIN) ./cmd/sdd

test:
	$(GO) test ./...

lint:
	golangci-lint run ./...

fmt:
	$(GO) fmt ./...

clean:
	rm -rf bin
