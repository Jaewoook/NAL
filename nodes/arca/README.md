# Arca Host Provisioning (`nodes/arca`)

Host-level setup and deployment runbook for **Arca** (Synology DS925+, AMD Ryzen V1500B `x86_64`, 8 GB ECC RAM, 32 TB RAID 5 on `/volume2`, 2.5 Gbps LAN).

## Runtime Split

- **Docker (Synology Container Manager)**:
  - `portainer-agent` ([`services/portainer-agent`](../../services/portainer-agent)) — connects Arca's Docker Engine to Portainer on Axis (`https://virt.jaewook.dev`).
  - `cloudflare-tunnel` ([`services/cloudflare-tunnel`](../../services/cloudflare-tunnel)) — active-active `cloudflared` replica using LAN-reachable origins on Axis (`192.168.0.2`).
- **Native static Linux `amd64` binaries on `/volume2`**:
  - `security-hub-agent` ([`daemons/security-hub`](../../daemons/security-hub)) — scans Arca's installed Docker containers (`scanner.installed_only: true`) and reports `server-monitor` status to the Hub on Axis.
  - `server-monitor` ([`daemons/server-monitor`](../../daemons/server-monitor)) — monitors CPU, RAM, `/volume2` disk usage, and Ryzen `k10temp` thermals directly on DSM.

## Prerequisites on Arca

1. Install **Container Manager** from Synology Package Center (stored on `/volume2`).
2. Enable SSH in **Control Panel → Terminal & SNMP** (LAN-only).
3. Clone this repository onto `/volume2`, for example `/volume2/docker/NAL`:
   ```sh
   git clone <repo-url> /volume2/docker/NAL
   cd /volume2/docker/NAL
   ```
4. Verify Docker volumes path on Arca (defaults to `/volume2/@docker/volumes` in `services/portainer-agent/compose.yml`; override `DOCKER_VOLUMES_PATH` in `services/portainer-agent/.env` if Container Manager is installed on another volume).

## 1. DSM Firewall Rules

Before starting `portainer-agent`, restrict its agent port in **Control Panel → Security → Firewall**:

- **Allow** TCP `9001` from **Axis (`192.168.0.2`)** only.
- **Deny** TCP `9001` from all other sources.

## 2. Docker Services (`portainer-agent` + `cloudflare-tunnel`)

### Cloudflare Tunnel Mode Check

[`services/cloudflare-tunnel/data/hosts.yml`](../../services/cloudflare-tunnel/data/hosts.yml) routes all origins to Axis's static LAN IP (`192.168.0.2`) so both Axis and Arca connectors resolve identical backends:

- `opencode.jaewook.dev` → `http://192.168.0.2:4096` (ensure OpenCode on Axis allows connections from Arca's LAN IP)
- `*.jaewook.dev` → `https://192.168.0.2:443` (`nginx-proxy` on Axis publishes `443:443`)
- `axis.jaewook.me` → `ssh://192.168.0.2:22`

> [!IMPORTANT]
> Check your tunnel in **Cloudflare Zero Trust Dashboard → Networks → Tunnels**:
> - **Locally-managed tunnel** (shows a *Migrate* button and no Public Hostnames UI): `cloudflared` reads `data/hosts.yml` directly via `--config /home/nonroot/.cloudflared/config.yml`.
> - **Remotely-managed tunnel** (created in the Dashboard UI): `TUNNEL_TOKEN_FILE` pulls Public Hostnames from Cloudflare and ignores local `ingress:` rules. Either update the Public Hostnames in the Dashboard to `192.168.0.2`, or create a new CLI tunnel (`cloudflared tunnel login && cloudflared tunnel create <name>`), mount its `<UUID>.json` credentials file via `credentials-file:` in `hosts.yml`, remove `TUNNEL_TOKEN_FILE`, and update DNS CNAMEs to `<NEW-UUID>.cfargotunnel.com`.
>
> *Optional resiliency tip*: Add an explicit `storage.jaewook.dev` rule **above** `*.jaewook.dev` pointing directly to Arca's LAN IP and DSM HTTPS port so Arca's DSM console stays reachable if Axis goes offline.

### Deploy Docker Services on Arca

Copy the tunnel token into `services/cloudflare-tunnel/token` (`chmod 600`), then start only Arca's stacks (do **not** run `start all` on Arca; DSM's `/var/run/docker.sock` is root-owned so `sudo` is required):

