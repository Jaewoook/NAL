# Live rollout runbooks

Rehearsed deploy → health check → rollback procedures for live services.
Rehearse in this order for any service: offline checks, dry-run, deploy,
health check, and only then consider the change rolled out.

## Web Search (SearXNG, Docker Compose on Axis)

**Owner path**: `services/websearch/` managed by `./manage-service`
(compose stack, container `searxng`, internal-only on `nginx_network`).

### Deploy

```sh
# 1. Offline: config assertions + repo checks (no live impact)
bash services/websearch/test-websearch-config.sh
scripts/verify --component services/websearch

# 2. Apply (re)create with the current compose file
./manage-service restart websearch
```

### Health check

```sh
# Container is up and healthy
docker ps --filter name=searxng --format '{{.Status}}'   # "Up ..." (not Restarting)

# Search API answers from inside the network (the Open WebUI path)
docker exec searxng wget -qO- 'http://localhost:8080/search?q=test&format=json' \
  | grep -q '"results"' && echo HEALTHY

# Open WebUI grounding still works: ask it something needing search.
```

### Rollback

The image is pinned in `compose.yml`, so rollback is config-only:

```sh
git -C ~/repos/NAL log --oneline -5 -- services/websearch   # find the last good commit
git -C ~/repos/NAL diff HEAD -- services/websearch          # see what changed
git -C ~/repos/NAL checkout <good> -- services/websearch/compose.yml services/websearch/settings.yml
./manage-service restart websearch
# Re-run the health check above.
```

State lives in the container only (no volumes); a restart is stateless.
If the service was healthy before the change and unhealthy after, restore
the files and restart — that fully reverts.

## Server Monitor (Go daemon)

**Owner path**: `daemons/server-monitor/` with `manage.sh` and `Makefile`;
runs as a service (systemd unit or launchd agent) on each target node.

### Deploy

Before upgrading from a build that accepted environment overrides, populate the
private YAML file already selected by the service's `-config` flag. Move active
credentials and settings from the deployment environment into the YAML file.
Enable Slack under `notifications.slack` and set `webhook_url` there. Keep the
file owner-only and back it up privately before editing.

```sh
# 1. Offline: verifier runs the package's own build/test suite
scripts/verify --component daemons/server-monitor

# 2. Build (stamps the version) and check the binary
cd daemons/server-monitor
make build && ./server-monitor version

# 3. On the target node: replace the binary and restart the service
./manage.sh <name> stop
# (copy the new binary into place — same path as the running one)
./manage.sh <name> start
```

### Health check

```sh
./manage.sh <name> status            # service reports running
tail -20 server-monitor.log          # sampling lines, no errors
# Dead-man's switch: the configured Healthchecks.io/BetterStack ping
# arrives within one heartbeat interval (check the monitor's page).
# Verify the configured Slack destination from the daemon directory.
./server-monitor test-alert -config config.yml -channel slack
```

### Rollback

Keep the previous binary as `<binary>.previous` when deploying:

```sh
mv server-monitor server-monitor.new && mv server-monitor.previous server-monitor
./manage.sh <name> stop && ./manage.sh <name> start
# Restore the private config.yml and previous service settings from their
# backups if the rollback includes configuration changes.
# Re-run the health check.
```

## Volume backups (pre-change safety net)

Before any change that could touch volume data (Open WebUI, main DB,
auth), take a verified backup and confirm the restore path with
`--dry-run` first:

```sh
./batch/backup-volumes.sh <volume>
./batch/restore-volumes.sh --dry-run <volume>
```

See [../batch/README.md](../batch/README.md) for setup and scheduling.

## Threat Herald (Docker Compose on Axis)

**Owner path**: `services/threat-herald/` managed by `./manage-service`
(standalone image `threat-herald:latest` built from `~/repos/threat-herald`;
outbound-only on `nginx_network` and `db_network`, backed by shared PostgreSQL
`services/db`, AI Gateway `services/aigateway`, and SearXNG `services/websearch`).

