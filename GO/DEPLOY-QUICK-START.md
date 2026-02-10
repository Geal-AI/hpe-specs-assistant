# HPE Specs Assistant - Quick Deployment Guide

## 🚀 Quick Start

### Option 1: Automated Deployment Script (Recommended)

```bash
./deploy.sh
```

Choose from:
1. Deploy with local Ollama (GPU recommended)
2. Deploy with external LLM (OpenAI, remote Ollama)
3. Just build image

### Option 2: Using Make Commands

```bash
# Deploy with local Ollama
make docker-deploy

# Deploy with external LLM
make docker-deploy-external

# Just build the image
make docker-build

# View logs
make docker-logs

# Stop all containers
make docker-stop
```

### Option 3: Using Docker Compose Directly

**With local Ollama:**
```bash
export MASTER_KEY=$(cat master.key)
docker-compose -f docker-compose.deploy.yml up -d
```

**With external LLM:**
```bash
export MASTER_KEY=$(cat master.key)
export LLM_ENDPOINTS="http://your-ollama:11434/v1"
export LLM_MODEL="qwen3:32b"
docker-compose -f docker-compose.external-llm.yml up -d
```

**Simple mode (use existing local Ollama):**
```bash
docker-compose -f docker-compose.simple.yml up -d
```

## 📦 What's Included

### Files Created

- **`Dockerfile`** - Multi-stage build with embedded data
- **`docker-compose.deploy.yml`** - Full stack with local Ollama
- **`docker-compose.external-llm.yml`** - HPE Specs only (external LLM)
- **`docker-compose.simple.yml`** - Minimal setup
- **`deploy.sh`** - Interactive deployment script
- **`.env.example`** - Environment configuration template
- **`DOCKER-DEPLOY.md`** - Comprehensive deployment guide

### What Gets Built Into Image

- Server binary (compiled for Linux)
- HPE ProLiant Gen12 knowledge pack (`hpe-proliant-gen12.gealkb`)
- License file (`hpe-test.license`)
- Learning data (`learning-migrated.gealai`)
- Embedded specs (DL380, DL345 markdown files)

## 🌐 Deployment Scenarios

### Scenario A: Single Server (Local Dev)

Use your local Ollama instance:

```bash
docker-compose -f docker-compose.simple.yml up -d
```

Access: http://localhost:8088

### Scenario B: Production Server with GPU

Deploy everything on server with GPU:

```bash
./deploy.sh
# Choose option 1
```

The script will:
- Build the image with embedded master key
- Start HPE Specs + Ollama containers
- Pull qwen3:32b model (20GB download)

### Scenario C: Multi-Server Setup

**GPU Server (Ollama):**
```bash
docker run -d \
  --name ollama \
  --gpus all \
  -p 11434:11434 \
  -v ollama_data:/root/.ollama \
  ollama/ollama:latest

docker exec ollama ollama pull qwen3:32b
```

**Application Server (HPE Specs):**
```bash
export MASTER_KEY=$(cat master.key)
export LLM_ENDPOINTS="http://gpu-server-ip:11434/v1"
docker-compose -f docker-compose.external-llm.yml up -d
```

### Scenario D: Use OpenAI

```bash
export MASTER_KEY=$(cat master.key)
export LLM_ENDPOINTS="https://api.openai.com/v1"
export LLM_MODEL="gpt-4"
export LLM_API_KEY="sk-your-key"

docker-compose -f docker-compose.external-llm.yml up -d
```

## 🧪 Testing Deployment

```bash
# Health check
curl http://localhost:8088/ready | jq .

# Test query
curl -X POST http://localhost:8088/api/v1/query \
  -H "Content-Type: application/json" \
  -d '{"question":"What processors are available for DL380?"}' | jq -r '.answer'

# Open web UI
open http://localhost:8088
```

## 📊 Monitoring

```bash
# View logs
docker-compose -f docker-compose.deploy.yml logs -f

# Check container status
docker-compose -f docker-compose.deploy.yml ps

# Resource usage
docker stats hpe-specs-assistant
```

## 🛑 Stopping Services

```bash
# Using make
make docker-stop

# Using docker-compose
docker-compose -f docker-compose.deploy.yml down

# Remove volumes too
docker-compose -f docker-compose.deploy.yml down -v
```

## 🌍 Remote Server Deployment

### Method 1: Build locally, deploy to registry

```bash
# Build and push
make docker-build
docker push ghcr.io/geal-ai/hpe-specs-assistant:latest

# On remote server
docker pull ghcr.io/geal-ai/hpe-specs-assistant:latest
docker run -d \
  --name hpe-specs \
  -p 8088:8088 \
  -e LLM_ENDPOINTS="http://your-ollama:11434/v1" \
  -e LLM_MODEL="qwen3:32b" \
  ghcr.io/geal-ai/hpe-specs-assistant:latest
```

### Method 2: SCP files and build remotely

```bash
# Package everything
tar czf hpe-specs-deploy.tar.gz \
  Dockerfile \
  docker-compose.*.yml \
  deploy.sh \
  go.mod go.sum \
  cmd/ internal/ pkg/ \
  hpe-proliant-gen12.gealkb \
  hpe-test.license \
  learning-migrated.gealai \
  master.key

# Copy to remote server
scp hpe-specs-deploy.tar.gz user@server:/opt/hpe-specs/

# On remote server
cd /opt/hpe-specs
tar xzf hpe-specs-deploy.tar.gz
./deploy.sh
```

## ⚙️ Configuration

### Environment Variables

Create `.env` file:
```bash
cp .env.example .env
nano .env
```

Set:
- `MASTER_KEY` - License master key (required for build)
- `LLM_ENDPOINTS` - LLM endpoint(s), comma-separated
- `LLM_MODEL` - Model name
- `LLM_API_KEY` - API key if using commercial LLM

### Using Smaller Models

For faster responses or limited resources:

```bash
# In .env or docker-compose.yml
LLM_MODEL=gemma3:1b      # Fastest, 815MB
LLM_MODEL=qwen3:7b       # Good balance
LLM_MODEL=qwen3:32b      # Best quality, 20GB
```

## 🔧 Troubleshooting

### Build fails with "master key not found"

```bash
# Export from 1Password
make export-master-key

# Or create manually
echo "your-key-here" > master.key
chmod 600 master.key
```

### Container can't connect to Ollama

Check:
1. Ollama is running: `curl http://localhost:11434/api/tags`
2. Network connectivity: `docker network ls`
3. Firewall rules if on different servers

### Out of memory

```bash
# Use smaller model
export LLM_MODEL="gemma3:1b"

# Or increase Docker memory limits
docker update --memory 2g hpe-specs-assistant
```

## 📚 Documentation

- **Full deployment guide**: `DOCKER-DEPLOY.md`
- **Local development**: `START-HERE.md`
- **API documentation**: `HPE-SPECS-ASSISTANT.md`

## 🎯 Next Steps

1. **Test locally**: `docker-compose -f docker-compose.simple.yml up -d`
2. **Verify works**: `curl http://localhost:8088/ready`
3. **Deploy to prod**: `./deploy.sh`
4. **Add TLS**: Set up nginx/Traefik reverse proxy
5. **Add auth**: Implement API key authentication (Issue #4)

## 💡 Tips

- Start with `docker-compose.simple.yml` to test quickly
- Use `gemma3:1b` for development (fast)
- Use `qwen3:32b` for production (better quality)
- Monitor logs: `docker logs -f hpe-specs-assistant`
- Resource limits prevent OOM: set in compose file
