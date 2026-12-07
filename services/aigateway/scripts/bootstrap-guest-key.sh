#!/bin/bash
set -euo pipefail

# Bootstrap restricted Guest API Key for AI Gateway
# Generates sk-openwebui-guest using LITELLM_MASTER_KEY via POST /key/generate.

GATEWAY_URL="${GATEWAY_URL:-http://127.0.0.1:4000}"
LITELLM_MASTER_KEY="${LITELLM_MASTER_KEY:-sk-master-change-me}"
KEY="${KEY:-sk-openwebui-guest}"
KEY_ALIAS="${KEY_ALIAS:-openwebui-guest}"
RPM_LIMIT="${RPM_LIMIT:-30}"
TPM_LIMIT="${TPM_LIMIT:-60000}"
MAX_BUDGET="${MAX_BUDGET:-5.0}"
BUDGET_DURATION="${BUDGET_DURATION:-3h}"
DRY_RUN=false
VERBOSE=false

log_info() {
    if [ "$VERBOSE" = true ]; then
        echo "[INFO] $*" >&2
    fi
}

log_error() {
    echo "[ERROR] $*" >&2
}

usage() {
    cat <<EOF
Usage: $(basename "$0") [OPTIONS]

Bootstrap a restricted guest API key in AI Gateway for Open WebUI Guest Mode.

Options:
  -u, --gateway-url URL     AI Gateway base URL (default: http://127.0.0.1:4000)
  -k, --master-key KEY      LiteLLM master key (default: sk-master-change-me)
      --key KEY             Key token to generate (default: sk-openwebui-guest)
      --key-alias ALIAS     Key alias/name (default: openwebui-guest)
      --rpm-limit INT       Requests per minute limit (default: 30)
      --tpm-limit INT       Tokens per minute limit (default: 60000)
      --max-budget FLOAT    Max budget in USD (default: 5.0)
      --budget-duration STR Budget duration (default: 3h)
      --dry-run             Validate payload without sending request
  -v, --verbose             Enable verbose logging
  -h, --help                Show this help message
EOF
    exit 0
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        -u|--gateway-url) GATEWAY_URL="$2"; shift 2 ;;
        --gateway-url=*) GATEWAY_URL="${1#*=}"; shift ;;
        -k|--master-key) LITELLM_MASTER_KEY="$2"; shift 2 ;;
        --master-key=*) LITELLM_MASTER_KEY="${1#*=}"; shift ;;
        --key) KEY="$2"; shift 2 ;;
        --key=*) KEY="${1#*=}"; shift ;;
        --key-alias) KEY_ALIAS="$2"; shift 2 ;;
        --key-alias=*) KEY_ALIAS="${1#*=}"; shift ;;
        --rpm-limit) RPM_LIMIT="$2"; shift 2 ;;
        --rpm-limit=*) RPM_LIMIT="${1#*=}"; shift ;;
        --tpm-limit) TPM_LIMIT="$2"; shift 2 ;;
        --tpm-limit=*) TPM_LIMIT="${1#*=}"; shift ;;
        --max-budget) MAX_BUDGET="$2"; shift 2 ;;
        --max-budget=*) MAX_BUDGET="${1#*=}"; shift ;;
        --budget-duration) BUDGET_DURATION="$2"; shift 2 ;;
        --budget-duration=*) BUDGET_DURATION="${1#*=}"; shift ;;
        --dry-run) DRY_RUN=true; shift ;;
        -v|--verbose) VERBOSE=true; shift ;;
        -h|--help) usage ;;
        *) log_error "Unknown option: $1"; usage >&2; exit 1 ;;
    esac
done

GATEWAY_URL="${GATEWAY_URL%/}"

if [ -z "$GATEWAY_URL" ] || [ -z "$LITELLM_MASTER_KEY" ] || [ -z "$KEY" ] || [ -z "$KEY_ALIAS" ] || [ -z "$BUDGET_DURATION" ]; then
    log_error "Required string parameters cannot be empty"
    exit 1
fi

if ! [[ "$RPM_LIMIT" =~ ^[0-9]+$ ]] || [ "$RPM_LIMIT" -le 0 ]; then
    log_error "RPM_LIMIT must be a positive integer, got: $RPM_LIMIT"
    exit 1
