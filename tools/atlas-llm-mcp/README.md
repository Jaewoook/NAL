# Atlas LLM MCP (`atlas-llm-mcp`)

Local stdio **agentic MCP server** and **`/atlas-llm`** slash command that bridges coding agents (**Antigravity**, **Claude Code**, **Codex**) directly to local models hosted on **Atlas** (`oMLX`) via **NAL AI Gateway** (`https://aigateway.jaewook.dev/v1`, LiteLLM).

```text
Antigravity / Claude Code / Codex ──(stdio)──► atlas-llm-mcp (local machine) ──(LiteLLM Virtual Key)──► aigateway (HTTPS) ──► oMLX (Atlas)
```

Because `atlas-llm-mcp` runs locally on your machine, Atlas models can inspect, search, edit, and (optionally) run commands directly in your local repositories without needing an extra Docker service on Axis.

---

## Exposed MCP Tools & Prompt

| Name | Type | Description |
| --- | --- | --- |
| `list_models` | Tool | Lists models authorized for your LiteLLM virtual key on AI Gateway. |
| `chat_completion` | Tool | Sends a single-turn prompt (with optional `images`: local paths, `file://` URIs, `data:` URIs, or HTTP(S) URLs) to AI Gateway. |
| `multi_turn_chat` | Tool | Sends an OpenAI-format `messages` array (text or multimodal `content` parts with `image_url`, auto-encoding local image paths) for multi-turn delegation. |
| `run_agent_task` | Tool | Runs a multi-step tool-calling loop inside a local workspace directory (supports initial `images` plus `list_files`, `read_file`, `edit_file`, `write_file`, `grep_files`, `view_image`, `fetch_url`, `convert_pdf` when Marker MCP is enabled, and opt-in `run_command`). |
| `convert_pdf` | Tool | Converts a workspace PDF to Markdown and images through Marker MCP on AI Gateway (`https://aigateway.jaewook.dev/marker/mcp`) using chunked transfers and saves the extracted bundle locally. |
| `atlas-llm` | Prompt / Skill | Slash command (`/atlas-llm <task>`) that offloads a task to Atlas LLM and verifies/summarizes the result. |
| `atlas-convert-pdf` | Prompt / Skill | Slash command (`/atlas-convert-pdf <pdf-path> [mode] [output-path]`) for workspace PDF conversion with native Marker mode guidance. |

### Built-in Agent Loop Tools (`agent.py`)
- **Workspace File Tools** (strictly jailed to workspace root, ignoring external symlinks): `list_files`, `read_file`, `edit_file`, `write_file`, `grep_files`, `view_image` (PNG/JPEG/WebP/GIF up to 10 MB)
- **Web Fetch** (SSRF guard validating every redirect hop before request, 512 KB stream cap): `fetch_url`
- **Shell Execution** (opt-in via `allow_shell=True`, disabled by default): `run_command`
- **PDF Conversion** (automatic with `ATLAS_API_KEY` when the key has `marker` MCP access in AI Gateway, or via explicit `MARKER_MCP_TOKEN`): The `atlas-llm` MCP server exposes `convert_pdf` for saving workspace PDFs as Markdown and images. The Atlas agent loop can also use `convert_pdf` to read converted text in chunks. See [Marker setup](../../services/marker-mcp/README.md) for Axis and AI Gateway configuration.

---

## 1. Install via GitHub Release

Each user needs a personal **LiteLLM Virtual API Key** (`sk-...`) from `https://aigateway.jaewook.dev`.

### Option A: Prompt-Driven Install (Paste into Antigravity, Claude Code, or Codex)

Copy and paste the prompt below directly into your AI coding agent and let it install and configure everything automatically:

````markdown
Install and configure `atlas-llm-mcp` (including the `/atlas-llm` slash command) on my machine from the `Jaewoook/NAL` GitHub Release:

