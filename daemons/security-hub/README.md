# NAL Security Hub

Security Hub gives you one dashboard for software inventory, vulnerabilities, and updates across NAL hosts. Run a central Hub and add lightweight Agents when you want to monitor other machines.

- **Inventory and updates** for Docker Compose services, Homebrew and APT packages, and macOS. Floating Docker tags are checked by image digest. Homebrew scans also flag broken library links.
- **Security and support** checks through OSV, optional Trivy image scans, and end-of-life warnings. The **Host Daemons & macOS** tab shows known services by node as **Running**, **Stopped**, or **Unknown** when runtime status can't be verified.
- **Operator-controlled updates** with version selection, optional volume backups, and automatic rollback for eligible critical Docker services that fail health checks.
- **Live scan and task logs** with local storage while PostgreSQL is unavailable. Sign in with Authentik OIDC, a registered passkey, or a short-lived recovery link.

## Set up the Hub

1. From the repository root, create the Hub configuration and build the binary and dashboard. The build requires Go, Node.js, and Yarn.

   ```sh
   cd daemons/security-hub
   cp config.hub.example.yml config.hub.yml
   make build
   ```

2. Edit `config.hub.yml`.

   - Generate `auth.session_secret` with `openssl rand -hex 32`. If you plan to add Agents, generate a separate value for `agent_token` and share that value with each Agent.
   - Set `web.public_url` to the URL you will open in your browser. For a local setup, use `http://localhost:10311` and set `auth.rp_id` to `localhost` for passkeys.
   - To persist task history in PostgreSQL, start the [database stack](../../services/db), keep its loopback port mapping, and match `database.db_user` and `database.db_pass` to `SECURITY_HUB_DB_USER` and `SECURITY_HUB_DB_PASS` in `services/db/.env`. Run `./security-hub hub db init` with the database running. The Hub can also run with its local spool.

3. Start the Hub. From another terminal in the same directory, generate a sign-in link and open it within five minutes.

   ```sh
   ./security-hub hub run
   # In a second terminal, from daemons/security-hub
   ./security-hub hub auth login-link
   ```

4. Select **Scan Now** in the dashboard, or run `./security-hub hub scan` for a one-off CLI scan.

## Add an Agent

On a macOS or Linux Agent host, run these commands from the repository root:

```sh
cp daemons/security-hub/config.agent.example.yml daemons/security-hub/config.agent.yml
./manage-daemon.sh build security-hub-agent
```

In `config.agent.yml`, set `hub_url` to the Hub URL reachable from this host and set `agent_token` to the same value used by the Hub. Set `node_name` if you prefer a name other than the hostname.