fi

if ! [[ "$TPM_LIMIT" =~ ^[0-9]+$ ]] || [ "$TPM_LIMIT" -le 0 ]; then
    log_error "TPM_LIMIT must be a positive integer, got: $TPM_LIMIT"
    exit 1
fi

if ! [[ "$MAX_BUDGET" =~ ^[0-9]+(\.[0-9]+)?$ ]] || [ "$(awk -v b="$MAX_BUDGET" 'BEGIN { print (b > 0) ? 1 : 0 }')" != "1" ]; then
    log_error "MAX_BUDGET must be a positive number, got: $MAX_BUDGET"
    exit 1
fi

PAYLOAD=$(
    KEY="$KEY" \
    KEY_ALIAS="$KEY_ALIAS" \
    RPM_LIMIT="$RPM_LIMIT" \
    TPM_LIMIT="$TPM_LIMIT" \
    MAX_BUDGET="$MAX_BUDGET" \
    BUDGET_DURATION="$BUDGET_DURATION" \
    DRY_RUN="$DRY_RUN" \
    python3 - <<'PYEOF'
import json
import os
import sys

data = {
    "key": os.environ["KEY"],
    "key_alias": os.environ["KEY_ALIAS"],
    "models": ["Qwen 3.8 Flash Next (4Bit)", "Qwen 4 35B A3B (4Bit)"],
    "rpm_limit": int(os.environ["RPM_LIMIT"]),
    "tpm_limit": int(os.environ["TPM_LIMIT"]),
    "max_budget": float(os.environ["MAX_BUDGET"]),
    "budget_duration": os.environ["BUDGET_DURATION"],
    "metadata": {
        "service": "open-webui-guest",
        "tier": "guest",
        "description": "Restricted guest key for Open WebUI Guest Mode",
    },
}

assert data["key"], "Missing key"
assert data["key_alias"], "Missing key_alias"
assert data["budget_duration"], "Missing budget_duration"
assert isinstance(data["models"], list) and len(data["models"]) > 0, "Empty models"
assert "*" not in data["models"], "Wildcard '*' is forbidden for guest keys"
assert data["rpm_limit"] > 0, "rpm_limit must be > 0"
assert data["tpm_limit"] > 0, "tpm_limit must be > 0"
assert data["max_budget"] > 0, "max_budget must be > 0"

print(json.dumps(data))
PYEOF
)

if [ "$DRY_RUN" = true ]; then
    echo "[DRY-RUN] Checking guest key generation payload and parameters..."
    echo "  - Target: POST ${GATEWAY_URL}/key/generate"
    echo "  - Authorization: Bearer <masked>"
    echo "  - Key: ${KEY}"
    echo "  - Key Alias: ${KEY_ALIAS}"
    echo "  - Models: [\"Qwen 3.8 Flash Next (4Bit)\", \"Qwen 4 35B A3B (4Bit)\"]"
    echo "  - Limits: rpm=${RPM_LIMIT}, tpm=${TPM_LIMIT}, max_budget=\$${MAX_BUDGET}/${BUDGET_DURATION}"
    if [ "$VERBOSE" = true ]; then
        log_info "Payload: ${PAYLOAD}"
    fi
    echo "[DRY-RUN] Guest key generation payload validated successfully."
    exit 0
fi

echo "[RUN] Generating guest API key '${KEY}' (alias: '${KEY_ALIAS}') at ${GATEWAY_URL}/key/generate..."
response=$(curl -s -w "\n%{http_code}" \
    --connect-timeout 5 --max-time 30 \
    -X POST "${GATEWAY_URL}/key/generate" \
    -H "Content-Type: application/json" \
    -H "Authorization: Bearer ${LITELLM_MASTER_KEY}" \
    -d "$PAYLOAD" || true)

http_code=$(echo "$response" | tail -n1)
body=$(echo "$response" | sed '$d')

if [ "$http_code" = "200" ]; then
    echo "[PASS] Successfully generated guest key: ${KEY} (alias: ${KEY_ALIAS})"
    if [ "$VERBOSE" = true ]; then
        echo "Response body: ${body}"
    fi
else
    log_error "Failed to generate guest key. HTTP code: ${http_code}"
    log_error "Response body: ${body}"
    exit 1
fi
