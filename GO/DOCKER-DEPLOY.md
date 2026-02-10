# HPE Specs Assistant - Docker Deployment Guide

## Quick Start

### Prerequisites

- Docker 24.0+ with Docker Compose
- (Optional) NVIDIA GPU with docker-nvidia runtime for local LLM
- Master key for license verification

### 1. Prepare Environment

```bash
# Copy environment template
cp .env.example .env

# Edit .env and set your configuration
nano .env
```

### 2. Export Master Key

```bash
# If you have access to 1Password
make export-master-key

# Or manually create master.key with your key
echo "your-master-key-here" > master.key
chmod 600 master.key
```

### 3. Deploy

**Option A: Automated deployment**
```bash
chmod +x deploy.sh
./deploy.sh
```

**Option B: Manual deployment**

With local Ollama:
```bash
export MASTER_KEY=$(cat master.key)
docker-compose -f docker-compose.deploy.yml up -d
docker exec ollama ollama pull qwen3:32b
```

With external LLM:
```bash
export MASTER_KEY=$(cat master.key)
docker-compose -f docker-compose.external-llm.yml up -d
```

### 4. Verify

```bash
# Check health
curl http://localhost:8088/ready | jq .

# Test query
curl -X POST http://localhost:8088/api/v1/query \
  -H "Content-Type: application/json" \
  -d '{"question":"What processors are available for DL380?"}' | jq .

# Open web UI
open http://localhost:8088
```

## Deployment Scenarios

### Scenario 1: Single Server with GPU

Deploy everything on one server with Ollama and GPU support.

```bash
# docker-compose.deploy.yml
docker-compose -f docker-compose.deploy.yml up -d
```

**Requirements:**
- NVIDIA GPU with 16GB+ VRAM (for qwen3:32b)
- nvidia-docker runtime installed

### Scenario 2: External LLM Service

Use OpenAI, Azure OpenAI, or remote Ollama server.

```bash
# Set environment variables
export LLM_ENDPOINTS="https://api.openai.com/v1"
export LLM_MODEL="gpt-4"
export LLM_API_KEY="sk-your-key-here"
export MASTER_KEY=$(cat master.key)

# Deploy
docker-compose -f docker-compose.external-llm.yml up -d
```

### Scenario 3: Distributed Setup

Run HPE Specs on one server, Ollama on another.

**Server 1 (Ollama with GPU):**
```bash
docker run -d \
  --name ollama \
  --gpus all \
  -p 11434:11434 \
  -v ollama_data:/root/.ollama \
  ollama/ollama:latest

docker exec ollama ollama pull qwen3:32b
```

**Server 2 (HPE Specs):**
```bash
export LLM_ENDPOINTS="http://server1-ip:11434/v1"
export LLM_MODEL="qwen3:32b"
export MASTER_KEY=$(cat master.key)

docker-compose -f docker-compose.external-llm.yml up -d
```

### Scenario 4: Load Balanced Ollama Cluster

Multiple Ollama instances for high availability.

```bash
# In .env or environment
export LLM_ENDPOINTS="http://ollama1:11434/v1,http://ollama2:11434/v1,http://ollama3:11434/v1"
export LLM_MODEL="qwen3:32b"

docker-compose -f docker-compose.external-llm.yml up -d
```

## Container Registry

### Push to GitHub Container Registry

```bash
# Login
echo $GITHUB_TOKEN | docker login ghcr.io -u geal-ai --password-stdin

# Build and push
export MASTER_KEY=$(cat master.key)
docker build --build-arg MASTER_KEY="$MASTER_KEY" -t ghcr.io/geal-ai/hpe-specs-assistant:latest .
docker push ghcr.io/geal-ai/hpe-specs-assistant:latest

# Tag version
docker tag ghcr.io/geal-ai/hpe-specs-assistant:latest ghcr.io/geal-ai/hpe-specs-assistant:v1.0.0
docker push ghcr.io/geal-ai/hpe-specs-assistant:v1.0.0
```

### Pull and Deploy from Registry

```bash
# On remote server
docker pull ghcr.io/geal-ai/hpe-specs-assistant:latest

# Run with external LLM
docker run -d \
  --name hpe-specs \
  -p 8088:8088 \
  -e LLM_ENDPOINTS="http://your-ollama:11434/v1" \
  -e LLM_MODEL="qwen3:32b" \
  ghcr.io/geal-ai/hpe-specs-assistant:latest
```

## Production Deployment

### Security Considerations

1. **API Key Authentication**: Add API key authentication (Issue #4)
2. **TLS/HTTPS**: Use reverse proxy (nginx, Traefik) for HTTPS
3. **Network Isolation**: Use Docker networks to isolate services
4. **Resource Limits**: Set memory/CPU limits in compose file

### Reverse Proxy Example (nginx)

```nginx
server {
    listen 443 ssl;
    server_name hpe-specs.yourdomain.com;

    ssl_certificate /etc/ssl/certs/cert.pem;
    ssl_certificate_key /etc/ssl/private/key.pem;

    location / {
        proxy_pass http://localhost:8088;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection 'upgrade';
        proxy_set_header Host $host;
        proxy_cache_bypass $http_upgrade;
    }
}
```

### Monitoring

```bash
# View logs
docker-compose -f docker-compose.deploy.yml logs -f

# Check resource usage
docker stats hpe-specs-assistant

# Health check
curl http://localhost:8088/ready
```

### Backup

```bash
# Backup learning data (if modified)
docker cp hpe-specs-assistant:/app/learning-migrated.gealai ./backup/

# Backup volumes
docker run --rm \
  -v hpe-specs_data:/data \
  -v $(pwd)/backup:/backup \
  alpine tar czf /backup/hpe-specs-data.tar.gz /data
```

## Troubleshooting

### Container won't start

```bash
# Check logs
docker logs hpe-specs-assistant

# Common issues:
# - Missing master key: Set MASTER_KEY env var
# - Invalid license: Check license file
# - LLM endpoint unreachable: Verify network connectivity
```

### Ollama model not loading

```bash
# Pull model manually
docker exec ollama ollama pull qwen3:32b

# Check available models
docker exec ollama ollama list

# Check Ollama logs
docker logs ollama
```

### Out of memory

```bash
# Use smaller model
export LLM_MODEL="gemma3:1b"

# Or increase container memory limit in compose file
deploy:
  resources:
    limits:
      memory: 1G
```

## Environment Variables Reference

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| `MASTER_KEY` | Master key for license verification | - | Yes (build) |
| `LLM_ENDPOINTS` | Comma-separated LLM endpoint URLs | `http://ollama:11434/v1` | Yes |
| `LLM_MODEL` | Model name | `qwen3:32b` | Yes |
| `LLM_API_KEY` | API key for external LLM | - | No |
| `GEAL_LEARNING_FILE` | Learning data filename | `learning-migrated.gealai` | No |
| `PORT` | Server port | `8088` | No |

## Files Included in Container

- `/app/server` - Server binary
- `/app/hpe-proliant-gen12.gealkb` - Knowledge pack
- `/app/hpe-test.license` - License file
- `/app/learning-migrated.gealai` - Learning data
- Embedded specs (DL380, DL345 markdown files)

## Support

For issues and questions:
- GitHub Issues: https://github.com/geal-ai/HPE/issues
- Check logs: `docker logs hpe-specs-assistant`
- Verify health: `curl http://localhost:8088/ready`
