MODULES := pkg/contracts pulse-watch-db pulsewatch-api pulsewatch-scheduler pulsewatch-probe-worker pulsewatch-notification-service
INFRA_SERVICES := postgres rabbitmq mailpit
APP_SERVICES := api scheduler probe-worker notification-service

.PHONY: help up up-migrate up-seed up-no-migrate infra infra-migrate infra-no-migrate down down-volumes migrate-up migrate-down migrate-status seed seed-docker lint build test test-short tidy

help:
	@echo "Available targets:"
	@echo "  up               Start all services and infra WITH DB migrations"
	@echo "  up-migrate       Alias for 'up' (all services + infra + DB migrations)"
	@echo "  up-seed          Start all services and infra WITH DB migrations and seed accounts"
	@echo "  up-no-migrate    Start all services and infra WITHOUT running DB migrations"
	@echo "  infra            Start infra only (postgres, rabbitmq, mailpit) WITHOUT DB migrations"
	@echo "  infra-no-migrate Alias for 'infra'"
	@echo "  infra-migrate    Start infra only and run DB migrations"
	@echo "  down             Stop and remove containers"
	@echo "  down-volumes     Stop and remove containers and volumes"
	@echo "  migrate-up       Apply pending migrations from host"
	@echo "  migrate-down     Roll back the last migration from host"
	@echo "  migrate-status   Print current migration version from host"
	@echo "  seed             Seed ADMIN and USER accounts from .env (host)"
	@echo "  seed-docker      Seed ADMIN and USER accounts from .env (via Docker container)"
	@echo "  lint             Check gofmt and run go vet across all modules"
	@echo "  build            Build all Go modules"
	@echo "  test             Run full test suite with -race"
	@echo "  test-short       Run unit tests only (-short -race)"
	@echo "  tidy             Tidy all go.mod files and sync go.work"

up: up-migrate

up-migrate:
	docker compose up --build -d

up-seed:
	docker compose up --build -d
	docker compose run --rm --no-deps migrator seed

up-no-migrate:
	docker compose up -d --wait $(INFRA_SERVICES)
	docker compose up --build -d --no-deps $(APP_SERVICES)

infra: infra-no-migrate

infra-no-migrate:
	docker compose up -d --wait $(INFRA_SERVICES)

infra-migrate:
	docker compose up -d --wait $(INFRA_SERVICES)
	docker compose up --build --no-deps --exit-code-from migrator migrator

down:
	docker compose down

down-volumes:
	docker compose down -v

migrate-up:
	go run ./pulse-watch-db up

migrate-down:
	go run ./pulse-watch-db down

migrate-status:
	go run ./pulse-watch-db status

seed:
	go run ./pulse-watch-db seed

seed-docker:
	docker compose run --rm --build --no-deps migrator seed

lint:
	@unformatted=$$(gofmt -l $(MODULES)); \
	if [ -n "$$unformatted" ]; then echo "Unformatted Go files:\n$$unformatted"; exit 1; fi
	go vet ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

build:
	@mkdir -p bin
	go build -o bin/ ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

test:
	go test -race -count=1 ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

test-short:
	go test -short -race -count=1 ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

tidy:
	@for m in $(MODULES); do (cd $$m && go mod tidy); done
	go work sync
