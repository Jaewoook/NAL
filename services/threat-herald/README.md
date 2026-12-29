# Threat Herald (Axis Service)

Axis Docker Compose configuration for the standalone **`threat-herald`** autonomous AI security research & Korean Slack briefing agent (`/Users/jaewookahn/repos/threat-herald`).

## Network & Security Design

- **Outbound-only** (zero exposed ports): connects to `nginx_network` (to reach `aigateway:4000` and `searxng:8080`) and `db_network` (to reach shared `postgresql:5432`).
- **Hardened container**: `cap_drop: [ALL]`, `no-new-privileges:true`, `read_only: true`, ephemeral `tmpfs` at `/tmp` for heartbeat state, non-root UID `10001`.
- **LLM backend**: NAL AI Gateway (`http://aigateway:4000/v1`) defaulting to `Qwen 4 35B A3B (4Bit)`.
- **Persistence**: Dedicated role & database (`threat_herald`) inside Axis's shared PostgreSQL 16 (`services/db`).

## Setup on Axis

1. **Provision the PostgreSQL role and database**:
   Add `THREAT_HERALD_DB_USER`, `THREAT_HERALD_DB_PASS`, and `THREAT_HERALD_DB_NAME` to `services/db/.env`, then run:

   ```sh
   ./services/db/init/60-threat-herald.sh
   ```

2. **Build the standalone image** from the `threat-herald` repository:

   ```sh
   docker build -t threat-herald:latest ~/repos/threat-herald
   ```

3. **Create private environment config**:

   ```sh
   cp services/threat-herald/.env.example services/threat-herald/.env
   chmod 600 services/threat-herald/.env
   # Fill in THREAT_HERALD_DB_PASS, LLM_API_KEY, SLACK_BOT_TOKEN, and the 5 Slack channel IDs:
   #   SLACK_CHANNEL_VULNERABILITY (#threat-vulns)
   #   SLACK_CHANNEL_INCIDENT (#threat-incidents)
   #   SLACK_CHANNEL_SUPPLY_CHAIN (#threat-supply-chain)
   #   SLACK_CHANNEL_RESEARCH (#threat-research)
   #   SLACK_CHANNEL_GENERAL (#threat-general)
   #   DEFAULT_SLACK_CHANNEL_ID (optional fallback)
   ```

4. **Dry-run, verify Slack channels, and start**:

   ```sh
   docker compose --project-directory services/threat-herald run --rm threat-herald check-config
   docker compose --project-directory services/threat-herald run --rm threat-herald test-slack
   docker compose --project-directory services/threat-herald run --rm threat-herald run-once --dry-run
   ./manage-service start threat-herald
   ```

See [../../agent/rollouts.md](../../agent/rollouts.md) for the full deploy → health check → rollback runbook.
