#!/usr/bin/env bash
set -euo pipefail

REPO="${ATLAS_MCP_REPO:-Jaewoook/NAL}"
TAG="${ATLAS_MCP_VERSION:-}"
GATEWAY_URL="${ATLAS_GATEWAY_URL:-https://aigateway.jaewook.dev/v1}"
TOKEN="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
SCOPE="${ATLAS_INSTALL_SCOPE:-global}"
WORKSPACE="${ATLAS_INSTALL_WORKSPACE:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --scope)
      SCOPE="${2:-}"
      shift 2
      ;;
    --scope=*)
      SCOPE="${1#--scope=}"
      shift
      ;;
    --workspace)
      WORKSPACE="${2:-}"
      shift 2
      ;;
    --workspace=*)
      WORKSPACE="${1#--workspace=}"
      shift
      ;;
    --version)
      TAG="${2:-}"
      shift 2
      ;;
    --version=*)
      TAG="${1#--version=}"
      shift
      ;;
    -h|--help)
      cat <<'HELP'
Usage: install.sh [--scope global|local] [--workspace <dir>] [--version <tag>]

Options:
  --scope global|local   Install /atlas-llm skill globally (default) or into a local project workspace.
  --workspace <dir>      Target project directory when using --scope local (default: current directory).
  --version <tag>        Specific GitHub Release tag to install (default: latest atlas-llm-mcp-v*).
HELP
      exit 0
      ;;
    *)
      echo "Error: unknown argument '$1' (use --help for usage)." >&2
      exit 1
      ;;
  esac
done

if [ "$SCOPE" != "global" ] && [ "$SCOPE" != "local" ]; then
  echo "Error: --scope must be 'global' or 'local' (got '${SCOPE}')." >&2
  exit 1
fi

if [ "$SCOPE" = "local" ] && [ -z "$WORKSPACE" ]; then
  WORKSPACE="$(pwd)"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

resolve_latest_tag() {
  if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
    gh release list --repo "$REPO" --limit 30 --json tagName --jq '[.[] | select(.tagName | startswith("atlas-llm-mcp-v"))][0].tagName // empty'
    return
  fi

  local api_url="https://api.github.com/repos/${REPO}/releases?per_page=30"
  local auth_args=()
  if [ -n "$TOKEN" ]; then
    auth_args=(-H "Authorization: Bearer ${TOKEN}")
  fi

  curl -fsSL "${auth_args[@]}" -H "Accept: application/vnd.github+json" "$api_url" \
    | python3 -c '
import json, sys
releases = json.load(sys.stdin)
for rel in releases:
    tag = rel.get("tag_name", "")
    if tag.startswith("atlas-llm-mcp-v") and not rel.get("draft"):
        print(tag)
        break
'
}

if [ -z "$TAG" ]; then
  echo "==> Resolving latest atlas-llm-mcp release from ${REPO}..."
  TAG="$(resolve_latest_tag)"
  if [ -z "$TAG" ]; then
    echo "Error: no 'atlas-llm-mcp-v*' GitHub Release found in ${REPO}." >&2
    echo "If the repository is private, authenticate with 'gh auth login' or set GITHUB_TOKEN." >&2
    exit 1
  fi
fi

echo "==> Downloading atlas-llm-mcp (${TAG}) from ${REPO}..."
if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
  gh release download "$TAG" \
    --repo "$REPO" \
    --pattern "atlas_llm_mcp-*.whl" \
    --dir "$TMP_DIR"
else
  api_url="https://api.github.com/repos/${REPO}/releases/tags/${TAG}"
  auth_args=()
  if [ -n "$TOKEN" ]; then
    auth_args=(-H "Authorization: Bearer ${TOKEN}")
  fi

  ASSET_INFO="$(
    curl -fsSL "${auth_args[@]}" -H "Accept: application/vnd.github+json" "$api_url" \
      | python3 -c '
import json, sys
rel = json.load(sys.stdin)
for asset in rel.get("assets", []):
    name = asset.get("name", "")
    if name.startswith("atlas_llm_mcp-") and name.endswith(".whl"):
        print(name)
        print(asset.get("url", ""))
        break
'
  )"

  WHEEL_NAME="$(printf '%s\n' "$ASSET_INFO" | sed -n '1p')"
  ASSET_API_URL="$(printf '%s\n' "$ASSET_INFO" | sed -n '2p')"
  if [ -z "$WHEEL_NAME" ] || [ -z "$ASSET_API_URL" ]; then
    echo "Error: wheel asset not found in release ${TAG}." >&2
    exit 1
  fi

  curl -fsSL "${auth_args[@]}" -H "Accept: application/octet-stream" \
    "$ASSET_API_URL" \
    -o "${TMP_DIR}/${WHEEL_NAME}"