### Deploy

```sh
# 1. Offline: verify both repositories before live rollout
~/repos/threat-herald/scripts/verify
scripts/verify

# 2. Tag previous image for quick rollback (if present) and build updated image
docker image inspect threat-herald:latest >/dev/null 2>&1 \
  && docker tag threat-herald:latest threat-herald:previous
docker build -t threat-herald:latest ~/repos/threat-herald

# 3. Provision DB role/database (idempotent) if first rollout
./services/db/init/60-threat-herald.sh

# 4. Dry-run verification without posting to live Slack
docker compose --project-directory services/threat-herald run --rm threat-herald check-config
docker compose --project-directory services/threat-herald run --rm threat-herald run-once --dry-run

# 5. Start or restart the polling container
./manage-service restart threat-herald
```

### Health check

```sh
# Container is up and healthy (heartbeat freshness checked by HEALTHCHECK)
docker ps --filter name=threat-herald --format '{{.Status}}'

# Inspect recent polling logs
docker logs --tail 50 threat-herald

# Verify Slack delivery (sends a test Block Kit message to the configured channel)
docker exec threat-herald threat-herald test-slack
```

### Rollback

```sh
# Restore previous image tag and config files
docker tag threat-herald:previous threat-herald:latest
git -C ~/repos/NAL checkout <good> -- services/threat-herald/compose.yml services/threat-herald/threat-herald.yaml
./manage-service restart threat-herald
# Re-run the health check above.
```

## AI Gateway (LiteLLM Proxy, Docker Compose on Axis + Signed Webhook Daemon)

**Owner path**: `services/aigateway/` (Docker Compose container `aigateway` on
`nginx_network` + `db_network`) and `daemons/aigateway-deploy/` (macOS
LaunchAgent on Axis handling automated `config.yaml` deploys on `main` merge).

### Automated Deploy (Normal Model Updates)

1. Edit `services/aigateway/config.yaml` (both `model_list` and
   `litellm_settings.public_model_groups`) and open a PR against `main`.
2. Confirm **AI Gateway Config CI** passes (`validate-config.py` + unit tests).
3. Merge the PR. **AI Gateway Deploy** calls Axis's signed webhook daemon, which
   validates the `main` commit's `config.yaml` against Atlas oMLX `/v1/models`,
   atomically updates `AIGATEWAY_CONFIG_PATH`, recreates `aigateway`, checks
   `/health/liveliness`, `/health/readiness`, and optional `/v1/models`, and
   posts the outcome to GitHub Actions and Slack.

### Manual Deploy / Fallback

```sh
# 1. Offline + live oMLX validation on Axis (no live impact)
python3 services/aigateway/scripts/validate-config.py \
  services/aigateway/config.yaml \
  --check-omlx-url "http://<atlas-ip>:8000/v1"

# 2. Update the managed runtime config (when AIGATEWAY_CONFIG_PATH is enabled)
cp services/aigateway/config.yaml ~/.local/state/nal-aigateway-deploy/active-config.yaml

# 3. Recreate container
docker compose --project-directory services/aigateway up -d --force-recreate aigateway
```

### Health check

```sh
# Container running and healthy
docker ps --filter name=aigateway --format '{{.Status}}'

# Liveness & readiness probes (no auth required)
curl -fsS http://127.0.0.1:4000/health/liveliness
curl -fsS http://127.0.0.1:4000/health/readiness

# Webhook daemon status on Axis
./manage-daemon.sh status aigateway-deploy
```

### Rollback

The webhook daemon automatically restores
`~/.local/state/nal-aigateway-deploy/previous-config.yaml` and recreates
`aigateway` if post-deploy health checks fail. For manual rollback:

```sh
cp ~/.local/state/nal-aigateway-deploy/previous-config.yaml \
   ~/.local/state/nal-aigateway-deploy/active-config.yaml
docker compose --project-directory services/aigateway up -d --force-recreate aigateway
# Re-run the health check above.
```
