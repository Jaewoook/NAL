# Atlas oMLX Host Daemon & Ingress Firewall Setup

This directory contains the host configuration files for running **oMLX** bare-metal on **Atlas** (Apple Silicon M5 Max Mac Studio, 128GB Unified Memory).

## Architecture & Security Model

- **Atlas**: Dedicated ML inference node running `omlx` natively bare-metal on port `8000`.
- **Axis (`192.168.0.2`)**: Primary control plane node (Mac Mini) running the AI Gateway and orchestrators.
- **Service Management**: Managed as a native macOS user **LaunchAgent** (`~/Library/LaunchAgents/ai.omlx.server.plist`) with automatic supervision (`KeepAlive: true`).
- **Network Ingress Policy**: Port `8000` on Atlas is strictly restricted to Axis (`192.168.0.2`) via macOS Packet Filter (`pfctl`). All other inbound traffic to port 8000 is blocked at the kernel network filter level.
- **Dashboard access (Cloudflare Tunnel → Nginx Proxy Manager → Authentik)**: the flow is *hostname → Authentik login (if needed) → oMLX dashboard, no key prompt* — implemented with **config only**: the proxy host's `location = /admin` (behind the authentik template's `auth_request`) internally `proxy_pass`es to oMLX's built-in `GET /admin/auto-login`, which sets the 24 h `omlx_admin_session` cookie and lands on the dashboard. oMLX itself cannot skip the dashboard key on a network bind (0.8.5: admin auth = session cookie or main key only; upstream declined Authentik/OIDC, jundot/omlx #618/#1953), which is why the proxy — never the user — submits the key, and why the key never appears in a browser-visible redirect (server-side URI rewrite, not a 30x). **Nothing on the server changes**: the API key (`omlx-local`) stays enabled for inference and admin, and `allow_unauthenticated_inference` stays off — the goal is only that the administrator never has to type the key to open the console.
  **Key storage**: the LaunchAgent keeps passing `--api-key omlx-local` (it takes precedence over `~/.omlx/settings.json`). The value is visible in git history **by decision**: Atlas port 8000 is pfctl-restricted to Axis and the dashboard is only reachable behind Authentik, so the real exposure surface is nil.

### Configuring the dashboard SSO auto-login in NPM (web console only)

No server-side or container-file changes. Everything is the oMLX proxy host's
**Advanced** tab (which already carries the authentik proxy template — keep all
of it: `proxy_buffers`, `port_in_redirect off`, `location = /` → 302 `/admin`,
`location /`, `location /outpost.goauthentik.io`, `@goauthentik_proxy_signin`).

1. Remove any `map { … }` block from the Advanced tab — `map` is an http{}-only
   directive and nginx rejects it in the injected server{} context (reload fails
   and the host goes down).
2. Append these two locations (path must not collide with NPM-generated ones):

   ```nginx
   # oMLX dashboard SSO: authenticated /admin requests are proxied, server-side,
   # straight into oMLX's built-in auto-login. Variable proxy_pass => nginx sends
   # the rewritten URI upstream, so the key never reaches the browser
   # (no redirect chain, no access-log entry with the key). The access-phase
   # auth_request gates the content-phase proxy_pass: unauthenticated requests
   # go to @goauthentik_proxy_signin and can never hit the key.
   location = /admin {
       auth_request     /outpost.goauthentik.io/auth/nginx;
       error_page       401 = @goauthentik_proxy_signin;
       auth_request_set $auth_cookie $upstream_http_set_cookie;
       add_header       Set-Cookie $auth_cookie;

       proxy_pass       $forward_scheme://$server:$port/admin/auto-login?key=omlx-local&redirect=/admin/dashboard;
       proxy_http_version 1.1;
       proxy_set_header Host $host;
       proxy_set_header X-Forwarded-Proto $x_forwarded_proto;
       proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
       auth_request_set $authentik_username $upstream_http_x_authentik_username;
       proxy_set_header X-authentik-username $authentik_username;
   }

   # Keep the auto-login endpoint off the public surface (external requests get
   # 404; nginx's internal proxying above still works, and the key stays out of
   # oMLX's own logs).
   location = /admin/auto-login {
       internal;
   }
   ```

   `location = /admin` covers exactly `/admin`; entry is via `/` (the template's
   302) or the Authentik tile. If you want `/admin/…` deep links to auto-login
   too, change it to the prefix form `location /admin`.
