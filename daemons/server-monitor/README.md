# Server Monitor (`server-monitor`)

A lightweight, zero-dependency, single-binary physical server monitoring and notification daemon written in **Go**.

Designed specifically for physical and home servers running unattended workloads, `server-monitor` detects CPU usage spikes, sudden workload crashes (plunge drops), memory/disk exhaustion, and complete server outages via an outbound dead-man's-switch heartbeat.

Alerts are dispatched across multiple channels including **Telegram**, **Discord**, **Slack**, **SMTP Email**, and **Generic Webhooks**.

---

## Features

- **CPU Usage Spike Detection:**
  - Alerts when CPU utilization exceeds a threshold (e.g., > 85%) sustained for a configurable duration (e.g., 15s) to eliminate transient false alarms.
  - Automatically dispatches a **Recovery notification** once the load settles back to normal.
- **CPU Plunge Drop Detection (Crash / Deadlock Alert):**
  - Detects abrupt plunges in CPU load ($\ge 40\%$ drop within a 15-second window from an active baseline $\ge 50\%$), catching sudden process crashes or pipeline failures.
  - One-shot incident alert with cooldown—no false recovery alarms when your server naturally idles.
- **Server Health & Resource Monitoring:**
  - Real-time telemetry: aggregate CPU %, local mounted filesystem disk space usage (total, used, available, and usage %), RAM usage & capacity, system load averages (1m, 5m, 15m), and system uptime.
  - **Thermal & Hardware Temperature:** Real-time CPU and GPU average temperature sensing with anomaly detection and high-temperature alerts (default threshold: 75.0°C).
  - **Process Attribution:** Automatically inspects and attaches the top CPU-consuming processes (PID, Name, CPU%, Memory%) to alert notifications.
