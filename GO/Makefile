# Geal.AI HPE Specs Assistant - Makefile
# ========================================

# Version info
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
BUILD_TIME := $(shell date -u '+%Y-%m-%d_%H:%M:%S')
GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")

# Go settings
GO := go
GOFLAGS := -trimpath
CGO_ENABLED := 0

# Output directories
BUILD_DIR := build
DIST_DIR := dist

# Binary names
SERVER_BIN := server
LICENSE_BIN := geal-license
PACK_BIN := geal-pack

# Master key (read from file or 1Password)
MASTER_KEY_FILE := master.key
MASTER_KEY ?= $(shell cat $(MASTER_KEY_FILE) 2>/dev/null)

# Ldflags for embedding
LDFLAGS := -s -w \
	-X 'hpe-specs/internal/license.EmbeddedMasterKey=$(MASTER_KEY)' \
	-X 'main.Version=$(VERSION)' \
	-X 'main.BuildTime=$(BUILD_TIME)' \
	-X 'main.GitCommit=$(GIT_COMMIT)'

# Platforms for cross-compilation
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

# ============================================================================
# Default target
# ============================================================================

.PHONY: all
all: build

# ============================================================================
# Development targets
# ============================================================================

.PHONY: build
build: build-server build-license build-pack ## Build all binaries for current platform

.PHONY: build-server
build-server: ## Build server for current platform
	$(GO) build $(GOFLAGS) -o $(SERVER_BIN) ./cmd/server/

.PHONY: build-license
build-license: ## Build license CLI for current platform
	$(GO) build $(GOFLAGS) -o $(LICENSE_BIN) ./cmd/geal-license/

.PHONY: build-pack
build-pack: ## Build pack CLI for current platform
	$(GO) build $(GOFLAGS) -o $(PACK_BIN) ./cmd/geal-pack/

.PHONY: run
run: build-server ## Build and run server locally
	./$(SERVER_BIN) -port 8088

.PHONY: test
test: ## Run tests
	$(GO) test -v ./...

.PHONY: clean
clean: ## Clean build artifacts
	rm -f $(SERVER_BIN) $(LICENSE_BIN) $(PACK_BIN)
	rm -rf $(BUILD_DIR) $(DIST_DIR)
	rm -f *.gealai

# ============================================================================
# Production targets (with embedded master key)
# ============================================================================

.PHONY: build-prod
build-prod: check-master-key ## Build production server with embedded master key
	@echo "Building production server with embedded master key..."
	CGO_ENABLED=$(CGO_ENABLED) $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" \
		-o $(BUILD_DIR)/$(SERVER_BIN) ./cmd/server/
	@echo "✓ Built $(BUILD_DIR)/$(SERVER_BIN)"

.PHONY: build-all-platforms
build-all-platforms: check-master-key $(BUILD_DIR) ## Build for all platforms
	@for platform in $(PLATFORMS); do \
		GOOS=$${platform%/*} GOARCH=$${platform#*/} \
		CGO_ENABLED=$(CGO_ENABLED) $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" \
			-o $(BUILD_DIR)/$(SERVER_BIN)-$${platform%/*}-$${platform#*/} ./cmd/server/; \
		echo "✓ Built $(BUILD_DIR)/$(SERVER_BIN)-$${platform%/*}-$${platform#*/}"; \
	done

