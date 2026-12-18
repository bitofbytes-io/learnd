.DEFAULT_GOAL := help
.PHONY: help configure-image ensure-image-tag run dev build test docker-buildx tail-watch tail-prod migrate migrate-down migrate-status templ templ-watch check-templ lint vuln

# Include local.mk for local environment variables (API keys, DATABASE_URL, etc.)
-include local.mk

configure-image:
	$(eval SHORT_SHA := $(shell git rev-parse --short HEAD 2>/dev/null))
	$(eval REVISION ?= $(shell git rev-parse HEAD 2>/dev/null))
	$(eval TAG ?= $(if $(SHORT_SHA),$(SHORT_SHA),dev))
	$(eval VERSION ?= $(TAG))
	$(eval SOURCE_URL ?= https://github.com/bitofbytes-io/learnd)
	@true

ensure-image-tag: configure-image
	@test -n "$(strip $(SHORT_SHA))" || (echo "Unable to determine git short SHA. Commit your work before building images." >&2; exit 1)

# renovate: datasource=github-releases depName=golangci/golangci-lint
GOLANGCI_LINT_VERSION := v2.16.0

# renovate: datasource=go depName=golang.org/x/vuln
GOVULNCHECK_VERSION := v1.11.0

# Templ code generation
templ: ## Generate Go code from templ files
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/a-h/templ/cmd/templ@$$(go list -m -f '{{.Version}}' github.com/a-h/templ) generate

templ-watch: ## Watch templ files and regenerate on change
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/a-h/templ/cmd/templ@$$(go list -m -f '{{.Version}}' github.com/a-h/templ) generate --watch

check-templ: ## Fail on tracked or untracked generated template changes
	@sh scripts/check-templ.sh

# "run" only formats files in the active build, so "fmt --diff" checks every .go file, including other-OS ones.
lint: ## Run pinned golangci-lint (static analysis and gofmt)
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) fmt --diff
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run

vuln: ## Fail on reachable known vulnerabilities (pinned govulncheck)
	GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Local development
run: templ tail-prod ## Generate templ, build Tailwind, and run the app
	go run ./cmd/learnd

dev: ## Live-reload dev server (watches .go, .templ, .css, .sql files)
	air

build: templ tail-prod ## Generate templ, build Tailwind, and build production binary
	mkdir -p bin
	go build -o bin/learnd ./cmd/learnd

# Tailwind (using standalone CLI binary)
tail-watch: ## Build Tailwind in watch mode with the pinned CLI
	sh scripts/tailwind.sh -i ./tailwind/styles.css -o ./static/styles.css --watch

tail-prod: ## Build minified Tailwind output to static/styles.css
	sh scripts/tailwind.sh -i ./tailwind/styles.css -o ./static/styles.css --minify

# Database migrations
migrate: ## Apply database migrations
	goose -dir migrations postgres "$$DATABASE_URL" up

migrate-down: ## Roll back the last migration
	goose -dir migrations postgres "$$DATABASE_URL" down

migrate-status: ## Show migration status
	goose -dir migrations postgres "$$DATABASE_URL" status

# Testing
test: ## Run Go tests with the race detector
	go test -race -v ./...

# Docker (production)
# METADATA_FILE, when set, receives buildx's build metadata; CI reads the pushed digest from it.
docker-buildx: ensure-image-tag templ tail-prod ## Build and push multi-arch Docker image using buildx
	docker buildx build \
		--platform $(PLATFORMS) \
		--build-arg VERSION=$(VERSION) \
		--build-arg REVISION=$(REVISION) \
		--label org.opencontainers.image.source=$(SOURCE_URL) \
		--label org.opencontainers.image.revision=$(REVISION) \
		--label org.opencontainers.image.version=$(VERSION) \
		--label org.opencontainers.image.title=learnd \
		--label "org.opencontainers.image.description=Learnd web application" \
		--tag $(REGISTRY)/$(IMAGE_REPO):$(TAG) \
		--tag $(REGISTRY)/$(IMAGE_REPO):latest \
		$(if $(METADATA_FILE),--metadata-file "$(METADATA_FILE)") \
		--push \
		.

help: ## Show this help menu
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make <target>\n\nTargets:\n"} /^[a-zA-Z0-9_.-]+:.*##/ {printf "  %-20s %s\n", $$1, $$2} END {printf "\n"}' $(MAKEFILE_LIST)
