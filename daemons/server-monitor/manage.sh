#!/bin/bash
set -euo pipefail

daemon="$1"
action="$2"
shift 2

if [[ "$action" == build ]]; then
    exec make build
fi

if [[ ! -f ./server-monitor || ! -x ./server-monitor ]]; then
    printf 'Missing %s binary. Run manage-daemon.sh build %s.\n' "$daemon" "$daemon" >&2
    exit 1
fi

if [[ "$action" == install ]]; then
    if [[ "$(uname -s)" == Linux ]]; then
        unit_dir=/etc/systemd/system
        if [[ -f /etc/synoinfo.conf ]]; then
            unit_dir=/usr/local/etc/systemd/system
        fi
        ./server-monitor service install -path "$unit_dir/server-monitor.service" "$@"
        exec systemctl daemon-reload
    fi
    if (( EUID == 0 )); then
        service_path=/Library/LaunchDaemons/server-monitor.plist
    else
        service_path="${HOME:?Set HOME to the service account home directory}/Library/LaunchAgents/com.servermonitor.plist"
    fi
    exec ./server-monitor service install -path "$service_path" "$@"
fi

exec ./server-monitor service "$action" "$@"