.PHONY: build-linux
build-linux: check-master-key $(BUILD_DIR) ## Build for Linux amd64
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=amd64 \
		$(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" \
		-o $(BUILD_DIR)/$(SERVER_BIN)-linux-amd64 ./cmd/server/
	@echo "✓ Built $(BUILD_DIR)/$(SERVER_BIN)-linux-amd64"

# ============================================================================
# Distribution targets
# ============================================================================

.PHONY: dist
dist: build-linux create-dist-dir ## Create distribution package for deployment
	@echo "Creating distribution package..."
	@mkdir -p $(DIST_DIR)/hpe-specs-assistant
	@cp $(BUILD_DIR)/$(SERVER_BIN)-linux-amd64 $(DIST_DIR)/hpe-specs-assistant/server
	@cp hpe-proliant-gen12.gealkb $(DIST_DIR)/hpe-specs-assistant/ 2>/dev/null || echo "Warning: No .gealkb file found"
	@cp hpe-test.license $(DIST_DIR)/hpe-specs-assistant/ 2>/dev/null || echo "Warning: No .license file found"
	@echo '#!/bin/bash' > $(DIST_DIR)/hpe-specs-assistant/start.sh
	@echo 'cd "$$(dirname "$$0")"' >> $(DIST_DIR)/hpe-specs-assistant/start.sh
	@echo './server -port $${PORT:-8088}' >> $(DIST_DIR)/hpe-specs-assistant/start.sh
	@chmod +x $(DIST_DIR)/hpe-specs-assistant/start.sh
	@cd $(DIST_DIR) && tar -czf hpe-specs-assistant-$(VERSION).tar.gz hpe-specs-assistant
	@echo "✓ Created $(DIST_DIR)/hpe-specs-assistant-$(VERSION).tar.gz"

# ============================================================================
# License and knowledge pack management
# ============================================================================

.PHONY: init-license
init-license: build-license ## Initialize license system (creates master key in 1Password)
	./$(LICENSE_BIN) init

.PHONY: create-license
create-license: build-license ## Create a new license (interactive)
	@read -p "Customer name: " customer; \
	read -p "Products (comma-separated): " products; \
	read -p "Duration (e.g., 1y, 6m, 30d): " duration; \
	./$(LICENSE_BIN) create --customer "$$customer" --products "$$products" --duration "$$duration"

.PHONY: list-licenses
list-licenses: build-license ## List all licenses in 1Password
	./$(LICENSE_BIN) list

.PHONY: export-master-key
export-master-key: ## Export master key from 1Password to file
	@echo "Exporting master key from 1Password..."
	@op item get "Geal.AI Master Key" --vault "Geal.AI" --fields notesPlain > $(MASTER_KEY_FILE)
	@chmod 600 $(MASTER_KEY_FILE)
	@echo "✓ Master key exported to $(MASTER_KEY_FILE)"

.PHONY: migrate-knowledge
migrate-knowledge: build-pack ## Migrate SQLite learning.db to .gealkb format
	@if [ ! -f learning.db ]; then echo "Error: learning.db not found"; exit 1; fi
	./$(PACK_BIN) migrate --sqlite learning.db --license-file hpe-test.license \
		--name "HPE ProLiant Gen12" --output hpe-proliant-gen12.gealkb

.PHONY: inspect-pack
inspect-pack: build-pack ## Inspect a knowledge pack
	@if [ -z "$(FILE)" ]; then \
		echo "Usage: make inspect-pack FILE=path/to/file.gealkb"; \
		exit 1; \
	fi
	./$(PACK_BIN) inspect $(FILE) --license-file hpe-test.license

# ============================================================================
# Deployment targets
# ============================================================================

REMOTE_HOST ?= hstadmin@100.96.91.84
REMOTE_DIR ?= /home/hstadmin/geal

.PHONY: deploy
deploy: build-linux ## Deploy to remote server
	@echo "Deploying to $(REMOTE_HOST):$(REMOTE_DIR)..."
	scp $(BUILD_DIR)/$(SERVER_BIN)-linux-amd64 $(REMOTE_HOST):$(REMOTE_DIR)/server-new
	scp hpe-proliant-gen12.gealkb $(REMOTE_HOST):$(REMOTE_DIR)/ 2>/dev/null || true
	scp hpe-test.license $(REMOTE_HOST):$(REMOTE_DIR)/ 2>/dev/null || true
	ssh $(REMOTE_HOST) "cd $(REMOTE_DIR) && chmod +x server-new"
	@echo "✓ Deployed. Restart server with: make restart-remote"

.PHONY: restart-remote
restart-remote: ## Restart remote server
	ssh $(REMOTE_HOST) "cd $(REMOTE_DIR) && pkill -f 'server' || true; sleep 2; \
		mv server-new server 2>/dev/null || true; \
		nohup ./server -port 8088 > server.log 2>&1 & \
		sleep 2; tail -10 server.log"

.PHONY: logs-remote
logs-remote: ## Show remote server logs
	ssh $(REMOTE_HOST) "tail -50 $(REMOTE_DIR)/server.log"

.PHONY: test-remote
test-remote: ## Run test suite on remote server
	ssh $(REMOTE_HOST) "cd $(REMOTE_DIR) && python3 test_runner.py --concurrent 12"

# ============================================================================
# Helper targets
# ============================================================================

$(BUILD_DIR):
	@mkdir -p $(BUILD_DIR)

.PHONY: create-dist-dir
create-dist-dir:
	@mkdir -p $(DIST_DIR)

.PHONY: check-master-key
check-master-key:
	@if [ -z "$(MASTER_KEY)" ]; then \
		echo "Error: Master key not found."; \
		echo "Either:"; \
		echo "  1. Create $(MASTER_KEY_FILE) with: make export-master-key"; \
		echo "  2. Set MASTER_KEY environment variable"; \
		exit 1; \
	fi

.PHONY: help
help: ## Show this help
	@echo "Geal.AI HPE Specs Assistant"
	@echo "==========================="
	@echo ""
	@echo "Usage: make [target]"
	@echo ""
	@echo "Targets:"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'
	@echo ""
	@echo "Examples:"
	@echo "  make build          # Build for development"
	@echo "  make build-prod     # Build production with embedded key"
	@echo "  make deploy         # Deploy to remote server"
	@echo "  make dist           # Create distribution package"

# ============================================================================
# Docker targets
# ============================================================================

.PHONY: docker-build
docker-build: check-master-key ## Build Docker image
	@echo "Building Docker image..."
	docker build --build-arg MASTER_KEY="$(MASTER_KEY)" \
		-t ghcr.io/geal-ai/hpe-specs-assistant:latest \
		-f Dockerfile .
	@echo "✓ Docker image built: ghcr.io/geal-ai/hpe-specs-assistant:latest"

.PHONY: docker-deploy
docker-deploy: docker-build ## Build and deploy with local Ollama
	docker-compose -f docker-compose.deploy.yml up -d
	@echo "Waiting for services to start..."
	@sleep 5
	@echo "✓ Services started. Pulling Ollama model..."
	docker exec ollama ollama pull qwen3:32b || echo "Note: Ollama model will download in background"
	@echo ""
	@echo "✓ Deployment complete!"
	@echo "Access: http://localhost:8088"
	@echo "Logs: docker-compose -f docker-compose.deploy.yml logs -f"

.PHONY: docker-deploy-external
docker-deploy-external: docker-build ## Build and deploy with external LLM
	docker-compose -f docker-compose.external-llm.yml up -d
	@echo "✓ Deployed with external LLM"
	@echo "Access: http://localhost:8088"

.PHONY: docker-stop
docker-stop: ## Stop Docker containers
	docker-compose -f docker-compose.deploy.yml down 2>/dev/null || true
	docker-compose -f docker-compose.external-llm.yml down 2>/dev/null || true
	@echo "✓ Containers stopped"

.PHONY: docker-logs
docker-logs: ## Show Docker container logs
	docker-compose -f docker-compose.deploy.yml logs -f

.PHONY: docker-push
docker-push: check-master-key docker-build ## Build and push to registry
	@echo "Pushing to GitHub Container Registry..."
	docker push ghcr.io/geal-ai/hpe-specs-assistant:latest
	@echo "✓ Image pushed"

.PHONY: docker-test
docker-test: ## Test Docker container
	@echo "Testing health endpoint..."
	@curl -sf http://localhost:8088/ready | jq . || echo "Service not responding"
	@echo ""
	@echo "Testing query endpoint..."
	@curl -sf -X POST http://localhost:8088/api/v1/query \
		-H "Content-Type: application/json" \
		-d '{"question":"What is the DL380?"}' | jq -r '.answer' | head -5

.DEFAULT_GOAL := help