- **Server Aliveness & Outbound Dead-Man's Switch:**
  - Periodically pings an external monitor (e.g. [Healthchecks.io](https://healthchecks.io), [BetterStack](https://betterstack.com), or Uptime Kuma) via HTTP GET/POST.
  - If your physical server suffers a total power outage, kernel panic, or ISP loss, the external service notifies you immediately.
  - Optional scheduled **Health Digest** (e.g. daily "All systems operational" summary) sent directly to your chat.
- **Multi-Track Alerting & Noise Prevention:**
  - Independent track state machines per subsystem (`cpu_spike`, `cpu_plunge`, `cpu_floor`, `memory`, `disk`, `cpu_temperature`, `gpu_temperature`). A disk warning will never silence or corrupt an ongoing CPU spike alert.
  - Configurable cooldown timers (e.g., 30m) prevent alert storms on long-running incidents.
- **Direct Telegram Bot Integration:**
  - Uses the bot token and chat ID in `notifications.telegram` to send messages via the Telegram Bot API.
  - Can coexist with any other process or bot without webhook or polling conflicts.
- **Single Binary & Low Footprint:**
  - Compiles to a standalone static binary on Linux (`CGO_ENABLED=0`); macOS `make build` uses Apple's external linker to embed `darwin/Info.plist` metadata into the single executable.
  - Ultra-low resource consumption: **$< 0.1\%$ CPU** and **$< 8$ MB RAM**.

---

## Architecture

```
+-----------------------------------------------------------------------------------+
|                        Go Binary: server-monitor                                  |
|                                                                                   |
|  +--------------------+       +----------------------+       +-----------------+  |
|  |  Metrics Collector | ----> |   Anomaly Detector   | ----> |  Alert Manager  |  |
|  | (gopsutil samples) |       |  (Spikes, Plunges,   |       | (Independent    |  |
|  |                    |       |   Health Limits)     |       |  Tracks & Cooldown)
|  +--------------------+       +----------------------+       +--------+--------+  |
|                                                                       |           |
|  +--------------------+                                               v           |
|  |  Heartbeat Sender  |                                      +-----------------+  |
|  | (Dead-Man's Ping)  |                                      | Notification    |  |
|  +---------+----------+                                      | Dispatcher      |  |
+------------|-------------------------------------------------+--------+--------+--+
             |                                                          |
             v                                                          v
    +-----------------+                                 +-------------------------------+
    | External Uptime |                                 | Channels:                     |
    | (Healthchecks,  |                                 | - Telegram                    |
    |  BetterStack)   |                                 | - Discord Webhook             |
    +-----------------+                                 | - Slack Webhook               |
                                                        | - Email (SMTP)                |
                                                        | - Generic Webhook             |
                                                        +-------------------------------+
```

---

## Quick Start

### 1. Build the Binary

```bash
# Build locally (stamps YYYY-MM-DD.HH.MM build version)
make build
./server-monitor version

# On macOS, optionally sign with a Keychain Code Signing certificate so
# System Settings -> Privacy & Security -> Local Network keeps the grant
# across rebuilds (defaults to "-" ad-hoc signing):
MACOS_CODESIGN_IDENTITY="NAL Local Code Signing" make build

# Or cross-compile for a Linux server from macOS:
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 make build
```

On macOS, `make build` embeds [darwin/Info.plist](darwin/Info.plist) (`CFBundleIdentifier`, `NSLocalNetworkUsageDescription`) into the Mach-O binary via Apple's external linker (`-linkmode=external`) and runs `codesign` with `--identifier $(MACOS_BUNDLE_ID)` (default `com.nal.server-monitor`). This gives user-level `LaunchAgent` binaries a stable bundle identifier instead of `a.out`, allowing macOS Local Network privacy permissions to work without a `.app` wrapper or root `LaunchDaemon`.

### 2. Quick One-Off Health Check

Inspect your server's current hardware metrics and process table directly in the terminal:

```bash
./server-monitor check
```

Output:
```text
=== Server Monitor: System Health Check ===
Server:    my-physical-server
Timestamp: 2026-10-22 18:40:00 KST
Uptime:    33d 2h 15m 10s

[System Metrics]
  CPU Utilization:    7.4%
  CPU Temperature:    42.0°C
  Memory Utilization: 66.8%
  Disk Utilization:   82.9% (/: 768.2 GiB / 926.4 GiB, 158.2 GiB free)
  Load Averages:      2.10 (1m), 2.05 (5m), 1.98 (15m)

[Top Processes by CPU]
  PID     NAME             CPU%     MEM%    
  38101   OrbStack Helper  22.8%    20.5%   
  83995   Storage          5.7%     0.3%    
  60384   iTerm2           5.2%     0.7%    

[Rule Evaluations]
  Status: OK (no alerts triggered)
```

### 3. Test Your Notification Channels

Verify your webhook URLs and bot credentials by sending a test alert:

```bash
# Test all enabled channels
./server-monitor test-alert

# Or test a specific channel
./server-monitor test-alert -channel telegram
```

### 4. Run the 24/7 Monitoring Daemon

```bash
./server-monitor run
```

---

## Telegram Integration

You can configure any Telegram bot to receive alerts directly in your personal chat or group.

Because Telegram allows concurrent outbound `sendMessage` calls with a bot token, `server-monitor` pushes alerts to your Telegram chat cleanly without interfering with any other services or webhook handlers.

Set your bot credentials and `enabled: true` under `notifications.telegram` in `config.yml`.

```yaml
notifications:
  telegram:
    enabled: true
    bot_token: "123456789:ABCdefGHIjklMNOpqrsTUVwxyz"
    chat_id: "987654321"
```

Verify your configuration by sending a test alert:
```bash
./server-monitor test-alert -channel telegram
```

## Slack Integration

Add the channel's incoming webhook to the existing `notifications` section in each host's private `config.yml`.

```yaml
notifications:
  slack:
    enabled: true
    webhook_url: "YOUR_SLACK_INCOMING_WEBHOOK_URL"
```

Verify delivery with the same configuration file the service uses.

```bash
./server-monitor test-alert -config config.yml -channel slack
```

### Slack Slash Commands (`/server-monitor`)

Enable the opt-in Socket Mode listener on one host (Axis) to ask for on-demand
status from Slack:

```text
/server-monitor ram             # RAM usage on both hosts
/server-monitor ram atlas       # RAM usage on Atlas only
/server-monitor disk [axis|atlas]         # Local mounted disk space usage
/server-monitor usage [axis|atlas]        # CPU, RAM, disk, GPU utilization, uptime
/server-monitor temperature [axis|atlas]  # CPU and GPU temperatures
/server-monitor purge [axis|atlas]        # Run configured opt-in disk purge command
```

Both hosts are reported by default. Replies are always **ephemeral** (visible
only to the invoker), restricted to the configured `team_id` and optional
`allowed_users` / `allowed_channels` lists, and each host section reports an
explicit `unavailable` or per-host error instead of fabricated zeros.

On macOS, `/server-monitor disk` shows **Purgeable (estimated)** for each
mount that reports it, and Slack disk alerts and recoveries include the
estimate for the monitored mount. For example,

```text
  • /: 65.6% (149.8 GiB / 228.3 GiB, 78.4 GiB free) · Purgeable (estimated): 97.4 GiB
```

The estimate is the difference between macOS capacity for important usage
and ordinary available capacity. macOS may cache it, so the amount actually
reclaimed can vary. Free space, usage percentages, and alert thresholds still
use filesystem statistics. Reading this value never triggers a purge.

The metrics CLI and `GET /metrics` expose optional `disk_purgeable_bytes`
and `disks[].purgeable_bytes` fields. A measured zero appears as `0 B`.
Slack omits the estimate for older peers, unsupported systems, and failed
or timed-out lookups. No configuration change is required.

Setup:

1. Create a Slack app with **Socket Mode** and the `/server-monitor` slash
   command. Give its app-level token the `connections:write` scope. Add the
   `commands` and `chat:write` bot scopes, then install the app in the workspace.
2. On Atlas, install the updated binary and enable `metrics_api` in the private
   `config.yml` with a random bearer token (`>= 32` characters) and LAN bind
   address (for example `listen_addr: "0.0.0.0:9109"` or `"<atlas-lan-ip>:9109"`).
   Add port `9109` to Atlas's PF ingress rules (`nodes/atlas/pf-ingress.conf`)
   so only Axis (`192.168.0.2`) and loopback can reach it, then restart the
   daemon on Atlas (`./server-monitor service restart`).
3. On Axis, add the `notifications.slack_commands` block to the private
   `config.yml` with the app-level token (`xapp-...`), bot token (`xoxb-...`),
   workspace ID, and the peer list pointing to Atlas's `/metrics` URL with the
   matching `auth_token` (see `config.example.yml`). Set `allowed_channels` to
   the ID of `#infra-health` to limit command access to that channel. The
   webhook for outgoing alerts is configured under `notifications.slack`.
4. Verify the authenticated endpoint from Axis before restarting Axis's daemon:

   ```bash
   curl -fsS -H "Authorization: Bearer <METRICS_AUTH_TOKEN>" http://<atlas-lan-ip>:9109/metrics
   ```

   `GET /metrics` (and the local `server-monitor metrics` CLI command) returns
   one JSON object with current CPU, RAM (percentage plus capacity when
   available), disk space usage (primary mount capacity plus all local mounted
   filesystems in `disks`), CPU/GPU temperature, GPU utilization (macOS
   accelerator telemetry), load, and uptime. Nothing from Slack is ever
   interpolated into a URL or shell command, and redirects are disabled so
   bearer tokens cannot leak.

   To enable on-demand disk purge (`/server-monitor purge [axis|atlas]` or
   `server-monitor purge`), configure `health.disk.purge` in the target host's
   private `config.yml` (`enabled: true` and an explicit `command` argv array
   executed directly without a shell, e.g.
   `["/usr/bin/tmutil", "thinlocalsnapshots", "/System/Volumes/Data", "100000000000", "4"]`
   on macOS). Remote peers reuse the same `metrics_api` bearer authentication on
   `POST /purge` (derived automatically from each peer's `/metrics` URL), and
   hosts without `health.disk.purge.enabled` safely report `not configured`.
   When enabling disk purge with Slack commands, set
   `notifications.slack_commands.allowed_users` so only authorized operators can
   invoke `purge`, restrict `metrics_api` port `9109` via host firewall rules,
   and ensure `peer_purge_timeout_seconds` exceeds the slowest peer's
   `health.disk.purge.timeout_seconds` plus 30 seconds.
5. Restart the daemon on Axis (`./server-monitor service restart`). The
   listener starts with `run` and reconnects with backoff on failures. On
   macOS 15+, when running as a user `LaunchAgent`, build with `make build`
   (which embeds `darwin/Info.plist` and signs the binary) and enable
   **Server Monitor** under **System Settings → Privacy & Security → Local
   Network** if LAN peer requests are blocked. To avoid re-enabling after
   future rebuilds, sign with a local Keychain Code Signing certificate via
   `MACOS_CODESIGN_IDENTITY="<cert-name>" make build`.

---

## Configuration

`server-monitor` reads its settings from `config.yml` and fills omitted values with built-in defaults. It also accepts `config.yaml` and supports `-config` for an explicit YAML path.

For a new installation, create an owner-only copy of the example configuration.

```bash
install -m 600 config.example.yml config.yml
```

### `config.yml` Reference

```yaml
server:
  name: "primary-server"
  check_interval_seconds: 5

cpu:
  spike:
    enabled: true
    threshold_percent: 85.0     # Alert if CPU exceeds 85%
    sustained_seconds: 15       # Must stay above 85% for 15s
    cooldown_minutes: 30        # Do not repeat alert for 30m
  plunge_drop:
    enabled: true
    delta_percent: 40.0         # Alert if CPU drops by >= 40%
    from_min_percent: 50.0      # Only if load was previously >= 50%
    window_seconds: 15          # Within a 15-second rolling window
    cooldown_minutes: 15
  floor_drop:
    enabled: false              # Disabled by default for idle servers
    threshold_percent: 5.0
    sustained_seconds: 30
    cooldown_minutes: 30
  top_processes_count: 5

health:
  memory:
    enabled: true
    threshold_percent: 90.0
    sustained_seconds: 15
    cooldown_minutes: 30
  disk:
    enabled: true
    threshold_percent: 85.0
    mount_point: "/"
    cooldown_minutes: 60
    purge:
      enabled: false            # Opt-in per host for `/server-monitor purge` and `POST /purge`
      command: []               # Direct execve argv array (no shell)
      timeout_seconds: 120
      cooldown_minutes: 5
  temperature:
    enabled: true
    cpu_threshold_celsius: 75.0 # Alert if CPU exceeds 75°C
    gpu_threshold_celsius: 75.0 # Alert if GPU exceeds 75°C
    sustained_seconds: 30       # Must stay above 75°C for 30s
    cooldown_minutes: 30        # Do not repeat alert for 30m
    # gpu_recovery_threshold_celsius: 72.0
    # gpu_recovery_sustained_seconds: 120

alerting:
  notify_on_recovery: true      # Send "RESOLVED" alert when CPU/memory normalizes
  notify_on_startup: true       # Send alert when daemon starts up
  notify_on_shutdown: true      # Enabled by default; sends alert on normal machine shutdown/reboot or clean daemon stop

heartbeat:
  enabled: true
  url: "https://hc-ping.com/YOUR-UUID-HERE"
  interval_seconds: 60

digest:
  enabled: true
  interval_hours: 24            # Daily health summary

metrics_api:
  enabled: false                # Enable on peer hosts (e.g. Atlas) for LAN /metrics polling
  listen_addr: "127.0.0.1:9109"
  auth_token: "YOUR_SHARED_METRICS_TOKEN"

logging:
  enabled: true
  file_path: "server-monitor.log" # Destination log file (relative or absolute)
  max_size_mb: 10               # Rotate when log exceeds 10 MB
  max_backups: 3                # Keep up to 3 rotated backups (.1, .2, .3)
  console: true                 # Also mirror output to stdout

notifications:
  telegram:
    enabled: true
    bot_token: "YOUR_TELEGRAM_BOT_TOKEN"
    chat_id: "YOUR_CHAT_ID"
  discord:
    enabled: false
    webhook_url: "https://discord.com/api/webhooks/..."
  slack:
    enabled: false
    webhook_url: "https://hooks.slack.com/services/..."
  slack_commands:             # Opt-in Socket Mode slash-command listener (see Slack section)
    enabled: false
    app_token: "xapp-..."
    bot_token: "xoxb-..."
    team_id: "T00000000"
    allowed_users: []
    allowed_channels: []
    command:
      name: "/server-monitor"
    peers:
      - name: "atlas"
        url: "http://192.168.0.4:9109/metrics"
        auth_token: "YOUR_SHARED_METRICS_TOKEN"
    peer_timeout_seconds: 15
    peer_purge_timeout_seconds: 150
  email:
    enabled: false
    smtp_host: "smtp.gmail.com"
    smtp_port: 587
    use_tls: true
    username: "user@example.com"
    password: "app-password"
    to_email: "operator@example.com"
  webhook:
    enabled: false
    url: "https://example.com/alerts"
```

### Migrating from environment settings

Before upgrading an existing service, move its settings from `.env`, shell exports, or the service environment into the YAML selected by `-config`. Copy the values into the existing sections and explicitly enable each active notification channel or heartbeat.

| Legacy setting | YAML field |
| :--- | :--- |
| `SLACK_WEBHOOK_URL` | `notifications.slack.webhook_url` |
| `SLACK_ENABLED` | `notifications.slack.enabled` |
| `TELEGRAM_BOT_TOKEN` or `BOT_TOKEN` | `notifications.telegram.bot_token` |
| `TELEGRAM_CHAT_ID` or `DEFAULT_CHAT_ID` | `notifications.telegram.chat_id` |
| `CPU_SPIKE_SUSTAINED_SECONDS` | `cpu.spike.sustained_seconds` |

Keep credentials in the private host config. After the upgraded service is running and test alerts succeed, remove the migrated Server Monitor entries from the old environment source.

---

## Service Management (`launchd` & `systemd`)

`server-monitor` includes built-in lifecycle management commands for both macOS (`launchd`) and Linux (`systemd`):

### Quick Service Management

```bash
# Inspect service state, PID, uptime, memory, and log paths:
./server-monitor service status

# Start the background service:
./server-monitor service start

# Stop the background service (sends graceful shutdown notification):
./server-monitor service stop

# Restart the background service:
./server-monitor service restart

# Completely stop and uninstall service definition:
./server-monitor service uninstall
```

### Installation

```bash
# macOS (LaunchAgent):
./server-monitor service install -path ~/Library/LaunchAgents/com.servermonitor.plist
./server-monitor service start

# Linux (systemd):
sudo ./server-monitor service install -path /etc/systemd/system/server-monitor.service
sudo systemctl daemon-reload
./server-monitor service start
```

> **Clean host shutdown delivery:** Generated `systemd` units order the daemon after `network-online.target` and `nss-lookup.target` with `TimeoutStopSec=15s` so alerts are sent before networking and DNS tear down (and classify normal host shutdown vs. reboot vs. manual daemon stop). Generated `launchd` plists set `ExitTimeOut` to `15` seconds. Existing hosts should re-run `service install` (and `systemctl daemon-reload` on Linux) after upgrading to pick up these settings.

---

## CLI Command Reference

```text
Usage:
  server-monitor <command> [flags]

Commands:
  check              Perform a single system health check and print metrics
  metrics            Print current metrics as a single JSON object (read-only)
  purge              Run the configured opt-in disk purge command and report reclaimed space
  test-alert         Send a test alert through configured notification channels
  run                Run the continuous monitoring daemon
  service <action>   Manage system service lifecycle (status, start, stop, restart, install, uninstall)

Global Flags:
  -config string     Path to config file (default: "config.yml")

Command Flags:
  purge:
    -json            Print purge result as JSON
  test-alert:
    -channel string  Specific channel to test (telegram, discord, slack, email, webhook)
  service install:
    -type string     Service manager type: "systemd" or "launchd" (auto-detected by default)
    -path string     File path to write service definition (prints to stdout if omitted)
    -user string     User to run service as (default: current user)
```

---

## Development & Testing

Run all unit and integration tests with Go's race detector:

```bash
go test -race -count=1 ./...
```

All network interactions in tests use hermetic in-memory transports (`http.RoundTripper`), guaranteeing 100% offline, deterministic testing with zero network socket requirements.
