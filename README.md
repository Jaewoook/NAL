<p align="center">
  <img src="./assets/images/logo.png" alt="NAL Logo" width="640">
</p>

# Network Attached Laboratory (NAL) Server

A set of configurations for homelab servers. All sensitive data are ignored/masked. Currently all configurations are written in compose config format, with plans to migrate to Kubernetes in the future.

## Architecture

Conceptual overview of access paths, security boundaries, compute services, and storage infrastructure:

<p align="center">
  <img src="./assets/images/architecture.png" alt="NAL Conceptual Architecture" width="100%">
</p>

## Hardware Specifications

All infrastructure is running on the following hardwares.

### Apple Mac Mini (Axis)

- Role: Ingress Gateway & Container Virtualization Host
- Processor: Apple M2
- RAM: 16GB Unified Memory
- Storage: 256GB SSD
- Network: 1Gbps wired connection

### Apple Mac Studio (Atlas)

- Role: Dedicated Local AI Compute Server ([`nodes/atlas`](./nodes/atlas))
- Processor: Apple M5 Max
- RAM: 128GB Unified Memory
- Storage: 1TB SSD
- Network: 2.5Gbps wired connection

### Synology DS925+ (Arca)

- Role: Central Persistence, Storage & Auxiliary Docker Node ([`nodes/arca`](./nodes/arca))
- Processor: AMD Ryzen V1500B
- RAM: 8GB ECC
- Storage: 32TB HDD (RAID 5, `/volume2`)
- Network: 2.5Gbps wired connection

### Raspberry Pi 3B+ (Aegis)

- Role: Edge & Auxiliary DNS Node ([`nodes/aegis`](./nodes/aegis))
- Processor: Broadcom BCM2837B0 (ARM64)
- RAM: 1GB LPDDR2
- Storage: microSD
- Network: Wired Ethernet (Gigabit over USB 2.0)

## Get Started

Setup docker environment by running the command:

```sh
./setup-docker-env.sh
```

Start, stop, or restart one or more services with:

```sh
./manage-services.sh start   # interactive picker
./manage-services.sh stop auth db
./manage-services.sh restart all
```

## Services

> fqdn:
>
> - jaewook.dev
> - home.jaewook.me (Inaccessible from outside)

