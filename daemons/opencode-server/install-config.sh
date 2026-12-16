#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEMPLATE_FILE="$SCRIPT_DIR/opencode.json.example"
TARGET_FILE="$HOME/.config/opencode/opencode.json"
DRY_RUN=false
FORCE=false
PROMPT_KEY=false
RELOAD=false
TMP_FILE=""

cleanup() {
    if [[ -n "$TMP_FILE" && -f "$TMP_FILE" ]]; then
        rm -f "$TMP_FILE"
    fi
}
trap cleanup EXIT

usage() {
    cat <<EOF
Usage: $(basename "$0") [OPTIONS]

Install opencode.json.example to ~/.config/opencode/opencode.json (mode 600).

Options:
  --dry-run          Validate and show planned actions without writing
  --force            Back up and replace an existing target file
  --prompt-key       Prompt interactively (hidden) for LITELLM_API_KEY
  --target <path>    Install to a custom path (default: ~/.config/opencode/opencode.json)
  --reload           Restart ai.opencode.server (if loaded) and run 'opencode reload'
  -h, --help         Show this help message

API key resolution order:
  1. --prompt-key interactive input
  2. LITELLM_API_KEY environment variable (if non-empty)
  3. Existing target's providers.litellm.settings.apiKey (preserved on --force)
  4. Template default ("{env:LITELLM_API_KEY}")
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --dry-run)
            DRY_RUN=true
            shift
            ;;
        --force)
            FORCE=true
            shift
            ;;
        --prompt-key)
            PROMPT_KEY=true
            shift
            ;;
        --target)
            if [[ $# -lt 2 || -z "$2" ]]; then
                echo "Error: --target requires a non-empty path." >&2
                exit 1
            fi
            TARGET_FILE="$2"
            shift 2
            ;;
        --target=*)
            TARGET_FILE="${1#*=}"
            if [[ -z "$TARGET_FILE" ]]; then
                echo "Error: --target requires a non-empty path." >&2
                exit 1
            fi
            shift
            ;;
        --reload)
            RELOAD=true
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Error: unknown option '$1'" >&2
            usage >&2
            exit 1
            ;;
    esac
done

if [[ ! -f "$TEMPLATE_FILE" ]]; then
    echo "Error: template not found: $TEMPLATE_FILE" >&2
    exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 is required to render and validate JSON." >&2
    exit 1
fi

TARGET_EXISTS=false
if [[ -e "$TARGET_FILE" ]]; then
    if [[ ! -f "$TARGET_FILE" ]]; then
        echo "Error: target exists and is not a regular file: $TARGET_FILE" >&2
        exit 1
    fi
    TARGET_EXISTS=true
    if [[ "$FORCE" != true ]]; then
        echo "Error: target already exists: $TARGET_FILE" >&2
        echo "Re-run with --force to back it up and replace it (existing LiteLLM apiKey is preserved)." >&2
        exit 1
    fi
fi

KEY_SOURCE="template"
RESOLVED_API_KEY=""

if [[ "$PROMPT_KEY" == true ]]; then
    if [[ ! -t 0 ]]; then
        echo "Error: --prompt-key requires an interactive terminal." >&2
        exit 1
    fi
    printf 'Enter LITELLM_API_KEY (leave empty to keep existing/template value): ' >&2
    IFS= read -r -s RESOLVED_API_KEY
    printf '\n' >&2
    if [[ -n "$RESOLVED_API_KEY" ]]; then
        KEY_SOURCE="prompt"
    fi
fi

if [[ -z "$RESOLVED_API_KEY" && -n "${LITELLM_API_KEY:-}" ]]; then
    RESOLVED_API_KEY="$LITELLM_API_KEY"
    KEY_SOURCE="env"
fi

if [[ "$RESOLVED_API_KEY" == *$'\r'* || "$RESOLVED_API_KEY" == *$'\n'* ]]; then
    echo "Error: LITELLM_API_KEY must be single-line." >&2
    exit 1
fi

TARGET_DIR="$(dirname "$TARGET_FILE")"

