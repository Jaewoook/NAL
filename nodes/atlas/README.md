# Atlas Host Provisioning (`nodes/atlas`)

Host-level configuration for **Atlas** (Apple Mac Studio M5 Max, 128 GB Unified Memory).

The [Surya MLX daemon](../../daemons/surya/README.md) provides local VLM OCR for Marker. Manage it on Atlas with `./manage-daemon.sh <action> surya`.

## Inference firewall

The [Atlas ingress rules](./pf-ingress.conf) allow Axis (`192.168.0.2`) and loopback to reach oMLX on TCP `8000` and block other sources. The [Marker runner](../../daemons/marker-runner) only initiates outbound HTTPS requests to Axis. Surya listens on loopback at `8768`.

Install `pf-ingress.conf` as `/etc/pf.anchors/nal-atlas-ingress.conf` with owner `root:wheel` and mode `0644`. Back up `/etc/pf.conf` and insert the following before its filter `anchor "com.apple/*"` line. Keep the Apple normalization, translation, and anchor declarations.

```pf
anchor "nal-atlas-ingress" quick
load anchor "nal-atlas-ingress" from "/etc/pf.anchors/nal-atlas-ingress.conf"
```

Validate the full configuration with `sudo pfctl -nf /etc/pf.conf`. Apply the filter rules with `sudo pfctl -R -f /etc/pf.conf`. Use `sudo pfctl -E` if PF is disabled. Install [the boot LaunchDaemon](./net.nal.atlas.pf.plist) under `/Library/LaunchDaemons` with owner `root:wheel` and mode `0644`. macOS loads `/etc/pf.conf` at startup, and the LaunchDaemon enables PF.

Verify the active policy with `sudo pfctl -s info` and `sudo pfctl -a nal-atlas-ingress -s rules`. Once a service is listening, test its port from Axis and from a separate LAN host.

## Persistent VRAM Limit (`vram.sh`)

macOS resets `iogpu.wired_limit_mb` back to the system default (`0`) on every reboot. [`vram.sh`](./vram.sh) installs a root `LaunchDaemon` (`/Library/LaunchDaemons/me.jaewook.atlas.vram.plist`) from [`me.jaewook.atlas.vram.plist`](./me.jaewook.atlas.vram.plist) so Atlas allocates **`122880` MB (120 GiB)** of GPU-wired memory immediately and across reboots, independent of whichever inference engine (`omlx`, etc.) is running.

### Configuration (Optional)

Copy [`.env.example`](./.env.example) to `.env` if you want to customize the default limit:

```sh
cp nodes/atlas/.env.example nodes/atlas/.env
```

### Usage

```sh
# Install persistent LaunchDaemon (122880 MB) and remove any legacy com.vram.limit daemon
./nodes/atlas/vram.sh install

# Install with a custom limit in MB
./nodes/atlas/vram.sh install --mb 114688

# Check live sysctl value, LaunchDaemon status, and legacy daemon warnings
./nodes/atlas/vram.sh status

# Apply temporarily without touching LaunchDaemons (resets on reboot)
./nodes/atlas/vram.sh apply

# Remove LaunchDaemon and reset iogpu.wired_limit_mb to 0 (macOS default)
./nodes/atlas/vram.sh uninstall
```

### Legacy Migration (`com.vram.limit`)

Running `./nodes/atlas/vram.sh install` automatically detects, boots out, and deletes any leftover `com.vram.limit` LaunchDaemon (`/Library/LaunchDaemons/com.vram.limit.plist`) from the retired `daemons/ollama` setup before registering `me.jaewook.atlas.vram`.

### Verification

After running `./nodes/atlas/vram.sh install` (and after rebooting Atlas), verify with:

```sh
sysctl iogpu.wired_limit_mb
./nodes/atlas/vram.sh status
```

`iogpu.wired_limit_mb` should report `122880`.