Start the Agent in the foreground for initial setup, or [install it as a service](#manage-background-services).

```sh
cd daemons/security-hub
./build/security-hub-agent agent run
```

Agents announce themselves and poll the Hub for work over outbound HTTP. They need outbound access to the Hub URL. On the Hub dashboard, open **Manage Nodes** and approve the pending Agent. It will then appear in the node filter and be included in scans.

Use `./build/security-hub-agent agent scan` from `daemons/security-hub` to scan only the Agent host. On the Hub, `./security-hub hub node list` lists registered nodes and `./security-hub hub node remove <node-name>` removes one.

## Manage background services

Run the following from the repository root on the host where the service will run. Stop any foreground instance before starting it as a service.

| Target | Service manager | Configuration |
| --- | --- | --- |
| `security-hub` | macOS launchd | `daemons/security-hub/config.hub.yml` |
| `security-hub-agent` | macOS launchd or Linux systemd | `daemons/security-hub/config.agent.yml` |

```sh
target=security-hub          # Use security-hub-agent on an Agent host
./manage-daemon.sh build "$target"
./manage-daemon.sh install "$target"
./manage-daemon.sh start "$target"
./manage-daemon.sh status "$target"
```

Use `./manage-daemon.sh stop "$target"` or `./manage-daemon.sh uninstall "$target"` to stop or remove the service. Use your login account for a macOS LaunchAgent. On Linux, the Agent uses a system unit when it can write to the system unit directory and a user unit otherwise. Use the same account and privilege level for subsequent lifecycle commands.

Use `./manage-daemon.sh restart "$target"` to restart the installed service. The agent build writes `daemons/security-hub/build/security-hub-agent`. Reinstall an existing agent service to point it at that binary.

## Use the dashboard

- Use the node filter to inspect one host. **Scan Now** runs asynchronously and streams progress. If a scan is already running, the UI shows the active scan.
- Choose an update version or skip a release. Stateful Docker updates can run the [volume backup script](../../batch/backup-volumes.sh) first. With automatic rollback enabled, eligible critical Docker updates that fail health verification restore the previous Compose configuration and image. The default verification window is 60 seconds.
- Open **Task Logs & Audit Console** for live output and task history. Logs are written to the local spool first and sync to PostgreSQL when it is available.

## Configuration reference

Start with the [Hub template](./config.hub.example.yml) or [Agent template](./config.agent.example.yml). Each mode reads its own file. Environment variables override the corresponding YAML settings.

| Setting | Common environment overrides |
| --- | --- |
| Node name | `SECURITY_HUB_NODE_NAME` / `NODE_NAME` |
| Shared Agent token | `SECURITY_HUB_AGENT_TOKEN` / `NODE_TOKEN` |
| Hub URL used by Agents | `SECURITY_HUB_URL` / `HUB_URL` |
| Agent URL metadata | `SECURITY_HUB_ADVERTISE_URL` / `AGENT_ADVERTISE_URL` |
| Hub listen address and port | `SECURITY_HUB_HOST`, `SECURITY_HUB_PORT` / `PORT` |
| Dashboard public URL | `SECURITY_HUB_PUBLIC_URL` |
| Session signing key | `SESSION_SECRET` / `NEXTAUTH_SECRET` |
| PostgreSQL database, user, and password | `SECURITY_HUB_DB_NAME`, `SECURITY_HUB_DB_USER`, `SECURITY_HUB_DB_PASS` (aliases `PG_DB`, `PG_USER`, `PG_PASS`) |
| Local data and log spool | `SECURITY_HUB_DATA_DIR` (default `data`) |
| Pre-update volume backup destination | `SECURITY_HUB_BACKUP_REMOTE` / `NAL_BACKUP_REMOTE`, `SECURITY_HUB_BACKUP_EXCLUDE` / `NAL_BACKUP_EXCLUDE`, `SECURITY_HUB_BACKUP_LOCAL_DIR` |

### Pre-update volume backups

Configure the node running the update. `updater.stateful_volumes` maps a project directory to space-separated Docker volume names. An explicit list takes precedence over discovery. For existing nginx-proxy configurations, include both `nginx_proxy_data nginx_proxy_letsencrypt` to protect certificates as well as application data.

Without an explicit list, Security Hub uses the selected service's named mounts from the resolved Compose project. Bind mounts and anonymous volumes are outside this backup. `updater.backup_exclude` removes exact, space-separated Docker volume names from both destinations. For a Compose key `data` resolved to `app_data`, exclude `app_data`. An empty selection skips backup. A failed lookup or backup of a required volume stops the update.

Set `updater.backup_remote` to an rclone destination for off-host backups. A remote failure aborts the update. With no remote, the daemon saves private, verified archives under `updater.backup_local_dir` (default `<database.data_dir>/backups`). Use a dedicated directory owned by the daemon with mode `0700`. The local helper uses `alpine:3.23` with a five-minute limit per volume. Preload that tag on hosts without registry access. Backups reserve at least one third of the remaining task deadline for the update. These live filesystem archives do not guarantee database consistency or protect against loss of the host. Use application-specific backups where needed.

**Restore a trusted local archive** into a fresh volume on the same Docker host. Substitute the exact archive path from the task log. Check the extracted data before switching the service to the recovered volume through its normal deployment procedure. The batch restore script expects an rclone destination.

```sh
archive=/absolute/path/to/backup.tar.gz
gzip -t "$archive" &&
  tar -tzf "$archive" >/dev/null &&
  recovered=$(docker volume create) &&
  printf 'Recovery volume %s\n' "$recovered" &&
  docker run --rm -i -v "$recovered:/volume" alpine:3.23 tar xzf - -C /volume < "$archive"
```

**Retention** is manual. Monitor free space on the update node, keep a tested recovery copy off-host, and remove superseded archives only after verifying the replacements. Security Hub does not prune these files.

### Optional integrations

- **Authentik OIDC.** Create a confidential client with the redirect URI `<public-url>/api/auth/oidc/callback`. Set `auth.oidc_issuer`, `auth.oidc_client_id`, `auth.oidc_client_secret`, and `auth.redirect_url`. The issuer, client ID, and secret also support the corresponding `AUTHENTIK_*` or `OIDC_*` environment variables. Register a passkey after your first sign-in for direct login when the identity provider is unavailable.
- **Email alerts.** Configure SMTP under `notifications.email` and set `enabled: true`. The `EMAIL_*` and `SMTP_*` environment variables can supply connection details and addresses. Alerts are delivered as `multipart/alternative` HTML and plain-text emails grouped by host with severity-coded headers (red for Critical/High CVEs, yellow for EoL/linkage findings, orange for rollbacks, blue for test alerts) and direct links to `web.public_url` when configured. Run `./security-hub hub test-alert` to check delivery.
- **Git commits after Docker updates.** Configure the author and signing key under `updater.git`. Set `updater.git.enabled: false` or `SECURITY_HUB_GIT_COMMIT_ENABLED=false` to disable automatic commits after successful updates.

#### Sample email alerts

Critical / High security scan alert:

<img src="./assets/email-scan-alert.png" alt="NAL Security Hub critical and high scan alert email" width="640">

EoL / broken linkage scan alert:

<img src="./assets/email-warning-alert.png" alt="NAL Security Hub EoL and broken linkage scan alert email" width="640">

Automatic rollback alert:

<img src="./assets/email-rollback-alert.png" alt="NAL Security Hub rollback alert email" width="560">

### Troubleshooting

- **Agent missing from Manage Nodes.** Check its service status and logs, confirm it can reach `hub_url`, and verify the token matches the Hub.
- **Node connection test asks for an Agent URL.** That form probes a direct HTTP endpoint. For the bundled outbound-polling Agent, approve the announcement under **Manage Nodes**.
- **No Docker or package results for a host.** Check that its Docker engine or package manager is available. The scanner skips unavailable components and continues inventorying the host.
- **PostgreSQL is offline.** Task history remains available from the local spool and syncs after PostgreSQL returns.