```sh
cd /volume2/docker/NAL
sudo ./manage-services.sh start portainer-agent cloudflare-tunnel
```

### Attach Arca in Portainer

1. Open `https://virt.jaewook.dev` → **Environments** → **Add environment** → **Docker Standalone** → **Agent**.
2. Set Name to `Arca` and Environment address to `<arca-lan-ip>:9001`, then click **Connect**.

### Verify & Rollback (Docker)

```sh
# Health check
sudo docker ps --filter name=portainer-agent --filter name=cloudflare-tunnel-daemon
sudo docker logs --tail 30 cloudflare-tunnel-daemon
# Confirm Portainer Agent is reachable from Axis only (run from Axis):
# nc -zv <arca-lan-ip> 9001

# Rollback
sudo ./manage-services.sh stop portainer-agent cloudflare-tunnel
```

## 3. Native Daemons (`security-hub-agent` + `server-monitor`)

Both daemons compile to zero-CGO static Linux `amd64` binaries and install systemd units under `/etc/systemd/system/` (which DSM 7's `systemd` indexes natively; `security-hub-agent` stores its token env file at `/etc/security-hub/agent.env`).

### Cross-Compile from macOS

From the repository root on your Mac:

```sh
make -C daemons/security-hub agent-linux-amd64
make -C daemons/server-monitor build-linux-amd64
```

Create `daemons/security-hub/build` on Arca and copy the built binaries using `scp -O` (legacy SCP avoids Synology SFTP's shared-folder chroot):

```sh
ssh <arca-user>@<arca-lan-ip> "mkdir -p /volume2/docker/NAL/daemons/security-hub/build"

scp -O daemons/security-hub/build/security-hub-agent-linux-amd64 \
    <arca-user>@<arca-lan-ip>:/volume2/docker/NAL/daemons/security-hub/build/security-hub-agent
scp -O daemons/server-monitor/build/server-monitor-linux-amd64 \
    <arca-user>@<arca-lan-ip>:/volume2/docker/NAL/daemons/server-monitor/server-monitor
```

### Configure & Install on Arca

SSH into Arca and create private configs from Arca's templates:

```sh
cd /volume2/docker/NAL
chmod +x daemons/security-hub/build/security-hub-agent daemons/server-monitor/server-monitor

install -m 600 nodes/arca/config.security-hub-agent.example.yml daemons/security-hub/config.agent.yml
install -m 600 nodes/arca/config.server-monitor.example.yml daemons/server-monitor/config.yml
# Edit both files to fill in agent_token and notification credentials
```

Test both binaries in foreground first:

```sh
(cd daemons/server-monitor && ./server-monitor check)
(cd daemons/server-monitor && ./server-monitor test-alert)
(cd daemons/security-hub && sudo ./build/security-hub-agent agent scan)
```

Switch to a full root login shell (`sudo -i`) to install and start the DSM systemd services (DSM 7 does not support `systemctl --user` or `--now`, and `sudo <cmd>` alone can fail to reach D-Bus):

```sh
sudo -i
cd /volume2/docker/NAL

./manage-daemon.sh install security-hub-agent
./manage-daemon.sh start security-hub-agent

./manage-daemon.sh install server-monitor
systemctl enable server-monitor.service
./manage-daemon.sh start server-monitor
```

Then open `https://securityhub.jaewook.dev` → **Manage Nodes** and approve **arca**.

> [!NOTE]
> DSM keeps `/etc/systemd/system/` across routine updates. If a major DSM upgrade ever clears custom unit enablement, re-run the `install`/`enable` commands above inside `sudo -i` (or add a root **Boot-up** Triggered Task in **Control Panel → Task Scheduler** that ensures both services are started).

### Verify & Rollback (Daemons)

Inside `sudo -i` from `/volume2/docker/NAL`:

```sh
# Health check
./manage-daemon.sh status security-hub-agent
./manage-daemon.sh status server-monitor

# Rollback
./manage-daemon.sh stop security-hub-agent
./manage-daemon.sh uninstall security-hub-agent
./manage-daemon.sh stop server-monitor
./manage-daemon.sh uninstall server-monitor
```
