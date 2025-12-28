#!/bin/bash
# Deploy test suite and run tests on the HPE server
# Usage: ./deploy_and_test.sh [--quick] [--full] [--report-only]

set -e

SERVER="hstadmin@192.168.2.210"
REMOTE_DIR="/home/hstadmin/geal"
LOCAL_DIR="$(dirname "$0")"

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

echo -e "${GREEN}=== HPE Specs Test Suite Deployment ===${NC}"

# Check connectivity
echo -n "Checking server connectivity... "
if ! ssh -o ConnectTimeout=5 $SERVER "echo ok" 2>/dev/null; then
    echo -e "${RED}FAILED${NC}"
    echo "Cannot connect to $SERVER. Check network/VPN."
    exit 1
fi
echo -e "${GREEN}OK${NC}"

# Copy files
echo "Deploying files to server..."
scp "$LOCAL_DIR/test_questions.db" "$LOCAL_DIR/test_runner.py" "$SERVER:$REMOTE_DIR/"
echo -e "${GREEN}Files deployed.${NC}"

# Check if HPE Specs server is running
echo -n "Checking HPE Specs server... "
if ssh $SERVER "curl -s http://localhost:8080/health" 2>/dev/null | grep -q "ok"; then
    echo -e "${GREEN}Running${NC}"
else
    echo -e "${YELLOW}Not responding - attempting to start...${NC}"
    ssh $SERVER "cd $REMOTE_DIR && ./hpe-specs-linux-amd64 &" 2>/dev/null &
    sleep 5
fi

# Check if Ollama cluster is running
echo -n "Checking Ollama cluster... "
OLLAMA_COUNT=$(ssh $SERVER "pgrep -c ollama 2>/dev/null || echo 0")
if [ "$OLLAMA_COUNT" -gt 0 ]; then
    echo -e "${GREEN}$OLLAMA_COUNT instances running${NC}"
else
    echo -e "${YELLOW}Not running - starting cluster...${NC}"
    ssh $SERVER "$REMOTE_DIR/ollama-cluster.sh start"
    sleep 10
    ssh $SERVER "$REMOTE_DIR/ollama-cluster.sh warmup"
fi

# Run tests based on argument
case "${1:-quick}" in
    --quick)
        echo -e "\n${GREEN}=== Running Quick Test (20 questions) ===${NC}"
        ssh $SERVER "cd $REMOTE_DIR && python3 test_runner.py --limit 20 --concurrent 4"
        ;;
    --full)
        echo -e "\n${GREEN}=== Running Full Test Suite (252 questions) ===${NC}"
        ssh $SERVER "cd $REMOTE_DIR && python3 test_runner.py --concurrent 6"
        ;;
    --category)
        echo -e "\n${GREEN}=== Running Category Test: $2 ===${NC}"
        ssh $SERVER "cd $REMOTE_DIR && python3 test_runner.py --category $2 --concurrent 4"
        ;;
    --report-only)
        echo -e "\n${GREEN}=== Generating Report ===${NC}"
        ssh $SERVER "cd $REMOTE_DIR && python3 test_runner.py --report"
        ;;
    *)
        echo "Usage: $0 [--quick|--full|--category <name>|--report-only]"
        exit 1
        ;;
esac

echo -e "\n${GREEN}=== Done ===${NC}"
