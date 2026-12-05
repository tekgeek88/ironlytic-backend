# ---------- Environment / DB ----------
# The Go API and database tools load their own files. Do not evaluate secrets
# as Make expressions or pass schema-owner credentials to the application.
ENV ?= development

MIGRATE_DIR := ./migrations

# ---------- Build ----------
APP_NAME := ironlytic-backend
GOOS         ?= $(shell go env GOOS)
GOARCH       ?= $(shell go env GOARCH)
CGO_ENABLED  ?= 0

VERSION  := $(shell git describe --tags --always --dirty)
COMMIT   := $(shell git rev-parse HEAD)
BUILDTIME := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

VERSION_PKG := github.com/tekgeek88/ironlytic-backend/version

LD_FLAGS := -X '$(VERSION_PKG).Version=$(VERSION)' \
            -X '$(VERSION_PKG).GitCommit=$(COMMIT)' \
            -X '$(VERSION_PKG).BuildTime=$(BUILDTIME)' \
            -X '$(VERSION_PKG).GoEnv=$(ENV)'

.PHONY: run dev debug build tidy fmt clean \
        db-configure db-provision db-grants migrate-up migrate-down migrate-new print-db-url seed truncate reset-db

run:
	@echo "Running $(APP_NAME) VERSION=$(VERSION) COMMIT=$(COMMIT) ENV=$(ENV)"
	@go run -ldflags "$(LD_FLAGS)" ./cmd/api

dev:
	@echo "Building $(APP_NAME) (local) VERSION=$(VERSION) COMMIT=$(COMMIT) ENV=$(ENV)"
	@go build -o $(APP_NAME) -ldflags "$(LD_FLAGS)" ./cmd/api

debug:
	@echo "Building $(APP_NAME) (debug) VERSION=$(VERSION) COMMIT=$(COMMIT) ENV=$(ENV)"
	@CGO_ENABLED=1 go build -gcflags="all=-N -l" -ldflags "$(LD_FLAGS)" -o $(APP_NAME)-debug ./cmd/api

build:
	@echo "Building $(APP_NAME) VERSION=$(VERSION) COMMIT=$(COMMIT) ENV=$(ENV)"
	@CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o $(APP_NAME) -ldflags "$(LD_FLAGS)" ./cmd/api

tidy:
	go mod tidy

fmt:
	go fmt ./...

clean:
	@rm -f $(APP_NAME) $(APP_NAME)-debug
	@rm -rf bin

# ---------- Migrations (requires migrate CLI) ----------
db-configure:
	@python3 scripts/database.py configure

db-provision:
	@python3 scripts/database.py provision

db-grants:
	@python3 scripts/database.py grants

migrate-up:
	@python3 scripts/database.py up

migrate-down:
	@python3 scripts/database.py down

migrate-new:
	@read -p "Enter migration name: " name; \
	migrate create -ext sql -dir $(MIGRATE_DIR) -seq $$name

print-db-url:
	@python3 scripts/database.py address

# ---------- Seed helpers ----------
seed:
	@python3 scripts/database.py seed

truncate:
	@python3 scripts/database.py truncate

reset-db: truncate seed
