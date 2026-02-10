#!/bin/bash
# Local development startup script for HPE Specs Assistant

cd "$(dirname "$0")"

# Configuration
export LLM_ENDPOINTS="http://localhost:11434/v1"
export LLM_MODEL="gemma3:1b"  # Fast local model (use qwen3:32b for better quality)
export GEAL_LEARNING_FILE="learning-migrated.gealai"

echo "Starting HPE Specs Assistant..."
echo "  Model: $LLM_MODEL"
echo "  Port: 8088"
echo "  Web UI: http://localhost:8088"
echo ""

# Start server
./server -port 8088
