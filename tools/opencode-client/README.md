# OpenCode Desktop Client on Axis

Connects MacBooks to the OpenCode server on **Axis** (`opencode serve` →
`127.0.0.1:4096`) through Cloudflare Tunnel + Access, with OpenCode Desktop —
no browser, no LAN exposure, no new listeners on Axis.

```
OpenCode Desktop app
  └─► http://127.0.0.1:14096          local caddy LaunchAgent (service.sh): injects
        ├─ CF-Access-Client-Id / -Secret headers   → passes Cloudflare Access
        └─ Authorization: Basic (opencode:<pw>)    → passes OpenCode Basic Auth
              └─► https://opencode.jaewook.dev    Tunnel + Access (Service Auth)
                    └─► host.docker.internal:4096 cloudflared on Axis
                          └─► opencode serve      127.0.0.1 only
```

The app itself cannot send custom headers, hence the local caddy terminator.

## Files

```
tools/opencode-client/
├── service.sh                                install/start/stop/restart/status/logs/uninstall
├── Caddyfile                                 tracked template; __PLACEHOLDERS__ only
├── me.jaewook.nal.caddy-opencode.plist       LaunchAgent template
├── .env.example                              secrets template → copy to .env (git-ignored)
└── README.md
```

`service.sh install` renders:

| Target | Mode | From |
| --- | --- | --- |
| `~/.config/caddy/opencode.Caddyfile` | 600 | `Caddyfile` + secrets |
| `~/Library/LaunchAgents/me.jaewook.nal.caddy-opencode.plist` | 600 | plist template |

---

## 1. One-time Cloudflare / Axis setup

Already done for `opencode.jaewook.dev`; only repeat per **new device** if you
want per-device tokens (recommended — enables individual revocation).

1. **Tunnel ingress** (`services/cloudflare-tunnel/data/hosts.yml`, must sit
   **above** the `*.jaewook.dev` wildcard):

   ```yaml
   - hostname: opencode.jaewook.dev
     service: http://host.docker.internal:4096
   ```

2. **Access application**: public hostname `opencode.jaewook.dev`.
3. **Service token** (Zero Trust → Access → Service Auth) + policy
   `Service Auth / Include / Service Token`, **attached to the application**.
4. ⚠️ **Access application → Edit → Advanced settings → CORS settings →
   enable "Bypass options requests to origin"**.

   Without this, every `POST` from the Desktop app fails: the app sends
   `Origin: oc://renderer`, so the browser issues CORS **OPTIONS preflight**
   requests, and **Access always 403s OPTIONS** (browsers never send
   credentials on preflight — by design). GETs work, POSTs die with
   `ClientError: Transport: Failed to fetch`. This is the #1 gotcha.

5. **Axis** (managed via `daemons/opencode-server/service.sh` or manual):

   ```sh
   OPENCODE_PASSWORD='<strong-random>' opencode serve --hostname 127.0.0.1 --port 4096
   ```

   Keep the same password across restarts — the client Caddyfile embeds it.

## 2. Per-device setup (MacBook)

```sh
git clone <this repo> && cd NAL
cp tools/opencode-client/.env.example tools/opencode-client/.env
chmod 600 tools/opencode-client/.env
$EDITOR tools/opencode-client/.env      # CF_ACCESS_CLIENT_ID/_SECRET, OPENCODE_PASSWORD
./tools/opencode-client/service.sh install
```

`install` pre-validates token + password against the live server and aborts
with an actionable message (401-OpenCode / 401-Cloudflare / 403 / redirect)
before writing anything. If a brew-managed caddy is holding port 14096, it
stops `brew services caddy` before taking over the port (unrelated processes
on port 14096 are reported and left untouched).

Then: **OpenCode Desktop → add server → `http://127.0.0.1:14096`**.

Day-2 commands:

```sh
./tools/opencode-client/service.sh status     # PID + terminator health + hints
./tools/opencode-client/service.sh restart    # re-render .env secrets (if present) + reload
./tools/opencode-client/service.sh logs       # tail stdout, stderr, and caddy access log
./tools/opencode-client/service.sh uninstall
```

It never touches `~/.cloudflared/` or `/etc/hosts`.

## 3. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| App: `서버에 연결할 수 없음` immediately | app pointed at `https://opencode.jaewook.dev` directly (no header injection possible) | Use `http://127.0.0.1:14096`; delete any `https://...` server entries |
| `ClientError: Transport: Failed to fetch` only when opening a session | OPTIONS preflight blocked by Access (CORS bypass off) | Section 1.4. Confirm: `service.sh logs` (includes `caddy-access.log`) shows OPTIONS→403 |
| `status` shows `401` (OpenCode) | wrong OpenCode password / Axis server restarted with a regenerated password | Fix on Axis: `curl -u opencode:<pw> http://127.0.0.1:4096/api/info`, update `.env`, then `service.sh restart` |
| `status` shows `401` (Cloudflare) or `403` | service token invalid/revoked/expired, or Service Auth policy detached | Re-issue token / re-attach policy; Client ID is the `...​.access` value, not the policy token ID; update `.env` and `service.sh restart` |
| Response body mentions error code `1003` | `Host` header lost → Cloudflare sees a bare IP | Keep `header_up Host __HOSTNAME__` in Caddyfile |
| Stream freezes mid-response | SSE buffered | `flush_interval -1` (already in template) — confirm it survived edits |
| `opentunnel.xyz` / LAN exposure temptation | — | Policy: never `opencode pair --remote`, never bind `0.0.0.0` |

Useful one-liners:

```sh
# full path, bypassing the local terminator
curl -i https://opencode.jaewook.dev/api/info \
  -H "CF-Access-Client-Id: $CF_ACCESS_CLIENT_ID" \
  -H "CF-Access-Client-Secret: $CF_ACCESS_CLIENT_SECRET" \
  -u "opencode:$OPENCODE_PASSWORD"

# local terminator (200 expected)
curl -i http://127.0.0.1:14096/api/info

# OPTIONS preflight through the terminator (204 + access-control-* expected)
curl -si -X OPTIONS -H 'Origin: oc://renderer' \
  -H 'Access-Control-Request-Method: POST' \
  -H 'Access-Control-Request-Headers: content-type' \
  http://127.0.0.1:14096/api/worktree/refresh
```

## 4. Security notes

- The terminator explicitly binds `127.0.0.1` (`http://127.0.0.1:14096` + `bind 127.0.0.1`),
  disables Caddy's admin API (`admin off`), and rejects unexpected browser `Origin`
  headers (only requests with no `Origin`, `oc://renderer`, or `http://127.0.0.1:14096`
  are proxied) to prevent LAN exposure, DNS rebinding, and browser localhost CSRF.
- The service token + password live in `~/.config/caddy/opencode.Caddyfile` (mode `600`)
  and `tools/opencode-client/.env` (git-ignored; keep mode `600`) on each MacBook.
  Revoke a device by disabling its token in Zero Trust.
- Rotate immediately whenever a token is pasted into chat/logs/shared screens,
  update `.env`, and run `service.sh restart` (or `service.sh install`) to re-render.
- Axis keeps its `127.0.0.1` binding; Access + OpenCode password are the only
  gates. Do not expose 4096 on the LAN.
