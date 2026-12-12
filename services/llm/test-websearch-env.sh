#!/bin/bash
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "Testing Open WebUI web search configuration in $DIR..."

# Check .env.test fixture has web search settings (real .env stays untested and unread)
ENV_TEST="${NAL_LLM_ENV_TEST:-$DIR/.env.test}"
test -f "$ENV_TEST" || { echo "$ENV_TEST missing"; exit 1; }
grep -q "ENABLE_WEB_SEARCH=True" "$ENV_TEST" || { echo "ENABLE_WEB_SEARCH=True missing in .env.test"; exit 1; }
grep -q "WEB_SEARCH_ENGINE=searxng" "$ENV_TEST" || { echo "WEB_SEARCH_ENGINE=searxng missing in .env.test"; exit 1; }
grep -q "ENABLE_RAG_WEB_SEARCH=True" "$ENV_TEST" || { echo "ENABLE_RAG_WEB_SEARCH=True missing in .env.test"; exit 1; }
grep -q "RAG_WEB_SEARCH_ENGINE=searxng" "$ENV_TEST" || { echo "RAG_WEB_SEARCH_ENGINE=searxng missing in .env.test"; exit 1; }
grep -q "SEARXNG_QUERY_URL=http://searxng:8080/search?q=<query>" "$ENV_TEST" || { echo "SEARXNG_QUERY_URL missing in .env.test"; exit 1; }

# Check .env.example documents the keys
grep -q "ENABLE_RAG_WEB_SEARCH" "$DIR/.env.example" || { echo "ENABLE_RAG_WEB_SEARCH missing in .env.example"; exit 1; }
grep -q "RAG_WEB_SEARCH_ENGINE" "$DIR/.env.example" || { echo "RAG_WEB_SEARCH_ENGINE missing in .env.example"; exit 1; }
grep -q "SEARXNG_QUERY_URL" "$DIR/.env.example" || { echo "SEARXNG_QUERY_URL missing in .env.example"; exit 1; }

# Check docker-compose.yml defines them under environment
grep -q "ENABLE_RAG_WEB_SEARCH" "$DIR/docker-compose.yml" || { echo "ENABLE_RAG_WEB_SEARCH missing in docker-compose.yml"; exit 1; }
grep -q "RAG_WEB_SEARCH_ENGINE" "$DIR/docker-compose.yml" || { echo "RAG_WEB_SEARCH_ENGINE missing in docker-compose.yml"; exit 1; }
grep -q "SEARXNG_QUERY_URL" "$DIR/docker-compose.yml" || { echo "SEARXNG_QUERY_URL missing in docker-compose.yml"; exit 1; }

echo "Open WebUI web search test passed!"
