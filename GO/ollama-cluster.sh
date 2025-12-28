#!/bin/bash
# Ollama Cluster Manager - Optimized for 1 instance per GPU with larger models

ACTION=${1:-status}
MODEL=${2:-qwen2.5:32b}
MODELS_PATH="/usr/share/ollama/.ollama/models"
BASE_PORT=11440

# Force 1 instance per GPU for quality models (32b+)
# This ensures dedicated GPU per user for consistent performance
INSTANCES_PER_GPU=1

# Get hardware info
get_gpu_count() {
    nvidia-smi --query-gpu=count --format=csv,noheader | head -1
}

get_gpu_memory_mb() {
    nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits | head -1
}

get_model_size_mb() {
    # Estimate model size based on name (conservative estimates including KV cache overhead)
    case "$1" in
        *70b*|*65b*) echo 45000 ;;
        *32b*|*30b*) echo 22000 ;;
        *14b*|*13b*) echo 12000 ;;
        *8b*|*7b*)   echo 8000 ;;
        *3b*|*4b*)   echo 5000 ;;
        *)           echo 8000 ;;  # default
    esac
}

build_instances() {
    local gpu_count=$(get_gpu_count)
    
    INSTANCES=()
    local port=$BASE_PORT
    for gpu in $(seq 0 $((gpu_count - 1))); do
        for i in $(seq 1 $INSTANCES_PER_GPU); do
            INSTANCES+=("$gpu:$port")
            port=$((port + 1))
        done
    done
}

start_instance() {
    local gpu=$1
    local port=$2
    
    echo "Starting Ollama on GPU $gpu, port $port..."
    CUDA_VISIBLE_DEVICES=$gpu \
    OLLAMA_HOST=0.0.0.0:$port \
    OLLAMA_MODELS=$MODELS_PATH \
    OLLAMA_NUM_PARALLEL=4 \
    OLLAMA_FLASH_ATTENTION=1 \
    OLLAMA_KV_CACHE_TYPE=q8_0 \
    OLLAMA_KEEP_ALIVE=24h \
    OLLAMA_ORIGINS="*" \
    nohup /usr/local/bin/ollama serve >> /tmp/ollama-$port.log 2>&1 &
    
    echo $! > /tmp/ollama-$port.pid
}

stop_all() {
    for pid_file in /tmp/ollama-*.pid; do
        [ -f "$pid_file" ] && kill $(cat "$pid_file") 2>/dev/null && rm -f "$pid_file"
    done
    pkill -f "ollama serve" 2>/dev/null
    echo "All instances stopped"
}

show_info() {
    local gpu_count=$(get_gpu_count)
    local total=$((gpu_count * INSTANCES_PER_GPU))
    local model_size=$(get_model_size_mb "$MODEL")
    local gpu_mem=$(get_gpu_memory_mb)
    
    echo "Hardware: $gpu_count GPUs x ${gpu_mem}MB each"
    echo "Model: $MODEL (~${model_size}MB)"
    echo "Config: $INSTANCES_PER_GPU instance per GPU = $total total instances"
    echo "Capacity: $((total * 4)) concurrent requests (NUM_PARALLEL=4)"
    echo "Ports: $BASE_PORT - $((BASE_PORT + total - 1))"
}

# Build instance list
build_instances

case $ACTION in
    start)
        echo "=== Ollama Cluster Start ==="
        show_info
        echo ""
        for inst in "${INSTANCES[@]}"; do
            IFS=: read -r gpu port <<< "$inst"
            start_instance $gpu $port
            sleep 0.5
        done
        echo ""
        echo "Waiting for instances..."
        sleep 3
        $0 status $MODEL
        ;;
    
    stop)
        stop_all
        ;;
    
    restart)
        $0 stop
        sleep 2
        $0 start $MODEL
        ;;
    
    status)
        echo "=== Cluster Status ==="
        show_info
        echo ""
        for inst in "${INSTANCES[@]}"; do
            IFS=: read -r gpu port <<< "$inst"
            if curl -s http://localhost:$port/ > /dev/null 2>&1; then
                echo "  GPU $gpu:$port - UP"
            else
                echo "  GPU $gpu:$port - DOWN"
            fi
        done
        echo ""
        nvidia-smi --query-gpu=index,memory.used,memory.total,utilization.gpu --format=csv,noheader
        ;;
    
    warmup)
        echo "Loading $MODEL on all instances..."
        for inst in "${INSTANCES[@]}"; do
            IFS=: read -r gpu port <<< "$inst"
            curl -s http://localhost:$port/api/generate \
                -d "{\"model\": \"$MODEL\", \"prompt\": \"Hi\", \"stream\": false}" > /dev/null &
        done
        wait
        echo "Done"
        $0 status $MODEL
        ;;
    
    endpoints)
        # Output endpoints for use by other services
        first=1
        for inst in "${INSTANCES[@]}"; do
            IFS=: read -r gpu port <<< "$inst"
            [ "$first" -eq 0 ] && echo -n ","
            echo -n "http://localhost:$port/v1"
            first=0
        done
        echo ""
        ;;
    
    info)
        show_info
        ;;
    
    *)
        echo "Usage: $0 {start|stop|restart|status|warmup|endpoints|info} [model]"
        echo "Default model: qwen2.5:32b"
        echo ""
        show_info
        ;;
esac
