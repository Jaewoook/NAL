#!/bin/bash
set -euo pipefail

daemon="$1"
action="$2"
shift 2
case "$daemon" in
    security-hub)
        binary=./security-hub
        mode=hub
        ;;
    security-hub-agent)
        binary=./build/security-hub-agent
        mode=agent
        ;;
    *) printf 'Unknown Security Hub target: %s\n' "$daemon" >&2; exit 1 ;;
esac

if [[ "$action" == build ]]; then
    if [[ "$mode" == hub ]]; then
        exec make build
    fi
    mkdir -p build
    exec make agent AGENT_BINARY=build/security-hub-agent
fi

# Older installations may have built the agent CLI at the shared default path.
if [[ "$mode" == agent && ( ! -f "$binary" || ! -x "$binary" ) ]]; then
    binary=./security-hub
fi
if [[ ! -f "$binary" || ! -x "$binary" ]]; then
    printf 'Missing %s binary. Run manage-daemon.sh build %s.\n' "$daemon" "$daemon" >&2
    exit 1
fi
exec "$binary" "$mode" service "$action" "$@"
