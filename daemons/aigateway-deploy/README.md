# AI Gateway Signed Deploy Webhook Daemon (`aigateway-deploy`)

Loopback-only macOS LaunchAgent on **Axis** that receives HMAC-SHA256 signed deployment triggers from GitHub Actions ([`.github/workflows/aigateway-deploy.yml`](../../.github/workflows/aigateway-deploy.yml)) whenever `services/aigateway/config.yaml` is merged into `main`.

## Architecture & Security Model

1. **Public-repo safe trigger**: GitHub Actions only runs on `push` to `main` (`services/aigateway/config.yaml`) or manual `workflow_dispatch` on `refs/heads/main` — never on pull requests.
2. **Loopback bind + Cloudflare Tunnel ingress**: `server.py` binds exclusively to `127.0.0.1:18420`. External requests enter via Cloudflare Tunnel → Nginx Proxy Manager (or `cloudflared` → `host.internal:18420` on OrbStack), so the port is never exposed on the LAN.
3. **HMAC-SHA256 + anti-replay**: Both `POST /deploy` and `GET /deploy/<job_id>` must carry `X-Deploy-Timestamp`, `X-Deploy-Nonce`, and `X-Deploy-Signature` (`sha256=<hmac>` over `<METHOD>\n<PATH>\n<timestamp>.<nonce>.<body>`). Requests outside `REPLAY_WINDOW_SECONDS` (default `300s`) or with reused nonces are rejected with `401`.
4. **Cloudflare 100s timeout safety (async jobs)**: `POST /deploy` returns `202 Accepted` with a `job_id` immediately, and GitHub Actions polls signed `GET /deploy/<job_id>` every 3 seconds until completion. Every HTTP request finishes in <1s, avoiding Cloudflare's 100-second HTTP 524 origin timeout even during a full health timeout + rollback.
5. **Zero trust in request body**: The daemon never takes YAML content from the webhook body. It queries the GitHub API to verify the requested commit belongs to `main`, then fetches `services/aigateway/config.yaml` directly from GitHub by immutable commit SHA.
6. **Pre-deploy validation & Atlas oMLX check**: Before touching the live container, the daemon runs [`services/aigateway/scripts/validate-config.py`](../../services/aigateway/scripts/validate-config.py) to verify YAML syntax, duplicate keys, schema, `public_model_groups` consistency, and that every Atlas-routed model actually exists in Atlas oMLX `GET /v1/models`. On macOS 15+, if the LaunchAgent hits Local Network privacy blocks (`Errno 65: No route to host`), `OMLX_CHECK_VIA_DOCKER=auto` automatically probes Atlas via `docker exec -i aigateway` (or an ephemeral `docker compose run --rm --no-deps -T` container if `aigateway` is stopped), passing credentials over stdin rather than process arguments.
7. **Isolated runtime path**: Deployed configs are written atomically to `~/.local/state/nal-aigateway-deploy/active-config.yaml` (mounted via `${AIGATEWAY_CONFIG_PATH:-./config.yaml}` in [`services/aigateway/compose.yml`](../../services/aigateway/compose.yml)), leaving `~/repos/NAL` untouched.
8. **Health check & automatic rollback**: After recreating `aigateway`, the daemon probes `/health/liveliness`, `/health/readiness`, and (when `AIGATEWAY_API_KEY` is set) `/v1/models`. On failure, it restores the last known-good `previous-config.yaml`, recreates `aigateway`, sends a Slack alert, and reports HTTP `500` in the job result so GitHub Actions marks the deploy failed.

---

## 1. Axis Setup

1. Create `daemons/aigateway-deploy/.env` from `.env.example`:
   ```bash
   cp daemons/aigateway-deploy/.env.example daemons/aigateway-deploy/.env
   chmod 600 daemons/aigateway-deploy/.env
   ```
2. Generate a shared HMAC secret (`>= 32` chars) and set it in `daemons/aigateway-deploy/.env`:
   ```bash
   openssl rand -hex 32
   ```
   Fill in at minimum:
   - `DEPLOY_WEBHOOK_SECRET`
   - `OMLX_API_BASE` (e.g. `http://<atlas-lan-ip>:8000/v1`)
   - `SLACK_WEBHOOK_URL` (optional, recommended for deploy/rollback notifications)
   - `AIGATEWAY_API_KEY` (optional, recommended — use a key with access to all models such as `LITELLM_MASTER_KEY` so `/v1/models` can verify every configured model loaded)
3. Install and start the LaunchAgent via `manage-daemon.sh` (automatically seeds `~/.local/state/nal-aigateway-deploy/active-config.yaml` if missing):
   ```bash
   ./manage-daemon.sh install aigateway-deploy
   ./manage-daemon.sh status aigateway-deploy
   ```
4. Add `AIGATEWAY_CONFIG_PATH` to `services/aigateway/.env` so manual `./manage-services.sh restart aigateway` runs keep mounting the deployed config:
   ```dotenv
   AIGATEWAY_CONFIG_PATH=/Users/<user>/.local/state/nal-aigateway-deploy/active-config.yaml
   ```

---

## 2. Cloudflare Tunnel & Nginx Proxy Manager Setup

Both `cloudflare-tunnel-daemon` and `nginx-proxy` run inside Docker containers (OrbStack on Axis). Do **not** point them at `http://127.0.0.1:18420` (inside a container, `127.0.0.1` is the container itself). Instead, forward to **`host.internal:18420`**, which OrbStack routes to the macOS host's `127.0.0.1:18420` without exposing the port on the LAN.

1. **Nginx Proxy Manager (recommended — automatically covered by `*.jaewook.dev` in [`services/cloudflare-tunnel/data/hosts.yml`](../../services/cloudflare-tunnel/data/hosts.yml))**:
   - Create a Proxy Host for `aigateway-deploy.jaewook.dev`:
     - Scheme: `http`
     - Forward Hostname / IP: `host.internal`
     - Forward Port: `18420`
     - SSL: Force SSL, HTTP/2 Support
     - **No** Authentik `auth_request` (GitHub Actions authenticates every `/deploy` and `/deploy/<job_id>` request with HMAC-SHA256)
2. *(Alternative)* **Direct `cloudflared` ingress rule** in `services/cloudflare-tunnel/data/hosts.yml`:
   ```yaml
   - hostname: aigateway-deploy.jaewook.dev
     service: http://host.internal:18420
   ```
3. Verify health over HTTPS (and verify unsigned `/deploy` returns `401`):
   ```bash
   curl -fsS https://aigateway-deploy.jaewook.dev/health
   # {"status": "ok"}
   curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' https://aigateway-deploy.jaewook.dev/deploy
   # 401
   ```

---

## 3. GitHub Repository Secrets

In `https://github.com/Jaewoook/NAL/settings/secrets/actions`, add:

| Secret Name | Value |
| --- | --- |
| `AIGATEWAY_DEPLOY_WEBHOOK_URL` | `https://aigateway-deploy.jaewook.dev/deploy` |
| `AIGATEWAY_DEPLOY_WEBHOOK_SECRET` | Exact same secret set in `daemons/aigateway-deploy/.env` |

---

## 4. Operations & Logs

```bash
./manage-daemon.sh status aigateway-deploy
./manage-daemon.sh restart aigateway-deploy
./daemons/aigateway-deploy/service.sh logs
```

To re-trigger a deployment manually after an Axis outage (or after downloading a missing model on `ml.jaewook.dev`), run the **AI Gateway Deploy** workflow on `main` from the GitHub Actions tab (`workflow_dispatch`).
