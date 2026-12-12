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
