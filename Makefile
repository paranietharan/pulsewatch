MODULES := pkg/contracts pulse-watch-db pulsewatch-api pulsewatch-scheduler pulsewatch-probe-worker pulsewatch-notification-service

.PHONY: up down infra migrate-up migrate-down migrate-status lint build test test-short tidy

up:
	docker compose up --build -d

down:
	docker compose down

infra:
	docker compose up -d --wait postgres rabbitmq mailpit

migrate-up:
	go run pulse-watch-db/main.go up

migrate-down:
	go run pulse-watch-db/main.go down

migrate-status:
	go run pulse-watch-db/main.go status

lint:
	@unformatted=$$(gofmt -l $(MODULES)); \
	if [ -n "$$unformatted" ]; then echo "Unformatted Go files:\n$$unformatted"; exit 1; fi
	go vet ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

build:
	go build ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

test:
	go test -race -count=1 ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

test-short:
	go test -short -race -count=1 ./pkg/contracts/... ./pulse-watch-db/... ./pulsewatch-api/... ./pulsewatch-scheduler/... ./pulsewatch-probe-worker/... ./pulsewatch-notification-service/...

tidy:
	@for m in $(MODULES); do (cd $$m && go mod tidy); done
	go work sync