1. Ask me two things before editing any config files (unless I already specified them):
   - Whether I want a **global** (all projects, default) or **local** (current project only) install.
   - My NAL AI Gateway virtual API key (`sk-...`, from https://aigateway.jaewook.dev), if `ATLAS_API_KEY` is not already set. Never echo the key back in logs or commit it to git.
2. Download and run `install.sh` from the latest `atlas-llm-mcp-v*` release of `Jaewoook/NAL` (passing `--scope global` or `--scope local --workspace <current-workspace>`):
   - If `gh` CLI is installed and authenticated (`gh auth status`), run:
     `gh release download --repo Jaewoook/NAL --pattern install.sh -O - | bash -s -- --scope <global|local>`
   - Otherwise run:
     `curl -fsSL https://github.com/Jaewoook/NAL/releases/latest/download/install.sh | bash -s -- --scope <global|local>`
     (If the repo is private and `curl` returns 404, ask me to run `gh auth login` or set `GITHUB_TOKEN`.)
3. Verify `atlas-llm-mcp` is on `PATH` (or note `~/.local/bin/atlas-llm-mcp` if installed via the venv fallback) and confirm `/atlas-llm` was installed for the chosen scope.
4. Register the `atlas-llm` MCP server for whichever coding agent(s) I have installed, preserving any existing MCP entries:
   - **Antigravity** (`~/.gemini/config/mcp_config.json`): merge `mcpServers["atlas-llm"]` with `"command": "atlas-llm-mcp"` (or full path if `~/.local/bin` is not in `PATH`) and `env`:
     - `ATLAS_GATEWAY_URL`: `https://aigateway.jaewook.dev/v1`
     - `ATLAS_API_KEY`: my `sk-...` key
     - `DEFAULT_MODEL`: `Qwen 3.8 Flash Next (4Bit)`
     - `ATLAS_ALLOW_SHELL`: `false`
   - **Claude Code** (if `claude` is installed): run `claude mcp add -s <user|local> atlas-llm -e ATLAS_GATEWAY_URL=https://aigateway.jaewook.dev/v1 -e ATLAS_API_KEY="<key>" -e DEFAULT_MODEL="Qwen 3.8 Flash Next (4Bit)" -- atlas-llm-mcp` (use `-s user` for global, `-s local` for local project).
   - **Codex CLI** (if `~/.codex` exists): add `[mcp_servers.atlas-llm]` and `[mcp_servers.atlas-llm.env]` to `~/.codex/config.toml` (global) or `<workspace>/.codex/config.toml` (local).
5. Report what was installed/updated and remind me to reload MCP servers and test with `/atlas-llm`.
````

### Option B: One-Line Manual Installer (`install.sh`)
Automatically downloads the latest `atlas-llm-mcp-v*` wheel from GitHub Releases, installs `atlas-llm-mcp` (`uv` → `pipx` → isolated `venv`), and installs the `/atlas-llm` slash command globally (default) or locally (`--scope local`).

**Using GitHub CLI (`gh`, works for both private and public repos):**
```bash
# Global install (default)
gh release download --repo Jaewoook/NAL --pattern install.sh -O - | bash

# Local (current workspace) skill install
gh release download --repo Jaewoook/NAL --pattern install.sh -O - | bash -s -- --scope local
```

**Public release (via `curl`):**
```bash
# Global install (default)
curl -fsSL https://github.com/Jaewoook/NAL/releases/latest/download/install.sh | bash

# Local (current workspace) skill install
curl -fsSL https://github.com/Jaewoook/NAL/releases/latest/download/install.sh | bash -s -- --scope local
```

**Private repo without `gh` (via `GITHUB_TOKEN`):**
```bash
export GITHUB_TOKEN="ghp_your_token"
bash <(curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" \
  https://raw.githubusercontent.com/Jaewoook/NAL/main/tools/atlas-llm-mcp/install.sh) --scope global
```

> Re-running the installer anytime cleanly updates both `atlas-llm-mcp` and `/atlas-llm`.

### Option C: Direct Wheel Install (from a GitHub Release URL)
```bash
# uv tool (recommended)
uv tool install --force "https://github.com/Jaewoook/NAL/releases/download/atlas-llm-mcp-v0.3.0/atlas_llm_mcp-0.3.0-py3-none-any.whl"

# or pipx
pipx install --force "https://github.com/Jaewoook/NAL/releases/download/atlas-llm-mcp-v0.3.0/atlas_llm_mcp-0.3.0-py3-none-any.whl"

# Install the /atlas-llm slash command globally (default) or locally into a workspace
atlas-llm-mcp --install-skill --scope global
# or:
atlas-llm-mcp --install-skill --scope local --workspace /path/to/your/repo
```

---

## 2. Client MCP Configuration

### Antigravity (`~/.gemini/config/mcp_config.json`)
```json
{
  "mcpServers": {
    "atlas-llm": {
      "command": "atlas-llm-mcp",
      "env": {
        "ATLAS_GATEWAY_URL": "https://aigateway.jaewook.dev/v1",
        "ATLAS_API_KEY": "sk-your-personal-litellm-virtual-key",
        "DEFAULT_MODEL": "Qwen 3.8 Flash Next (4Bit)",
        "ATLAS_ALLOW_SHELL": "false"
      }
    }
  }
}
```

### Claude Code
```bash
# Global (all projects)
claude mcp add -s user atlas-llm \
  -e ATLAS_GATEWAY_URL=https://aigateway.jaewook.dev/v1 \
  -e ATLAS_API_KEY=sk-your-personal-litellm-virtual-key \
  -e DEFAULT_MODEL="Qwen 3.8 Flash Next (4Bit)" \
  -- atlas-llm-mcp

# Or local (current project only)
claude mcp add -s local atlas-llm \
  -e ATLAS_GATEWAY_URL=https://aigateway.jaewook.dev/v1 \
  -e ATLAS_API_KEY=sk-your-personal-litellm-virtual-key \
  -e DEFAULT_MODEL="Qwen 3.8 Flash Next (4Bit)" \
  -- atlas-llm-mcp
```

### Codex CLI (`~/.codex/config.toml` for global, `<workspace>/.codex/config.toml` for local)
```toml
[mcp_servers.atlas-llm]
command = "atlas-llm-mcp"

[mcp_servers.atlas-llm.env]
ATLAS_GATEWAY_URL = "https://aigateway.jaewook.dev/v1"
ATLAS_API_KEY = "sk-your-personal-litellm-virtual-key"
DEFAULT_MODEL = "Qwen 3.8 Flash Next (4Bit)"
```

---

## 3. Using `/atlas-llm`

Once installed (`install.sh` or `atlas-llm-mcp --install-skill`), invoke:

```text
/atlas-llm Write unit tests for agent.py
```

Installed locations:
- **Global (`--scope global`, default)**:
  - Antigravity: `~/.gemini/config/skills/atlas-llm/SKILL.md`
  - Claude Code: `~/.claude/commands/atlas-llm.md` & `~/.claude/skills/atlas-llm/SKILL.md`
  - Codex CLI: `~/.codex/prompts/atlas-llm.md` & `~/.agents/skills/atlas-llm/SKILL.md`
- **Local (`--scope local --workspace <dir>`)**:
  - Antigravity & Codex: `<workspace>/.agents/skills/atlas-llm/SKILL.md`
  - Claude Code: `<workspace>/.claude/commands/atlas-llm.md` & `<workspace>/.claude/skills/atlas-llm/SKILL.md`

### Convert a PDF

Run `/atlas-convert-pdf` or `/atlas-convert-pdf --help` for local help. In Codex, use `$atlas-convert-pdf`. Quote paths containing spaces.

```text
/atlas-convert-pdf <pdf-path> [mode] [output-path]
/atlas-convert-pdf reports/scan.pdf balanced
/atlas-convert-pdf "papers/lab notes.pdf" vllm ./notes/
/atlas-convert-pdf report.pdf fast ./summary.md
```

The skill announces the mode, destination and relevant caveats once before uploading to Axis. It proceeds automatically and asks before switching an unavailable mode.

| Native mode | User guidance |
| --- | --- |
| `vllm` | Quality. Full-page vision OCR for difficult scans, tables and equations. Usually slowest. |
| `balanced` | Adaptive OCR. Routes complex content to the vision model. |
| `fast` | Speed. Lightweight layout and OCR with Indra on Marker 2.2.1. Older versions may need vision inference. |
| `no_ocr` | Text only. Uses embedded text and skips OCR. Scans may be empty. |
| `auto` | Device default. Marker 2.2.1 selects `fast` on Apple Silicon or CPU and `balanced` on CUDA. |
| `indra` | Speed. Native alias of `fast` on Marker 2.2.1. |
| `surya`, `accurate` | Quality. Native aliases of `vllm` on Marker 2.2.1. |

The Axis default is normally `vllm` (quality). Marker 2.1.0 supports vision-assisted OCR through `balanced` and lacks full-page `vllm` mode. Unlock encrypted PDFs first. The default limits are 100 MiB and 500 pages. Large jobs may take several minutes. Verify important numbers and equations against the original.

The client automatically reuses `ATLAS_GATEWAY_URL` (mapping `/v1` to `/marker/mcp`) and `ATLAS_API_KEY`, requiring only that your AI Gateway key has the `marker` MCP access group. It checks the runner’s advertised modes via `get_capabilities` before uploading in verified chunks. If a submission returns `interrupted`, retry with the receipt’s document ID, output path, workspace and mode. Keep the local bundle extraction limit (`MARKER_MAX_BUNDLE_MIB`, default 1024) aligned with Axis.

The client extracts a ZIP containing Markdown, images and metadata into a timestamped directory beside the PDF. You can choose a new directory or an exact `.md` file inside the workspace. Its parent must exist. An explicit `summary.md` destination puts images and metadata in `summary.assets/`. Axis retains its copy for 24 hours by default. [Marker configuration](../../services/marker-mcp/README.md)

### Environment Variables

| Variable | Description | Default |
| --- | --- | --- |
| `ATLAS_GATEWAY_URL` | AI Gateway OpenAI-compatible URL (also reads `AIGATEWAY_BASE_URL`) | `https://aigateway.jaewook.dev/v1` |
| `ATLAS_API_KEY` | User's LiteLLM virtual key (also reads `NAL_AIGATEWAY_KEY`, or `OPENAI_API_KEY` when a gateway/Marker URL is explicitly set) | *(required)* |
| `DEFAULT_MODEL` | Default model when callers omit `model` | `Qwen 3.8 27B (6Bit)` |
| `ATLAS_DEFAULT_WORKSPACE` | Fallback workspace path when `run_agent_task` omits `workspace` | current working dir |
| `ATLAS_ALLOW_SHELL` | Default `allow_shell` value for `run_agent_task` | `false` |
| `ATLAS_DISABLE_SHELL` | Hard-disable `run_command` even if caller passes `allow_shell=true` | `false` |
| `ATLAS_ALLOW_WEB_FETCH` | Default `allow_web_fetch` value for `run_agent_task` | `true` |
| `AGENT_MAX_STEPS` | Default max tool-calling steps per task | `15` |
| `MARKER_MCP_URL` | Optional Marker MCP endpoint override (e.g. `https://aigateway.jaewook.dev/mcp` or `http://127.0.0.1:8766/mcp`) | derived from `ATLAS_GATEWAY_URL` (`/marker/mcp`), or `http://127.0.0.1:8766/mcp` when using `MARKER_MCP_TOKEN` |
| `MARKER_MCP_TOKEN` | Optional direct Marker bearer token override (precedence: `MARKER_MCP_TOKEN` env → `ATLAS_API_KEY` → legacy `~/.config/marker-mcp/token` file) | reuses `ATLAS_API_KEY` |
| `MARKER_MCP_DISABLED` | Set `true` to disable Marker PDF conversion tools in `atlas-llm-mcp` | `false` |
| `MARKER_MAX_BUNDLE_MIB` | Local maximum extracted bundle size in MiB (align with Axis) | `1024` |

---

## 4. Publishing a New GitHub Release

1. Bump `version` in `pyproject.toml`.
2. Push a matching tag:
   ```bash
   git tag atlas-llm-mcp-v0.2.0
   git push origin atlas-llm-mcp-v0.2.0
   ```
3. `.github/workflows/atlas-llm-mcp-release.yml` runs the test suite, builds the wheel, generates `SHA256SUMS.txt`, and publishes the GitHub Release with `atlas_llm_mcp-*.whl`, `install.sh`, `SKILL.md`, and `SHA256SUMS.txt`.

---

## 5. Local Development & Tests

```bash
python3 -m unittest discover -s tests -v
```
