# HPE Specs Assistant - Session Start Guide

## Project Overview

RAG-based assistant for HPE ProLiant Gen12 server QuickSpecs. Users can ask questions about server configurations, SKUs, compatibility, and specifications.

## Quick Start

### For the Human

1. **Test the live server**: http://100.96.91.84:8088
2. **Check server status**: `curl http://100.96.91.84:8088/ready | jq`
3. **Review open issues**: `gh issue list` in the HPE repo

### For the AI

1. **Project location**: `/Users/mwhite42/Code/github/geal-ai/HPE/GO/`
2. **Remote server**: `hstadmin@100.96.91.84:/home/hstadmin/geal/`
3. **Build command**: `make build-linux`
4. **Deploy sequence**:
   ```bash
   make build-linux
   ssh hstadmin@100.96.91.84 "cd /home/hstadmin/geal && lsof -ti:8088 | xargs -r kill -9"
   scp build/server-linux-amd64 hstadmin@100.96.91.84:/home/hstadmin/geal/server
   ssh hstadmin@100.96.91.84 "cd /home/hstadmin/geal && nohup ./start-with-learning.sh > server.log 2>&1 &"
   ```

## Architecture

```
cmd/server/main.go          - HTTP server, handlers, LLM integration
internal/pipeline/
  analyzer.go               - Query analysis (models, categories, intent, SKU detection)
  retriever.go              - Document retrieval strategies
  prompts.go                - LLM prompt templates
internal/llm/
  openai_client.go          - OpenAI-compatible client with streaming
  config.go                 - LLM configuration
internal/docs/
  parser.go                 - Markdown document parser
  index.go                  - Document indexing and search
internal/embedded/
  web/index.html            - Web UI (single file)
  specs/*.md                - Embedded QuickSpecs documents
pkg/models/
  query.go                  - QueryAnalysis struct
  section.go                - Section, Document, Table structs
```

## Server Environment

- **Port**: 8088
- **LLM**: qwen2.5:32b via Ollama cluster
- **Ollama instances**: 3 GPUs on ports 11440, 11441, 11442
- **Load balancing**: Round-robin across Ollama instances

### Server Files
```
/home/hstadmin/geal/
├── server                    # Binary
├── start-with-learning.sh    # Startup script
├── ollama-cluster.sh         # Ollama management
├── learning-migrated.gealai  # Learning data
├── hpe-proliant-gen12.gealkb # Knowledge pack
├── hpe-test.license          # License file
└── test_questions.db         # Test data
```

## Current State (Dec 28, 2025)

### Working Features
- True LLM streaming (token-by-token)
- Web UI with chat, sidebar, session management
- SKU list detection (`WantsSKUList` flag)
- Table-based retrieval for SKU queries
- Model detection (DL380, DL345, shorthand like "380")
- Category classification (processor, memory, storage, etc.)

### Open Issues
1. **#1** - New Chat button placement (upper right when sidebar collapsed)
2. **#2** - Add more server models (DL360, DL385, ML350)
3. **#3** - Vague SKU queries return incomplete results
4. **#4** - Add authentication for production

## Testing

### API Query
```bash
curl -s -X POST "http://100.96.91.84:8088/api/v1/query" \
  -H "Content-Type: application/json" \
  -d '{"question":"list processor SKUs for DL380"}' | jq .
```

### Streaming Chat
```bash
curl -N -X POST "http://100.96.91.84:8088/api/v1/chat" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"What memory is supported?"}]}'
```

### Check Server Health
```bash
curl -s http://100.96.91.84:8088/ready | jq .
```

## Key Code Patterns

### Adding SKU Detection Logic
See `internal/pipeline/analyzer.go:367-383` for `detectSKUListIntent()`

### Adding Retrieval Strategies
See `internal/pipeline/retriever.go:256-358` for `retrieveSKUSections()`

### Modifying Web UI
Edit `internal/embedded/web/index.html` (single-file app)

### Adding LLM Streaming
See `internal/llm/openai_client.go:CompleteStream()` and `cmd/server/main.go:handleChat()`

## Suggested Next Tasks

1. **Improve vague query handling** (Issue #3)
   - When user asks "list all SKUs", return a category index instead
   - Guide user to specify category: "Available categories: Processor, Memory, Storage..."

2. **Add more server models** (Issue #2)
   - Get QuickSpecs PDFs
   - Convert to markdown
   - Add to `internal/embedded/specs/`

3. **UI polish** (Issue #1)
   - Rethink sidebar collapse behavior
   - Consider keeping thin sidebar strip visible

4. **Production hardening** (Issue #4)
   - Add API key authentication
   - Add rate limiting
