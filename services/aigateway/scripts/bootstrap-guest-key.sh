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
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GUEST_CONFIG_YAML="${GUEST_CONFIG_YAML:-$SCRIPT_DIR/../../llm/guest-config.yaml}"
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
      --guest-config PATH   Guest model allowlist source YAML
                            (default: <repo>/services/llm/guest-config.yaml)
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
        --guest-config) GUEST_CONFIG_YAML="$2"; shift 2 ;;
        --guest-config=*) GUEST_CONFIG_YAML="${1#*=}"; shift ;;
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
    GUEST_CONFIG_YAML="$GUEST_CONFIG_YAML" \
    DRY_RUN="$DRY_RUN" \
    python3 - <<'PYEOF'
import json
import os
import re
import sys

# Single source of truth for the guest model allowlist: services/llm/guest-config.yaml
FALLBACK_MODELS = ["Qwen 3.8 Flash Next (4Bit)", "Qwen 4 35B A3B (4Bit)"]


def parse_models_with_yaml(path):
    import yaml  # noqa: F401  (optional dependency)

    with open(path, "r", encoding="utf-8") as fh:
        cfg = yaml.safe_load(fh) or {}

    models = []
    for entry in cfg.get("main_models") or []:
        if isinstance(entry, dict) and entry.get("id"):
            models.append(str(entry["id"]))

    fb = cfg.get("fallback_model") or {}
    if isinstance(fb, dict) and fb.get("id"):
        models.append(str(fb["id"]))

    ig = cfg.get("image_gen") or {}
    if isinstance(ig, dict) and ig.get("enabled") is True and ig.get("model"):
        models.append(str(ig["model"]))

    return models, (ig.get("enabled") is True if isinstance(ig, dict) else False)


def parse_models_stdlib(path):
    """Minimal line/regex parser so this works even without PyYAML installed."""
    with open(path, "r", encoding="utf-8") as fh:
        lines = fh.read().splitlines()

    top_level = re.compile(r"^([A-Za-z0-9_-]+):(.*)$")
    item_id = re.compile(r"^\s*-\s+id:\s*(.+)$")
    sub_id = re.compile(r"^\s+id:\s*(.+)$")
    scalar = re.compile(r"^\s+([A-Za-z0-9_-]+):\s*(.+)$")

    def clean(value):
        value = value.split(" #", 1)[0].strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
            value = value[1:-1]
        return value.strip()

    models = []
    section = None
    image_gen_enabled = False
    image_gen_model = ""

    for raw in lines:
        if not raw.strip() or raw.strip().startswith("#"):
            continue

        top = top_level.match(raw)
        if top:
            section = top.group(1)
            continue

        if section == "main_models":
            m = item_id.match(raw) or sub_id.match(raw)
            if m:
                mid = clean(m.group(1))
                if mid:
                    models.append(mid)
        elif section == "fallback_model":
            m = sub_id.match(raw)
            if m:
                fid = clean(m.group(1))
                if fid:
                    models.append(fid)
        elif section == "image_gen":
            m = scalar.match(raw)
            if not m:
                continue
            key, value = m.group(1), clean(m.group(2))
            if key == "enabled":
                image_gen_enabled = value.lower() in ("true", "yes", "1")
            elif key == "model":
                image_gen_model = value

    if image_gen_enabled and image_gen_model:
        models.append(image_gen_model)

    return models, image_gen_enabled


config_path = os.environ.get("GUEST_CONFIG_YAML", "")
models = []
image_gen_enabled = False

if config_path and os.path.isfile(config_path):
    try:
        models, image_gen_enabled = parse_models_with_yaml(config_path)
    except ImportError:
        models, image_gen_enabled = parse_models_stdlib(config_path)
    except Exception as exc:  # malformed YAML should not silently widen access
        print(f"[WARN] Failed to parse {config_path}: {exc}", file=sys.stderr)
        models = []

if not models:
    if config_path and os.path.isfile(config_path):
        print(
            f"[WARN] No models parsed from {config_path}; using fallback list.",
            file=sys.stderr,
        )
    models = list(FALLBACK_MODELS)

# Deduplicate while preserving order
seen = set()
models = [m for m in models if not (m in seen or seen.add(m))]

data = {
    "key": os.environ["KEY"],
    "key_alias": os.environ["KEY_ALIAS"],
    "models": models,
    "rpm_limit": int(os.environ["RPM_LIMIT"]),
    "tpm_limit": int(os.environ["TPM_LIMIT"]),
    "max_budget": float(os.environ["MAX_BUDGET"]),
    "budget_duration": os.environ["BUDGET_DURATION"],
    "metadata": {
        "service": "open-webui-guest",
        "tier": "guest",
        "source": os.environ.get("GUEST_CONFIG_YAML", "fallback"),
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
    RESOLVED_MODELS=$(printf '%s' "$PAYLOAD" | python3 -c 'import json,sys; print(", ".join(json.load(sys.stdin)["models"]))' 2>/dev/null || echo "<unavailable>")
    echo "  - Models: [${RESOLVED_MODELS}]"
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
