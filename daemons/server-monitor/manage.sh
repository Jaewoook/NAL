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

if [[ "$(uname -s)" == Linux && -f /etc/synoinfo.conf ]] && (( EUID != 0 )); then
    case "$action" in
        install|uninstall|start|stop|restart)
            printf 'Synology DSM does not support per-user systemd services; run as root (for example, via '\''sudo -i'\'').\n' >&2
            exit 1
            ;;
    esac
fi

if [[ "$action" == install ]]; then
    if [[ "$(uname -s)" == Linux ]]; then
        ./server-monitor service install -path /etc/systemd/system/server-monitor.service "$@"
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
