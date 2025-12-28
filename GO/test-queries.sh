#!/bin/bash

# HPE Specs Assistant - Test Query Suite
# Tests both deterministic and LLM-requiring queries

API_URL="http://127.0.0.1:8080/v1/chat/completions"

query() {
    local q="$1"
    echo "## Query: $q"
    echo ""
    echo '```'
    curl -s "$API_URL" \
      -H "Content-Type: application/json" \
      -d "{\"model\": \"hpe-specs\", \"messages\": [{\"role\": \"user\", \"content\": \"$q\"}]}" \
      | jq -r '.choices[0].message.content' 2>/dev/null || echo "ERROR: Request failed"
    echo '```'
    echo ""
    echo "---"
    echo ""
}

echo "# HPE Specs Assistant - Test Results"
echo ""
echo "Generated: $(date)"
echo ""
echo "---"
echo ""

echo "# DETERMINISTIC QUERIES (Should work without LLM)"
echo ""

echo "## Category 1: SKU Lookups"
echo ""
query "What is SKU P71122-B21?"
query "Tell me about P49145-B21"
query "What is P74792-B21?"

echo "## Category 2: List Queries"
echo ""
query "What processors are supported on DL380 Gen12?"
query "List memory options for DL345"
query "What storage options are available for DL380?"
query "Show me the GPU options for DL380 Gen12"

echo "## Category 3: Specific Lookups"
echo ""
query "What heat sinks are available for DL380?"
query "What are the power supply options for DL345?"
query "List the networking options for DL380 Gen12"

echo "## Category 4: Configuration Rules"
echo ""
query "What are the processor configuration rules for DL380?"
query "What are the memory rules for DL345?"

echo "# QUERIES THAT MAY REQUIRE LLM"
echo ""
echo "(These test the boundaries of deterministic retrieval)"
echo ""

echo "## Category 5: Comparison Queries"
echo ""
query "Compare DL380 and DL345 processors"
query "What's the difference between DL380 and DL345 storage options?"

echo "## Category 6: Recommendation Queries"
echo ""
query "What processor should I use for a high-density workload?"
query "Which heat sink do I need for a 250W processor?"

echo "## Category 7: Complex/Ambiguous Queries"
echo ""
query "Can I use 6400MT/s memory with any processor?"
query "What cooling do I need if I select a 350W CPU with a full-length GPU?"
query "How much memory can I install in a DL380?"

echo "## Category 8: Edge Cases"
echo ""
query "What is the maximum TDP supported?"
query "Tell me about Sierra Forest processors"
query "What's the difference between E-Core and P-Core?"

