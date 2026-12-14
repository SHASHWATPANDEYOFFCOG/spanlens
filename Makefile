# Spanlens developer commands. Requires Docker with Compose v2, Go, Node.
# On Windows without make, run the commands shown in each target directly.

COMPOSE := docker compose -f deploy/compose/docker-compose.yml --env-file .env
PG_URL  ?= postgres://spanlens:$(POSTGRES_PASSWORD)@localhost:5432/spanlens?sslmode=disable

.PHONY: help up down logs migrate sqlc build test test-integration lint vuln web-install web-check demo demo-down demo-check loadgen bench

help: ## List targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

up: ## Start the full stack (builds images, runs migrations first)
	$(COMPOSE) up -d --build

down: ## Stop the stack (keeps volumes)
	$(COMPOSE) down

logs: ## Follow service logs
	$(COMPOSE) logs -f --tail=100

migrate: ## Run both migration sets as one-off containers
	$(COMPOSE) run --rm migrate-postgres
	$(COMPOSE) run --rm migrate-clickhouse

sqlc: ## Regenerate internal/pgstore from db/postgres/queries
	cd db/postgres && sqlc generate

build: ## Build the three binaries into ./bin
	CGO_ENABLED=0 go build -o bin/ ./cmd/...

test: ## Unit and golden-file tests with the race detector
	go test -race ./...

test-integration: ## Integration tests (testcontainers needs Docker; or set SPANLENS_TEST_DATABASE_URL)
	go test -race -tags integration -count=1 ./...

lint: ## golangci-lint and go vet
	go vet ./...
	golangci-lint run ./...

vuln: ## Known-vulnerability scan of Go dependencies
	govulncheck ./...

web-install: ## Install web dependencies
	cd apps/web && npm ci

web-check: ## Lint, type-check, unit-test and build the web app
	cd apps/web && npm run lint && npm run typecheck && npm test && npm run build

demo: ## Start the demo shop, its Collector and k6 traffic (compose profile "demo")
	$(COMPOSE) --profile demo up -d --build demo-collector demo-inventory demo-checkout demo-frontend-api demo-traffic

demo-down: ## Stop the demo shop
	$(COMPOSE) --profile demo stop demo-traffic demo-frontend-api demo-checkout demo-inventory demo-collector

demo-check: ## Lint and build the demo services (Go, Node syntax, Python import)
	cd demo/checkout && go vet ./... && go build -o /dev/null .
	cd demo/frontend-api && node --check server.cjs && node --check instrumentation.cjs
	cd demo/inventory && python -c "import ast,sys; ast.parse(open('app.py').read())"

# Load for a running stack (make up). Needs an ingest key from Settings > API keys.
RATE     ?= 100
DURATION ?= 60s
TELEMETRYGEN := ghcr.io/open-telemetry/opentelemetry-collector-contrib/telemetrygen:v0.167.0

loadgen: ## telemetrygen load on local ingest: 4 workers x RATE traces/s, 5 spans each
	@test -n "$(SPANLENS_INGEST_KEY)" || { echo "set SPANLENS_INGEST_KEY to an ingest key"; exit 1; }
	docker run --rm --network spanlens_default $(TELEMETRYGEN) traces \
		--otlp-endpoint ingest:4317 --otlp-insecure \
		--otlp-header 'Authorization="Bearer $(SPANLENS_INGEST_KEY)"' \
		--rate $(RATE) --duration $(DURATION) --workers 4 --child-spans 4

bench: ## Go micro-benchmarks; raw output goes to bench/results/
	mkdir -p bench/results
	go test -run '^$$' -bench . -benchmem -count 5 ./internal/sampler ./internal/traces \
		| tee bench/results/go-$$(date -u +%Y%m%dT%H%M%SZ).txt