fi

WHEEL_PATH="$(find "$TMP_DIR" -maxdepth 1 -name 'atlas_llm_mcp-*.whl' | head -n 1)"
if [ -z "$WHEEL_PATH" ]; then
  echo "Error: failed to locate downloaded wheel." >&2
  exit 1
fi

echo "==> Installing $(basename "$WHEEL_PATH")..."
INSTALLED_BIN="atlas-llm-mcp"
if command -v uv >/dev/null 2>&1; then
  uv tool install --force "$WHEEL_PATH"
elif command -v pipx >/dev/null 2>&1; then
  pipx install --force "$WHEEL_PATH"
elif command -v python3 >/dev/null 2>&1; then
  VENV_DIR="$HOME/.local/share/atlas-llm-mcp/venv"
  BIN_DIR="$HOME/.local/bin"
  mkdir -p "$(dirname "$VENV_DIR")" "$BIN_DIR"
  if [ ! -x "$VENV_DIR/bin/python" ]; then
    python3 -m venv "$VENV_DIR"
  fi
  "$VENV_DIR/bin/pip" install --upgrade "$WHEEL_PATH"
  "$VENV_DIR/bin/pip" install --force-reinstall --no-deps "$WHEEL_PATH"
  ln -sf "$VENV_DIR/bin/atlas-llm-mcp" "$BIN_DIR/atlas-llm-mcp"
  if [ -x "$VENV_DIR/bin/marker-mcp-client" ]; then
    ln -sf "$VENV_DIR/bin/marker-mcp-client" "$BIN_DIR/marker-mcp-client"
  fi
  INSTALLED_BIN="$BIN_DIR/atlas-llm-mcp"
  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) echo "Note: add $BIN_DIR to your PATH to run 'atlas-llm-mcp' directly." ;;
  esac
else
  echo "Error: requires uv, pipx, or python3." >&2
  exit 1
fi

echo "==> Installing atlas-llm and atlas-convert-pdf skills (${SCOPE} scope)..."
SKILL_ARGS=(--install-skill --scope "$SCOPE")
if [ "$SCOPE" = "local" ]; then
  SKILL_ARGS+=(--workspace "$WORKSPACE")
fi

if command -v atlas-llm-mcp >/dev/null 2>&1; then
  atlas-llm-mcp "${SKILL_ARGS[@]}"
elif [ -x "$INSTALLED_BIN" ]; then
  "$INSTALLED_BIN" "${SKILL_ARGS[@]}"
fi

if [ "$SCOPE" = "local" ]; then
  CLAUDE_SCOPE_FLAG="-s local"
  CODEX_CONFIG_PATH="${WORKSPACE}/.codex/config.toml"
else
  CLAUDE_SCOPE_FLAG="-s user"
  CODEX_CONFIG_PATH="~/.codex/config.toml"
fi

cat <<EOF

Installation complete (${TAG}, skill scope: ${SCOPE})!
Add 'atlas-llm' to your MCP client:

1) Antigravity (~/.gemini/config/mcp_config.json):
{
  "mcpServers": {
    "atlas-llm": {
      "command": "atlas-llm-mcp",
      "env": {
        "ATLAS_GATEWAY_URL": "${GATEWAY_URL}",
        "ATLAS_API_KEY": "sk-your-personal-litellm-virtual-key",
        "DEFAULT_MODEL": "Qwen 3.8 Flash Next (4Bit)"
      }
    }
  }
}

2) Claude Code:
  claude mcp add ${CLAUDE_SCOPE_FLAG} atlas-llm \\
    -e ATLAS_GATEWAY_URL="${GATEWAY_URL}" \\
    -e ATLAS_API_KEY="sk-your-personal-litellm-virtual-key" \\
    -e DEFAULT_MODEL="Qwen 3.8 Flash Next (4Bit)" \\
    -- atlas-llm-mcp

3) Codex CLI (${CODEX_CONFIG_PATH}):
  [mcp_servers.atlas-llm]
  command = "atlas-llm-mcp"

  [mcp_servers.atlas-llm.env]
  ATLAS_GATEWAY_URL = "${GATEWAY_URL}"
  ATLAS_API_KEY = "sk-your-personal-litellm-virtual-key"
  DEFAULT_MODEL = "Qwen 3.8 Flash Next (4Bit)"

Then invoke '/atlas-llm <your task>' in your agent!
EOF
