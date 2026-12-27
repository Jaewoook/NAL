#!/bin/bash
set -euo pipefail

directory="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
label=net.nal.marker-runner
domain="gui/$(id -u)"
target="$domain/$label"
plist="$HOME/Library/LaunchAgents/$label.plist"

loaded() {
    launchctl print "$target" >/dev/null 2>&1
}

stop() {
    if loaded; then
        launchctl bootout "$target"
    fi
}

start() {
    if ! loaded; then
        launchctl enable "$target"
        launchctl bootstrap "$domain" "$plist"
    fi
}

install_runner() (
    : "${MARKER_AXIS_URL:?Set MARKER_AXIS_URL to the private Axis HTTPS origin}"
    : "${MARKER_PYTHON:?Set MARKER_PYTHON to the absolute path in the Marker environment}"
    [[ "$MARKER_PYTHON" = /* && -x "$(dirname "$MARKER_PYTHON")/marker_single" ]] || {
        echo 'Use the absolute Python path beside marker_single.' >&2
        exit 1
    }
    umask 077
    cd "$directory"
    "$MARKER_PYTHON" -c 'import pypdfium2; from importlib.metadata import version; print("Marker", version("marker-pdf"))'
    make build
    "$MARKER_PYTHON" install.py "$label" "$plist"
    if loaded; then
        launchctl bootout "$target"
    fi
    start
)

case "${1:-status}" in
    install) install_runner ;;
    start) start ;;
    stop) stop ;;
    restart) stop; start ;;
    uninstall) stop; rm -f "$plist" ;;
    status)
        if loaded; then
            launchctl print "$target" | awk '/^[[:space:]]+(state|pid) = / { print }'
        else
            echo 'Marker runner is stopped.'
        fi
        ;;
    logs) exec tail -n 50 -f "$HOME/Library/Logs/marker-runner/runner.err.log" ;;
    *) echo 'Usage: service.sh install|start|stop|restart|uninstall|status|logs' >&2; exit 1 ;;
esac