3. Authentik: launcher tile Launch URL = `https://ml.jaewook.dev/admin`
   (keyless — the outpost proxy provider drops query strings on the post-login
   redirect, goauthentik/authentik #24966). Apply the same snippet to
   `omlx.home.jaewook.me` if that hostname terminates in this NPM stack.
4. Verify: signed-in → dashboard; incognito → Authentik login → dashboard;
   logged-out `/admin` → Authentik login (never the dashboard); direct
   `/admin/auto-login` → 404; LiteLLM chat still authenticates with the key.
5. If the key is ever rotated, update `--api-key` in the plist **and** the
   `key=` in this snippet together (the flag overrides `settings.json`).

---

## 1. Quick Start: Service Lifecycle Management

The included [`service.sh`](./service.sh) script manages the LaunchAgent lifecycle:

```bash
# Check daemon status, port 8000 reachability, and loaded models
./daemons/omlx/service.sh status

# Register, configure, and bootstrap the LaunchAgent
./daemons/omlx/service.sh install

# Start, Stop, or Restart the service
./daemons/omlx/service.sh start
./daemons/omlx/service.sh stop
./daemons/omlx/service.sh restart

# Tail stdout and stderr logs in real time
./daemons/omlx/service.sh logs

# Unregister and remove the LaunchAgent
./daemons/omlx/service.sh uninstall
```

---

## 2. Manual Setup (Without `service.sh`)

If configuring macOS `launchd` manually without the helper script:

1. **Prerequisites**:
   Ensure `omlx` is installed on Atlas (typically via Homebrew):
   ```bash
   which omlx  # Expects /opt/homebrew/bin/omlx
   ```

2. **Create User Log and LaunchAgent Directories**:
   ```bash
   mkdir -p ~/Library/Logs/omlx ~/Library/LaunchAgents
   ```

3. **Generate User Plist**:
   Substitute placeholder paths and copy the plist to your user `LaunchAgents`:
   ```bash
   sed -e "s|__OMLX_BIN__|$(which omlx)|g" \
       -e "s|__HOME__|$HOME|g" \
       ai.omlx.server.plist > ~/Library/LaunchAgents/ai.omlx.server.plist

   chmod 644 ~/Library/LaunchAgents/ai.omlx.server.plist
   ```

4. **Bootstrap the LaunchAgent**:
   Load the service into the user GUI domain:
   ```bash
   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/ai.omlx.server.plist
   ```

5. **Service Management**:
   - **Check status**:
     ```bash
     launchctl print gui/$(id -u)/ai.omlx.server
     ```
   - **Kickstart / Start immediately**:
     ```bash
     launchctl kickstart -k gui/$(id -u)/ai.omlx.server
     ```
   - **Stop / Unload**:
     ```bash
     launchctl bootout gui/$(id -u)/ai.omlx.server
     ```
   - **View logs**:
     ```bash
     tail -f ~/Library/Logs/omlx/omlx.log
     tail -f ~/Library/Logs/omlx/omlx.err.log
     ```

---

## 3. Ingress Firewall (`pfctl`) Setup

> [!NOTE]
> Configuring the host packet filter (`pfctl`) to restrict port 8000 to Axis is a one-time network configuration requiring administrative privileges (`sudo`).

The configuration `pf-omlx.conf` enforces that port `8000` only accepts incoming TCP packets from Axis (`192.168.0.2`):

```pf
# Atlas oMLX Ingress Filter: Only permit Axis (192.168.0.2)
block in proto tcp from any to any port 8000
pass in quick proto tcp from 192.168.0.2 to any port 8000
```

### Enable Rules Immediately
```bash
# Enable pf and load pf-omlx.conf
sudo pfctl -ef pf-omlx.conf

# Verify active filter rules
sudo pfctl -sr
```

### Persistent Across macOS Reboots
To ensure the packet filter rules reload automatically upon host reboot:

1. Copy the configuration file:
   ```bash
   sudo cp pf-omlx.conf /etc/pf.anchors/omlx.conf
   sudo chmod 644 /etc/pf.anchors/omlx.conf
   ```

2. Reference the anchor in `/etc/pf.conf`:
   Add after existing anchor declarations in `/etc/pf.conf`:
   ```pf
   anchor "omlx"
   load anchor "omlx" from "/etc/pf.anchors/omlx.conf"
   ```

3. Test and reload `/etc/pf.conf`:
   ```bash
   sudo pfctl -vnf /etc/pf.conf
   sudo pfctl -ef /etc/pf.conf
   ```

4. **Install Boot Daemon for Persistent pfctl**:
   Install `ai.omlx.pfctl.plist` to reload rules at system boot:
   ```bash
   sudo cp ai.omlx.pfctl.plist /Library/LaunchDaemons/ai.omlx.pfctl.plist
   sudo chown root:wheel /Library/LaunchDaemons/ai.omlx.pfctl.plist
   sudo chmod 644 /Library/LaunchDaemons/ai.omlx.pfctl.plist
   sudo launchctl bootstrap system /Library/LaunchDaemons/ai.omlx.pfctl.plist
   ```

---

## 4. Verification

1. **Verify from Axis (`192.168.0.2`)**:
   From Axis, test connectivity to the Atlas oMLX inference endpoint:
   ```bash
   curl -I http://<atlas-ip>:8000/v1/models
   ```
   Should return `HTTP/1.1 200 OK`.

2. **Verify Ingress Rejection from Other Hosts**:
   From any host other than `192.168.0.2`, attempt to connect:
   ```bash
   curl --connect-timeout 3 http://<atlas-ip>:8000/v1/models
   ```
   The connection should time out or immediately drop at the packet filter.
