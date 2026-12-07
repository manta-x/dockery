# Build and run Dockery as one native executable. Compose uses the same executable.
PNPM ?= npx --yes pnpm@9
APP_VERSION ?= $(shell git describe --tags --always)
COMPOSE_DEV := docker compose -f docker-compose.dev.yaml

.PHONY: build web run dev dev-logs dev-down dev-reset help

# Build the web bundle and link it with the API and Registry.
build: web
	mkdir -p bin
	CGO_ENABLED=0 go -C apps/api build -mod=readonly -tags dockery_ui -ldflags "-s -w -X main.Version=$(APP_VERSION)" -o ../../bin/dockery ./cmd/api

# Build UI assets for go:embed.
web:
	$(PNPM) --dir apps/web-ui install --frozen-lockfile
	APP_VERSION="$(APP_VERSION)" $(PNPM) --dir apps/web-ui run build --outDir ../api/internal/web/dist --emptyOutDir

# Build and run the native executable in the foreground.
run: build
	./bin/dockery

# Build and start the container on port 2050.
dev:
	DOCKERY_ADMIN_PASSWORD="$${DOCKERY_ADMIN_PASSWORD:-changeme}" $(COMPOSE_DEV) up --build -d

# Follow logs of the running development container.
dev-logs:
	$(COMPOSE_DEV) logs -f

# Stop the development container and keep data.
dev-down:
	$(COMPOSE_DEV) down

# Stop the development container and wipe its volume.
dev-reset:
	$(COMPOSE_DEV) down -v

# show help
help:
	@echo ''
	@echo 'Usage:'
	@echo ' make [target]'
	@echo ''
	@echo 'Targets:'
	@awk '/^[a-zA-Z\-\_0-9]+:/ { \
	helpMessage = match(lastLine, /^# (.*)/); \
		if (helpMessage) { \
			helpCommand = substr($$1, 0, index($$1, ":")); \
			helpMessage = substr(lastLine, RSTART + 2, RLENGTH); \
			printf "\033[36m%-22s\033[0m %s\n", helpCommand,helpMessage; \
		} \
	} \
	{ lastLine = $$0 }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