<table>
  <thead>
    <tr>
      <th>Service</th>
      <th align="center">Type</th>
      <th align="center">Endpoint</th>
      <th>Description</th>
      <th>Status</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <th colspan="5">Networking &amp; Ingress</th>
    </tr>
    <tr>
      <td>DDNS</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Cloudflare dynamic DNS updater for automated DNS record updates (<a href="./services/cloudflare-ddns"><code>services/cloudflare-ddns</code></a>)</td>
      <td>Deprecated</td>
    </tr>
    <tr>
      <td>Tunnel</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Cloudflare Tunnel (<code>cloudflared</code>) zero-trust ingress agent on Axis &amp; Arca (<a href="./services/cloudflare-tunnel"><code>services/cloudflare-tunnel</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Proxy</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://nginx.jaewook.dev">https://nginx.jaewook.dev</a></td>
      <td>Nginx Proxy Manager reverse proxy &amp; TLS termination console (<a href="./services/nginx-proxy"><code>services/nginx-proxy</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>DNS</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://dns.home.jaewook.me">https://dns.home.jaewook.me</a></td>
      <td>Technitium DNS server for local network zone resolution with Authentik OIDC SSO (<a href="./services/dns"><code>services/dns</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <th colspan="5">Platform &amp; Access</th>
    </tr>
    <tr>
      <td>Auth</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://auth.jaewook.dev">https://auth.jaewook.dev</a></td>
      <td>Authentik identity provider (OIDC/Passkeys) &amp; LDAP directory (<a href="./services/auth"><code>services/auth</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>DB</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Shared PostgreSQL database server (<a href="./services/db"><code>services/db</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Virt</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://virt.jaewook.dev">https://virt.jaewook.dev</a></td>
      <td>Portainer Docker container &amp; stack management console (<a href="./services/virt"><code>services/virt</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Portainer Agent</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Remote Docker host agent on Arca for Portainer (<a href="./services/portainer-agent"><code>services/portainer-agent</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <td>Remote Desktop</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://remote.jaewook.dev">https://remote.jaewook.dev</a></td>
      <td>Apache Guacamole clientless VNC remote desktop gateway for Atlas (<a href="./services/remote"><code>services/remote</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <th colspan="5">Security &amp; Monitoring</th>
    </tr>
    <tr>
      <td>Security Hub</td>
      <td align="center">Daemon</td>
      <td align="center"><a href="https://securityhub.jaewook.dev">https://securityhub.jaewook.dev</a></td>
      <td>Multi-node Hub (Axis) &amp; LAN Agents (Atlas &amp; Arca) for Docker/Homebrew/daemon update checks, CVE &amp; LTS/EoL scanning, Authentik SSO/Passkey dashboard, and 60s Dead-Man's Rollback (<a href="./daemons/security-hub"><code>daemons/security-hub</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Server Monitor</td>
      <td align="center">Daemon</td>
      <td align="center">N/A</td>
      <td>Real-time CPU spike &amp; plunge anomaly detection, host health telemetry (Axis, M5 Max Atlas &amp; Arca), dead-man's-switch heartbeat, and multi-channel alerting (<a href="./daemons/server-monitor"><code>daemons/server-monitor</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Threat Herald</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Autonomous AI security research &amp; Korean Slack briefing agent powered by AI Gateway, SearXNG, and shared PostgreSQL (<a href="./services/threat-herald"><code>services/threat-herald</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <th colspan="5">AI</th>
    </tr>
    <tr>
      <td>AI Gateway</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://aigateway.jaewook.dev">https://aigateway.jaewook.dev</a></td>
      <td>Centralized LiteLLM LLM &amp; unified MCP gateway (<code>/v1</code>, <code>/mcp</code>, <code>/&lt;alias&gt;/mcp</code>), OpenAI/Anthropic protocol translator, and SSO API key portal (<a href="./services/aigateway"><code>services/aigateway</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>LLM</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://llm.jaewook.dev">https://llm.jaewook.dev</a></td>
      <td>On-premise Open WebUI chat interface routed via AI Gateway &amp; SearXNG (<a href="./services/llm"><code>services/llm</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Atlas LLM MCP</td>
      <td align="center">Tool</td>
      <td align="center">N/A</td>
      <td>Local stdio agentic MCP client &amp; <code>/atlas-llm</code> slash command bridging Antigravity, Claude Code, and Codex to Atlas models via AI Gateway, distributed via GitHub Releases (<a href="./tools/atlas-llm-mcp"><code>tools/atlas-llm-mcp</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <td>Marker MCP</td>
      <td align="center">Service</td>
      <td align="center"><code>https://aigateway.jaewook.dev/marker/mcp</code> (via AI Gateway)</td>
      <td>Internal Pure MCP PDF-to-Markdown service on Axis (<code>172.22.0.16:8766/mcp</code> on <code>nginx_network</code>) with the <a href="./daemons/marker-runner">outbound Atlas runner</a> (<a href="./services/marker-mcp"><code>services/marker-mcp</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <td>oMLX</td>
      <td align="center">Daemon</td>
      <td align="center"><a href="https://omlx.home.jaewook.me">https://omlx.home.jaewook.me</a></td>
      <td>Native bare-metal Apple Silicon MLX inference server &amp; dashboard on Atlas (M5 Max GPU, 128GB unified memory, continuous batching, prefix caching, <code>pfctl</code> restricted to Axis) (<a href="./daemons/omlx"><code>daemons/omlx</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Surya OCR</td>
      <td align="center">Daemon</td>
      <td align="center"><code>127.0.0.1:8768/v1</code> on Atlas</td>
      <td>On-demand MLX vision inference for the Marker runner (<a href="./daemons/surya"><code>daemons/surya</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <td>Web Search</td>
      <td align="center">Service</td>
      <td align="center">N/A</td>
      <td>Self-hosted SearXNG meta-search engine for Open WebUI RAG grounding (<a href="./services/websearch"><code>services/websearch</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <th colspan="5">Developer &amp; Registry</th>
    </tr>
    <tr>
      <td>Code Review</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://code-review.jaewook.dev">https://code-review.jaewook.dev</a></td>
      <td>Gerrit code review &amp; Git repository hosting system (<a href="./services/code-review"><code>services/code-review</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <td>Homebrew NAL Tap</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://homebrew-nal.jaewook.dev">https://homebrew-nal.jaewook.dev</a></td>
      <td>Self-hosted <a href="https://github.com/Jaewoook/homebrew-nal">Homebrew tap</a> registry (<a href="./services/homebrew-nal"><code>services/homebrew-nal</code></a>)</td>
      <td>Stable</td>
    </tr>
    <tr>
      <td>Docker Registry</td>
      <td align="center">Service</td>
      <td align="center">TBD</td>
      <td>Private Docker container image registry</td>
      <td>Planned</td>
    </tr>
    <tr>
      <th colspan="5">IoT &amp; Home Automation</th>
    </tr>
    <tr>
      <td>IoT</td>
      <td align="center">Service</td>
      <td align="center"><a href="https://ha.home.jaewook.me">https://ha.home.jaewook.me</a></td>
      <td>Home Assistant + Matter Hub bridging LG ThinQ and Xiaomi devices into SmartThings (<a href="./services/iot"><code>services/iot</code></a>)</td>
      <td>Experimental</td>
    </tr>
    <tr>
      <th colspan="5">Storage (External)</th>
    </tr>
    <tr>
      <td>Storage</td>
      <td align="center">External</td>
      <td align="center"><a href="https://storage.jaewook.dev">https://storage.jaewook.dev</a></td>
      <td>Synology DSM web console &amp; central NAS persistence on Arca</td>
      <td>Stable</td>
    </tr>
  </tbody>
</table>

**Host Daemons:** Entries marked `Daemon` run natively via macOS `launchd` (**Axis** and **Atlas**) or Linux/DSM `systemd` (**Arca**) rather than inside Docker, enabling bare-metal Apple Silicon GPU acceleration, hardware telemetry, and multi-node security management.

**Lab Services:** User-facing project services are served through the NAL ingress gateway (`cloudflare-tunnel` → `nginx-proxy`) as hosted workloads, separate from core system components.

### Daemon Quick Commands

Use `manage-daemon.sh` on the host that runs the service. Security Hub commands use the hub or agent configuration file in `daemons/security-hub`.

```sh
./manage-daemon.sh status                            # Show status for every daemon on this host
./manage-daemon.sh build security-hub-agent          # Build the agent CLI in daemons/security-hub/build
./manage-daemon.sh install security-hub-agent        # Install using config.agent.yml
./manage-daemon.sh start security-hub-agent
./manage-daemon.sh restart security-hub-agent
./manage-daemon.sh stop security-hub-agent
./manage-daemon.sh uninstall security-hub-agent
```

Use `security-hub` for the hub, `security-hub-agent` for the agent, `server-monitor` for Server Monitor, `omlx` for oMLX, `surya` for Surya OCR, `marker-runner` for the Atlas PDF queue consumer, or `opencode-server` for OpenCode Server. Reinstall an existing agent service if you want it to switch to the dedicated agent binary. Install the external oMLX and OpenCode binaries using their daemon guides before managing their services. For Server Monitor on Linux, run `install` with permission to write the systemd unit and reload systemd.

New daemon directories are picked up automatically. Add an executable `daemons/<name>/service.sh` for lifecycle commands, including `restart` if supported. A `Makefile` with a `build` target adds support for `manage-daemon.sh build <name>`. For custom commands or service flags, provide an executable `manage.sh` that accepts `<target> <action> [flags]`. It runs from its daemon directory. An optional `daemon-targets` file declares one target per line, followed by any supported service platforms, such as `my-daemon Darwin Linux`. Without that file, the directory name is the target and service commands are available on all platforms.

```sh
# Manage oMLX host daemon lifecycle on Atlas
./daemons/omlx/service.sh status     # Check status, PID, port reachability, models
./daemons/omlx/service.sh start      # Start background daemon
./daemons/omlx/service.sh stop       # Stop background daemon
./daemons/omlx/service.sh restart    # Restart background daemon
./daemons/omlx/service.sh logs       # Tail daemon logs

# Manage Security Hub (requires config.hub.yml) or remote LAN Agent (requires config.agent.yml)
./daemons/security-hub/security-hub hub scan
./daemons/security-hub/security-hub hub run
./daemons/security-hub/security-hub hub service status
./daemons/security-hub/security-hub agent run -name <node-name> -token "<shared-lan-secret>"
./daemons/security-hub/security-hub agent scan

# One-off system health inspection
./daemons/server-monitor/server-monitor check

# Test notification channel (e.g. Telegram)
./daemons/server-monitor/server-monitor test-alert -channel telegram

# Manage Server Monitor background service lifecycle
./daemons/server-monitor/server-monitor service status    # Check status, PID, uptime, memory
./daemons/server-monitor/server-monitor service start     # Start background daemon
./daemons/server-monitor/server-monitor service stop      # Stop background daemon
./daemons/server-monitor/server-monitor service restart   # Restart background daemon
```

## Networks

**Externally created networks**

| Name              | Description                                        | Status  |
| ----------------- | -------------------------------------------------- | :-----: |
| nginx_network     | Nginx uses this network to proxy other services    | Stable  |
| db_network        | Shared network for services to reach the DB server | Stable  |

`nginx_network` is created with a fixed subnet (`172.22.0.0/16`) and gateway
(`172.22.0.1`), with dynamically-assigned addresses restricted to the
`172.22.1.0/24` range. Services that pin a static IP (e.g. nginx-proxy,
portainer, authentik, aigateway, websearch) use `172.22.0.0/24`, so they never collide with an
auto-assigned one.

## Volumes and data

Bind mount is not used for security reason. All data are stored in docker volume and the volume is listed in docker compose configuration file.

**Externally created volumes**

| Name                    | Description              | Status  |
| ----------------------- | ------------------------ | :-----: |
| nginx_proxy_data        | Nginx configuration data | Stable  |
| nginx_proxy_letsencrypt | Nginx SSL/TLS data       | Stable  |
| nal_main_db             | Shared PostgreSQL data (all databases/roles) | Stable  |
| nal_dns_config          | Technitium DNS Server configuration/zone data | Stable  |
| git-volume              | Gerrit Git repository data | Experimental |
| nal_ha_config           | Home Assistant config (incl. LG ThinQ / Xiaomi credentials) | Experimental |
| nal_matter_hub_data     | Matter Hub bridge pairing/state data | Experimental |

**Backups**

Docker has no undo for `docker volume rm`, `docker volume prune`, or
`docker network prune` — they permanently delete data that isn't attached to
a running container, including volumes marked `external: true`. Avoid running
those commands on this host. Networks are cheap to recover (`./setup-docker-env.sh`
recreates them, including nginx_network's fixed subnet), but volume contents
are not, so they're backed up separately:

```sh
# one-time setup: install rclone and configure a remote (rclone config),
# then set NAL_BACKUP_REMOTE to that remote:path, e.g.:
export NAL_BACKUP_REMOTE="b2:my-bucket/nal"

./batch/backup-volumes.sh              # back up every named volume on this host
./batch/backup-volumes.sh nal_main_db  # back up just one

./batch/restore-volumes.sh list                 # show available backups
./batch/restore-volumes.sh nal_main_db          # restore the latest backup
./batch/restore-volumes.sh nal_main_db <file>   # restore a specific one
```

Recovery after a full wipe: `./setup-docker-env.sh` (networks + empty
volumes) → `./batch/restore-volumes.sh <volume>` for each volume that had
data → `./manage-services.sh start all`.

## Batch Tasks

### [*prune-docker.sh*](./batch/prune-docker.sh)

This script will delete builder cache and dangling images to free up disk space.

### [*backup-volumes.sh*](./batch/backup-volumes.sh) / [*restore-volumes.sh*](./batch/restore-volumes.sh)

Back up docker volumes to (and restore them from) a remote/cloud destination
via `rclone`. See the Backups section above.

## Development

### Secret Scanning (Gitleaks)

This repository uses [Gitleaks](https://github.com/gitleaks/gitleaks) to catch accidentally staged or committed secrets before they reach `main`.

1. **Install `gitleaks`:**

   ```sh
   # macOS (Homebrew)
   brew install gitleaks
   ```

   For Linux, Windows, or pre-built release binaries, see the [Gitleaks installation guide](https://github.com/gitleaks/gitleaks#installing).

2. **Install local Git hooks** (using the Node.js version pinned in `.tool-versions`):

   ```sh
   yarn install --frozen-lockfile
   ```

   This activates the Husky `pre-commit` hook ([`.husky/pre-commit`](./.husky/pre-commit)), which runs [`scripts/gitleaks-pre-commit.sh`](./scripts/gitleaks-pre-commit.sh) to scan staged changes with `gitleaks git --pre-commit --staged --redact`. If `gitleaks` is not installed, the hook blocks the commit with installation instructions.

3. **Manual scans:**

   ```sh
   # Scan currently staged changes
   ./scripts/gitleaks-pre-commit.sh

   # Scan commits on the current branch relative to origin/main
   gitleaks git --log-opts="origin/main..HEAD" --redact --no-banner --verbose .

   # Scan the working directory (tracked and untracked files)
   gitleaks dir --redact --no-banner --verbose .
   ```

4. **Configuration & CI:**

   - Repository rules and targeted allowlists live in [`.gitleaks.toml`](./.gitleaks.toml), which extends Gitleaks' default ruleset (`useDefault = true`). Prefer narrow, rule-scoped `[[allowlists]]` entries (or an inline `gitleaks:allow` comment for a single non-secret line) over broad path ignores.
   - GitHub Actions runs incremental commit scans on pull requests and pushes to `main` via [`.github/workflows/gitleaks.yml`](./.github/workflows/gitleaks.yml) using a pinned open-source `gitleaks` CLI release.

