GO_VERSION := $(shell awk '$$1 == "go" {print $$2; exit}' go.mod)
GO ?= $(shell command -v go$(GO_VERSION) 2>/dev/null || command -v go 2>/dev/null || echo go)
BIN := bin/sdd
PKG ?= ./...
TESTFLAGS ?=
COVERPROFILE := coverage.out

export GOTOOLCHAIN ?= auto

export GOROOT := $(shell GOROOT= $(GO) env GOROOT)
export PATH := $(GOROOT)/bin:$(PATH)

.DEFAULT_GOAL := help

.PHONY: help build build-fake-agent test test-coverage lint lint-specs fmt check-dependencies vuln update-dependencies all-check clean

help: ## Список целей
	@grep -E '^[a-zA-Z_%-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-22s %s\n", $$1, $$2}'

build: ## Собрать bin/sdd
	$(GO) build -o $(BIN) ./cmd/sdd

build-fake-agent: ## Собрать проверочного исполнителя без модели
	$(GO) build -o bin/sdd-fake-agent ./cmd/sdd-fake-agent

test: build build-fake-agent ## Тесты (PKG, TESTFLAGS переопределяются)
	$(GO) test -v $(TESTFLAGS) $(PKG)

test-coverage: build build-fake-agent ## Тесты с -race и покрытием
	@echo "=== Run tests ==="
	$(GO) test -race -coverprofile=$(COVERPROFILE) $(PKG)
	$(GO) tool cover -func=$(COVERPROFILE)
	@echo "=== Test success ==="

lint: ## Проверка без правок: go vet + golangci-lint (линтеры и форматтеры)
	@echo "=== Run linters ==="
	$(GO) vet ./...
	golangci-lint run ./...
	@echo "=== Linters success ==="

lint-specs: build ## Форма артефактов change'ей (sdd lint --strict)
	@echo "=== Run sdd lint ==="
	$(BIN) lint --strict
	@echo "=== Artifacts success ==="

fmt: ## Отформатировать код (единственная цель, которая правит файлы)
	golangci-lint fmt ./...

check-dependencies: ## Проверка без правок: go.mod приведён в порядок, модули целы
	@echo "=== Run check dependencies ==="
	$(GO) mod verify
	$(GO) mod tidy -diff
	$(GO) build ./...
	@echo "=== Check dependencies success ==="

vuln: ## Известные уязвимости в зависимостях
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

update-dependencies: ## Сбросить кэш сборки и обновить go.sum
	$(GO) clean -cache
	$(GO) mod verify
	$(GO) mod tidy

all-check: check-dependencies lint lint-specs test-coverage vuln ## Полная проверка перед релизом

clean: ## Удалить артефакты сборки
	rm -rf bin $(COVERPROFILE)

# Git tags are the sole source of release versions. Before bumping or releasing,
# move the [Unreleased] entries in CHANGELOG.md to [X.Y.Z] - YYYY-MM-DD and commit.
define next_version
$$(git describe --tags --abbrev=0 2>/dev/null | sed 's/^v//' | grep . || echo 0.0.0) | \
	awk -F. -v part=$(1) '{ \
		if (part == "major") printf "%d.0.0", $$1 + 1; \
		else if (part == "minor") printf "%d.%d.0", $$1, $$2 + 1; \
		else printf "%d.%d.%d", $$1, $$2, $$3 + 1 }'
endef

bump-%: all-check ## Создать локальный тег (bump-patch|minor|major)
	@case "$*" in patch|minor|major) ;; *) echo "Use: bump-patch, bump-minor or bump-major"; exit 1;; esac
	@v=$$(echo $(call next_version,$*)); \
		git tag "v$$v" && echo "✓ Git tag v$$v created" && echo "To push, run: git push --tags"

release-%: all-check ## Создать тег и запушить (release-patch|minor|major)
	@case "$*" in patch|minor|major) ;; *) echo "Use: release-patch, release-minor or release-major"; exit 1;; esac
	@v=$$(echo $(call next_version,$*)); \
		git tag "v$$v" && git push && git push --tags && echo "✓ Version $$v released and pushed"
