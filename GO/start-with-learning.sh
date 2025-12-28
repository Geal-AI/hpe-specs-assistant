#!/bin/bash
cd /home/hstadmin/geal

# 3 endpoints - one per GPU with qwen2.5:32b
export LLM_ENDPOINTS="http://localhost:11440/v1,http://localhost:11441/v1,http://localhost:11442/v1"
export LLM_MODEL="qwen2.5:32b"
export GEAL_LEARNING_FILE="learning-migrated.gealai"

nohup ./server -port 8088 >> server-with-learning.log 2>&1 &
echo $!
