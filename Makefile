GO ?= go
POSTGRES_PORT ?= 5432
DATABASE_URL ?= postgres://nexo:nexo@localhost:$(POSTGRES_PORT)/nexo?sslmode=disable
COMPOSE ?= docker compose

.PHONY: up down logs run worker simulator migrate fmt fmt-check vet test test-race lint vulncheck verify bench profile

up:
	$(COMPOSE) up -d postgres

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f postgres

run:
	NEXO_DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/api

worker:
	NEXO_DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/worker

simulator:
	NEXO_DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/provider-simulator

migrate:
	goose -dir migrations postgres "$(DATABASE_URL)" up

fmt:
	gofmt -w .

fmt-check:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

lint:
	golangci-lint run

vulncheck:
	govulncheck ./...

verify: fmt-check vet test-race lint vulncheck

bench:
	scripts/bench.sh baseline

profile:
	scripts/profile.sh
