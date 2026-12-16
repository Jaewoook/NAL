# OpenCode Server

Runs the [OpenCode](https://opencode.ai) v2 API/web server (`opencode serve`)
as a per-user macOS daemon via launchd, so the OpenCode desktop app, web UI,
and any API clients can reach a server that is always up.

## Layout

| File | Purpose |
| --- | --- |
| `.env.example` | Template for `.env` (git-ignored) configuration |
| `opencode.json.example` | Secret-free template for `~/.config/opencode/opencode.json` (LiteLLM provider, model limits, reasoning effort variants) |
| `install-config.sh` | Install `opencode.json.example` to `~/.config/opencode/opencode.json` (mode `600`, backup + `apiKey` preservation on `--force`) |
| `service.sh` | Manage the LaunchAgent: install/uninstall/start/stop/restart/status/logs |
| `ai.opencode.server.plist` | launchd template; `service.sh install` renders it with resolved paths |

## Configuration

Copy `.env.example` to `.env` (git-ignored) and set your password:

```bash
cp .env.example .env
chmod 600 .env
```

| Variable | Default | Description |
| --- | --- | --- |
| `OPENCODE_PORT` | `4096` | Loopback port on `127.0.0.1` |
| `OPENCODE_WORKDIR` | `~/repos` | Working directory for `opencode serve` (leading `~` expands to `$HOME`) |
| `OPENCODE_PASSWORD` | *(required)* | OpenCode v2 server password (username is always `opencode`) |

Environment variables take precedence over `.env`, which takes precedence over defaults. `OPENCODE_PASSWORD` is read at runtime and exported directly into `opencode serve` via `exec` — it is never written into `~/Library/LaunchAgents/ai.opencode.server.plist`. After editing `.env`, run `./service.sh restart` to apply changes (no reinstall needed).

### OpenCode Config (`~/.config/opencode/opencode.json`)

Install `opencode.json.example` to `~/.config/opencode/opencode.json` (mode `600`) to configure the local LiteLLM AI Gateway (`http://127.0.0.1:4000/v1`), per-model token limits, and verified Qwen reasoning effort variants:

```bash
# Preview without modifying files
./install-config.sh --dry-run

# Fresh install (keeps "{env:LITELLM_API_KEY}" unless LITELLM_API_KEY is exported or --prompt-key is used)
./install-config.sh

# Update an existing config (backs up existing file and preserves its LiteLLM apiKey)
./install-config.sh --force --reload
```

You can also pass `LITELLM_API_KEY=... ./install-config.sh` or `--prompt-key` to inject the key interactively without placing it in shell history. Keep the model limits and `capabilities.reasoning.effort` values aligned with `services/aigateway/config.yaml`.

## Requirements

- macOS with `launchctl` (uses the modern `bootstrap`/`bootout` API, with a
  legacy `load`/`unload` fallback for `install`/`start`/`stop`/`uninstall`)
- `opencode` v2 installed (`brew install opencode` or the installer script);
  resolved from `/opt/homebrew/bin`, `PATH`, or `~/.local/bin`

## Usage

```bash
./service.sh install    # render plist, bootstrap the LaunchAgent
./service.sh start      # start (auto-installs if missing)
./service.sh status     # PID, CPU/mem, port reachability, active config
./service.sh stop
./service.sh restart    # reload .env changes and restart the server
./service.sh logs       # tail stdout/stderr logs
./service.sh uninstall  # bootout and remove the LaunchAgent
```

## Details

- **Label:** `ai.opencode.server` (LaunchAgent, runs as your user, no root)
- **Bind:** `127.0.0.1` (loopback only, intended to be exposed via Cloudflare
  Tunnel). Port defaults to `4096` and is configurable via `OPENCODE_PORT`.
- **Working directory:** defaults to `~/repos` and is configurable via
  `OPENCODE_WORKDIR`.
- **KeepAlive:** launchd restarts the server on crash or login, rate-limited
  to one restart per 10 seconds (`ThrottleInterval`) so an immediate-exit
  failure cannot spin the CPU or flood the error log.
- **Logs:** `~/Library/Logs/opencode/opencode.log` and `opencode.err.log`
- **Port conflicts:** `start`/`install` check what holds `OPENCODE_PORT` and
  terminate it only when it is verified to be an `opencode serve` process
  (e.g. the server the OpenCode desktop app spawned — this daemon takes that
  role instead). Unrelated processes on the port are reported but left
  running; the server then fails to bind and launchd retries every 10 seconds.
