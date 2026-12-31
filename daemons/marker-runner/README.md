# Atlas Marker runner

This per-user Go LaunchAgent pulls jobs from the [Axis Marker service](../../services/marker-mcp) using outbound HTTPS. It accepts the native modes advertised by the installed CLI and runs the local `marker_single` from the selected Python environment. Installation uses the version already present on Atlas. The bundle metadata records that version and the actual Marker mode.

## Install on Atlas

Use the logged-in Apple Silicon macOS account with Go 1.24 or newer and the Python environment that contains Marker and pypdfium2. Configure the private Axis HTTPS origin in local DNS and provision the Axis worker token as a single line in `~/.config/nal-marker/runner-token` with mode `0600`. Only the file path is stored in launchd.

Install the [on-demand Surya service](../surya) before the runner. Reinstall Surya once when migrating from its old login LaunchAgent. Use the NAL root and substitute the actual interpreter and private origin below.

```sh
./manage-daemon.sh install surya
export MARKER_AXIS_URL="https://axis-runner.example.internal"
export MARKER_PYTHON="/absolute/path/to/marker-environment/bin/python"
export MARKER_MAX_CONCURRENT=2
export SURYA_IDLE_TIMEOUT_SECONDS=300
./manage-daemon.sh install marker-runner
./manage-daemon.sh status marker-runner
```

The installer writes the runner and helpers under `~/.local/share/nal-marker-runner`. Re-run the runner install command after changing the exported configuration or the helper scripts. The concurrency setting controls the number of long-polling slots. Both share a single Surya daemon. The idle timer starts after the last vision job releases it. Axis supplies the job timeout (six hours by default), lease duration and heartbeat interval. The runner retries transient heartbeat failures within the current lease.

The runner reads `marker_single --help` at startup, advertises version and mode choices to Axis, and checks the page count before conversion. Restart it after a CLI update. See [native mode guidance](../../services/marker-mcp/README.md#convert-a-pdf). Marker 2.2.1 uses in-process Indra for `fast`, `indra` and the Apple Silicon `auto` default. `no_ocr` skips recognition. Legacy `fast` without Indra still needs Surya for some documents.

The runner checks for leftover services on startup. With Surya 0.23, it isolates the auxiliary servers in a private `aux-home` next to the installed runner. This can require a separate model download. Idle cleanup checks each recorded helper's module and open private log before sending SIGTERM. Manually launched services and helpers from older unisolated installations are outside this cleanup.

## Operations

Use `./manage-daemon.sh start|stop|restart|status|uninstall marker-runner` with one action at a time. Inspect logs with `./daemons/marker-runner/service.sh logs`. Stopping the runner cancels active processes and releases the shared model. Axis can reassign jobs after their leases expire. Uninstall removes the LaunchAgent registration and keeps the local installation and credentials.

To build and test locally, run `make build`, `go vet ./...` and `go test -race ./...` in this directory.