# Render and validate in a private temporary file (mode 600).
umask 077
if [[ "$DRY_RUN" == true ]]; then
    TMP_FILE="$(mktemp "${TMPDIR:-/tmp}/opencode.json.XXXXXX")"
else
    mkdir -p "$TARGET_DIR"
    TMP_FILE="$(mktemp "$TARGET_DIR/.opencode.json.XXXXXX")"
fi

RENDER_STATUS="$(
    RESOLVED_API_KEY="$RESOLVED_API_KEY" \
    KEY_SOURCE="$KEY_SOURCE" \
    TARGET_EXISTS="$TARGET_EXISTS" \
    python3 - "$TEMPLATE_FILE" "$TARGET_FILE" "$TMP_FILE" <<'PY'
import json
import os
import sys

template_path, target_path, out_path = sys.argv[1:4]
explicit_key = os.environ.get("RESOLVED_API_KEY", "")
key_source = os.environ.get("KEY_SOURCE", "template")
target_exists = os.environ.get("TARGET_EXISTS") == "true"

with open(template_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)

settings = cfg["providers"]["litellm"]["settings"]
template_key = settings.get("apiKey", "")

effective_source = key_source
if explicit_key:
    settings["apiKey"] = explicit_key
elif target_exists:
    try:
        with open(target_path, "r", encoding="utf-8") as f:
            existing = json.load(f)
        existing_key = (
            existing.get("providers", {})
            .get("litellm", {})
            .get("settings", {})
            .get("apiKey")
        )
        if (
            isinstance(existing_key, str)
            and existing_key
            and existing_key != template_key
        ):
            settings["apiKey"] = existing_key
            effective_source = "preserved"
    except (OSError, ValueError, AttributeError):
        pass

rendered = json.dumps(cfg, indent=2) + "\n"
json.loads(rendered)

with open(out_path, "w", encoding="utf-8") as f:
    f.write(rendered)

print(effective_source)
PY
)"

chmod 600 "$TMP_FILE"

if [[ "$DRY_RUN" == true ]]; then
    echo "[DRY-RUN] Template validated: $TEMPLATE_FILE"
    echo "[DRY-RUN] Target path:        $TARGET_FILE"
    if [[ "$TARGET_EXISTS" == true ]]; then
        echo "[DRY-RUN] Action:             back up existing file and replace (--force)"
    else
        echo "[DRY-RUN] Action:             create new file (mode 600)"
    fi
    echo "[DRY-RUN] LiteLLM apiKey:     $RENDER_STATUS"
    if [[ "$RELOAD" == true ]]; then
        echo "[DRY-RUN] Reload:             would restart ai.opencode.server (if loaded) and run 'opencode reload'"
    fi
    exit 0
fi

if [[ "$TARGET_EXISTS" == true ]]; then
    BACKUP_FILE="${TARGET_FILE}.bak.$(date +%Y%m%d-%H%M%S)"
    cp -p "$TARGET_FILE" "$BACKUP_FILE"
    chmod 600 "$BACKUP_FILE"
    echo "Backed up existing config to: $BACKUP_FILE"
fi

mv -f "$TMP_FILE" "$TARGET_FILE"
TMP_FILE=""
chmod 600 "$TARGET_FILE"

echo "Installed OpenCode config to: $TARGET_FILE (mode 600, apiKey: $RENDER_STATUS)"

if [[ "$RELOAD" == true ]]; then
    USER_ID="$(id -u)"
    if [[ -x "$SCRIPT_DIR/service.sh" ]] && launchctl print "gui/$USER_ID/ai.opencode.server" >/dev/null 2>&1; then
        "$SCRIPT_DIR/service.sh" restart
    fi
    OPENCODE_BIN=""
    if [[ -x "/opt/homebrew/bin/opencode" ]]; then
        OPENCODE_BIN="/opt/homebrew/bin/opencode"
    elif command -v opencode >/dev/null 2>&1; then
        OPENCODE_BIN="$(command -v opencode)"
    fi
    if [[ -n "$OPENCODE_BIN" ]]; then
        "$OPENCODE_BIN" reload || true
    fi
else
    echo "Next: run './service.sh restart' (and 'opencode reload' if using the CLI service) to apply."
fi
