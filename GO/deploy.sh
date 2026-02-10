#!/bin/bash
# HPE Specs Assistant - Deployment Script
set -e

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

echo -e "${GREEN}HPE Specs Assistant - Deployment${NC}"
echo "========================================"
echo ""

# Check for required files
echo "Checking required files..."
required_files=(
    "Dockerfile"
    "docker-compose.deploy.yml"
    "hpe-proliant-gen12.gealkb"
    "hpe-test.license"
    "learning-migrated.gealai"
    "master.key"
)

missing_files=()
for file in "${required_files[@]}"; do
    if [ ! -f "$file" ]; then
        missing_files+=("$file")
    fi
done

if [ ${#missing_files[@]} -ne 0 ]; then
    echo -e "${RED}Error: Missing required files:${NC}"
    printf '%s\n' "${missing_files[@]}"
    exit 1
fi
echo -e "${GREEN}✓ All required files present${NC}"
echo ""

# Read master key
if [ -f "master.key" ]; then
    export MASTER_KEY=$(cat master.key)
    echo -e "${GREEN}✓ Master key loaded${NC}"
else
    echo -e "${RED}Error: master.key not found${NC}"
    echo "Run: make export-master-key"
    exit 1
fi
echo ""

# Build Docker image
echo "Building Docker image..."
docker build \
    --build-arg MASTER_KEY="$MASTER_KEY" \
    -t ghcr.io/geal-ai/hpe-specs-assistant:latest \
    -f Dockerfile \
    .

if [ $? -eq 0 ]; then
    echo -e "${GREEN}✓ Docker image built successfully${NC}"
else
    echo -e "${RED}✗ Docker build failed${NC}"
    exit 1
fi
echo ""

# Deployment options
echo "Choose deployment option:"
echo "  1) Deploy with local Ollama (GPU recommended)"
echo "  2) Deploy with external LLM (OpenAI, remote Ollama, etc.)"
echo "  3) Just build (no deployment)"
echo ""
read -p "Enter choice [1-3]: " choice

case $choice in
    1)
        echo -e "${YELLOW}Deploying with local Ollama...${NC}"
        docker-compose -f docker-compose.deploy.yml up -d
        echo ""
        echo -e "${GREEN}✓ Deployment complete!${NC}"
        echo ""
        echo "Pulling Ollama model (this may take a while)..."
        docker exec ollama ollama pull qwen3:32b
        echo ""
        echo -e "${GREEN}Setup complete!${NC}"
        echo ""
        echo "Access the service at: http://localhost:8088"
        echo ""
        echo "Useful commands:"
        echo "  docker-compose -f docker-compose.deploy.yml logs -f"
        echo "  docker-compose -f docker-compose.deploy.yml ps"
        echo "  docker-compose -f docker-compose.deploy.yml down"
        ;;
    2)
        echo -e "${YELLOW}Deploying with external LLM...${NC}"
        echo ""
        if [ ! -f ".env" ]; then
            echo -e "${YELLOW}Warning: .env file not found. Using environment variables.${NC}"
            echo "Create .env file from .env.example for persistent config."
        fi
        docker-compose -f docker-compose.external-llm.yml up -d
        echo ""
        echo -e "${GREEN}✓ Deployment complete!${NC}"
        echo ""
        echo "Access the service at: http://localhost:8088"
        ;;
    3)
        echo -e "${GREEN}Build complete. Image ready for deployment.${NC}"
        echo ""
        echo "To push to registry:"
        echo "  docker push ghcr.io/geal-ai/hpe-specs-assistant:latest"
        ;;
    *)
        echo -e "${RED}Invalid choice${NC}"
        exit 1
        ;;
esac
