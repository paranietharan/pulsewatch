INFRA_SERVICES := postgres rabbitmq mailpit
APP_SERVICES := api scheduler probe-worker notification-service web

.PHONY: up-seed up-migrate up db-seed db down down-volumes

up-seed:
	docker compose up --build -d
	docker compose run --rm --no-deps migrator seed

up-migrate:
	docker compose up --build -d

up:
	docker compose up -d --wait $(INFRA_SERVICES)
	docker compose up --build -d --no-deps $(APP_SERVICES)

db-seed:
	docker compose up -d --wait $(INFRA_SERVICES)
	docker compose up --build --no-deps --exit-code-from migrator migrator
	docker compose run --rm --no-deps migrator seed

db:
	docker compose up -d --wait $(INFRA_SERVICES)

down:
	docker compose down

down-volumes:
	docker compose down -v
