APP_PORT ?= $(or $(shell grep -s '^APP_PORT=' .env | cut -d= -f2-),8080)
MONGO_CONTAINER = trackerbit-mongodb
MONGO_DATABASE = $(or $(shell grep -s '^MONGODB_DATABASE=' .env | cut -d= -f2-),trackerbit)
COMPOSE = docker compose

.env:
	cp .env.example .env
	@echo "Created .env from .env.example"

run: .env
	$(COMPOSE) up -d --build --wait
	@echo "API running on port $(APP_PORT). Logs: make logs | Stop: make stop"

stop:
	$(COMPOSE) down

restart: .env
	$(COMPOSE) up -d --build --force-recreate --wait api

logs:
	$(COMPOSE) logs -f api

databases: .env
	$(COMPOSE) up -d --wait mongodb redis

kill-server:
	@PID=$$(lsof -t -i:$(APP_PORT) -sTCP:LISTEN); \
	if [ -n "$$PID" ]; then \
		echo "Killing process on port $(APP_PORT): $$PID"; \
		kill $$PID; \
	else \
		echo "Port $(APP_PORT) is free."; \
	fi

api: databases kill-server
	@$(COMPOSE) stop api >/dev/null 2>&1 || true
	go run .

build:
	CGO_ENABLED=0 go build -o trackerbit-api .

check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "Run gofmt -w ."; exit 1; }
	go vet ./...

mongo-shell:
	docker exec -it $(MONGO_CONTAINER) mongosh $(MONGO_DATABASE)

frontend:
	cd frontend && npm install && npm run dev

web-build:
	cd frontend && npm ci && npm run build

mock-server:
	go run ./cmd/mockserver

seed: databases
	go run ./cmd/seed

api-mock: databases kill-server
	@$(COMPOSE) stop api >/dev/null 2>&1 || true
	MONGODB_DATABASE=trackerbit_mock CHECK_INTERVAL=off go run .

.PHONY: run stop restart logs databases kill-server api build check mongo-shell frontend web-build mock-server seed api-mock
