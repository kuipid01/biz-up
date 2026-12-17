AIR ?= air

.PHONY: run dev install-air install-goose build test db-up db-reset migrate migrate-down migrate-status migrate-validate seed

run: ## Run the API once
	go run ./cmd/api

dev: ## Run the API with automatic restarts on source changes
	$(AIR) -c .air.toml

install-air: ## Install Air for automatic restarts
	go install github.com/air-verse/air@latest

install-goose: ## Install the Goose CLI for migration validation
	go install github.com/pressly/goose/v3/cmd/goose@v3.27.1

build: ## Build the API binary
	go build -o bin/api ./cmd/api

test: ## Run all Go tests
	go test ./...

db-up: ## Start the project PostgreSQL database
	cd .. && docker compose up -d postgres
db-down: ## Stop the project PostgreSQL database
	cd .. && docker compose down -v

db-reset: ## Interactively reset all data in the project database
	../scripts/db-reset.sh

migrate: ## Apply pending Goose migrations
	go run ./cmd/migrate up

migrate-down: ## Roll back the latest Goose migration
	go run ./cmd/migrate down

migrate-status: ## Show Goose migration status
	go run ./cmd/migrate status

migrate-validate: ## Validate Goose migration files
	goose -dir migrations/sql validate

seed: ## Seed a merchant store with products, variants, customers, and orders
	go run ./cmd/seed -email kuipid01@gmail.com