.NOTPARALLEL:

HTTP_TESTENV := internal/testenv/http
COMPOSE := docker compose --project-directory . -f $(HTTP_TESTENV)/docker-compose.yaml

.PHONY: http-testenv-up http-testenv-down http-testenv-reset http-testenv-logs

http-testenv-up: http-testenv-migrate-up
	$(COMPOSE) up --build -d --wait source-http target-http

http-testenv-down:
	$(COMPOSE) down --rmi local

http-testenv-reset: http-testenv-down
	$(COMPOSE) run --rm --no-deps postgres find /var/lib/postgresql/data -mindepth 1 -delete
	$(MAKE) http-testenv-up

http-testenv-logs:
	$(COMPOSE) logs -f

DB_URL := postgres://postgres:demo@127.0.0.1:55432
SOURCE_URL := $(DB_URL)/source?sslmode=disable
TARGET_URL := $(DB_URL)/target?sslmode=disable

MIGRATIONS := $(HTTP_TESTENV)/migrations
GOOSE_CLUSTER := goose -dir $(MIGRATIONS)/cluster postgres '$(DB_URL)/postgres?sslmode=disable'
GOOSE_COMMON := goose -dir $(MIGRATIONS)/common -table goose_common_version postgres
GOOSE_SOURCE := goose -dir $(MIGRATIONS)/source -table goose_source_version postgres '$(SOURCE_URL)'

.PHONY: http-testenv-migrate-up http-testenv-migrate-down http-testenv-migrate-status

http-testenv-migrate-up:
	$(COMPOSE) up -d --wait postgres
	$(GOOSE_CLUSTER) up
	$(GOOSE_COMMON) '$(SOURCE_URL)' up
	$(GOOSE_COMMON) '$(TARGET_URL)' up
	$(GOOSE_SOURCE) up

http-testenv-migrate-down:
	$(GOOSE_SOURCE) reset
	$(GOOSE_COMMON) '$(SOURCE_URL)' reset
	$(GOOSE_COMMON) '$(TARGET_URL)' reset

http-testenv-migrate-status:
	$(GOOSE_CLUSTER) status
	$(GOOSE_COMMON) '$(SOURCE_URL)' status
	$(GOOSE_COMMON) '$(TARGET_URL)' status
	$(GOOSE_SOURCE) status

STORE_URL := $(DB_URL)/traces?sslmode=disable

.PHONY: http-testenv-collector

http-testenv-collector:
	go run ./collector/cmd run --source '$(SOURCE_URL)' --store '$(STORE_URL)' --idle-timeout 0

define run-http-tests
	@trap '$(MAKE) http-testenv-down || exit 1' EXIT; \
	$(MAKE) $(1)
endef

.PHONY: http-testenv-test-integration http-testenv-test-e2e

http-testenv-test-integration:
	$(call run-http-tests,http-testenv-run-integration)

http-testenv-test-e2e:
	$(call run-http-tests,http-testenv-run-e2e)

.PHONY: http-testenv-run-integration http-testenv-run-e2e

http-testenv-run-integration: http-testenv-up
	go test -tags=integration -v -count=1 ./$(HTTP_TESTENV)

http-testenv-run-e2e: http-testenv-up
	$(MAKE) http-testenv-migrate-down
	$(MAKE) http-testenv-migrate-up
	go test -tags=e2e -v -count=1 ./$(HTTP_TESTENV)

.PHONY: test test-all

test:
	go test ./...

test-all: test
	$(call run-http-tests,http-testenv-run-integration http-testenv-run-e2e)
