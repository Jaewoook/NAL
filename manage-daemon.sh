#!/bin/bash
set -euo pipefail

repo_dir="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
daemon_names=()
daemon_dirs=()
daemon_platforms=()
daemon_count=0

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

register_daemon() {
    local name="$1" dir="$2" platforms="$3" index
    [[ "$name" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ && "$name" != all ]] ||
        fail "Invalid daemon target '$name' in $dir."
    for ((index = 0; index < daemon_count; index++)); do
        [[ "${daemon_names[index]}" != "$name" ]] ||
            fail "Duplicate daemon target '$name' in ${daemon_dirs[index]} and $dir."
    done
    daemon_names[daemon_count]="$name"
    daemon_dirs[daemon_count]="$dir"
    daemon_platforms[daemon_count]="$platforms"
    daemon_count=$((daemon_count + 1))
}

discover_daemons() {
    local dir name platforms
    for dir in "$repo_dir"/daemons/*; do
        [[ -d "$dir" ]] || continue
        [[ -f "$dir/manage.sh" || -f "$dir/service.sh" || -f "$dir/Makefile" ]] || continue
        if [[ -f "$dir/daemon-targets" ]]; then
            while IFS=$' \t' read -r name platforms || [[ -n "$name" ]]; do
                [[ -n "$name" && "$name" != \#* ]] || continue
                register_daemon "$name" "$dir" "$platforms"
            done < "$dir/daemon-targets"
        else
            register_daemon "${dir##*/}" "$dir" ""
        fi
    done
}

usage() {
    cat <<'USAGE'
Usage:
  manage-daemon.sh status [daemon|all]
  manage-daemon.sh <status|start|stop|restart|install|uninstall> <daemon> [service flags]
  manage-daemon.sh build <daemon>

Daemons are discovered under daemons/. Build requires a Makefile with a
build target or a daemon-specific adapter. Adapters can accept service flags.
USAGE
    if (( daemon_count > 0 )); then
        printf '\nAvailable targets:\n'
        printf '  %s\n' "${daemon_names[@]}"
    fi
}

supports_lifecycle() {
    local platforms="$1" platform
    local -a supported
    [[ -z "$platforms" ]] && return 0
    IFS=$' \t' read -r -a supported <<< "$platforms"
    for platform in "${supported[@]}"; do
        [[ "$platform" == "$host_os" ]] && return 0
    done
    return 1
}

run_action() (
    local action="$1" index="$2" daemon dir
    shift 2
    daemon="${daemon_names[index]}"
    dir="${daemon_dirs[index]}"
    cd -- "$dir" || exit 1

    if [[ "$action" == build ]]; then
        (( $# == 0 )) || fail 'build does not take service flags.'
    else
        supports_lifecycle "${daemon_platforms[index]}" ||
            fail "$daemon service management is unavailable on $host_os."
    fi

    if [[ -f ./manage.sh ]]; then
        [[ -x ./manage.sh ]] || fail "Make $dir/manage.sh executable."
        exec ./manage.sh "$daemon" "$action" "$@"
    elif [[ "$action" == build ]]; then
        [[ -f ./Makefile ]] || fail "No build recipe for $daemon. See $dir/README.md."
        exec make build
    else
        [[ -f ./service.sh && -x ./service.sh ]] ||
            fail "No executable service.sh for $daemon."
        (( $# == 0 )) || fail "$daemon requires a manage.sh adapter to accept service flags."
        exec ./service.sh "$action"
    fi
)

discover_daemons

case "${1:-}" in
    -h|--help|help) usage; exit 0 ;;
    status|start|stop|restart|install|uninstall|build) action="$1"; shift ;;
    *) usage >&2; exit 2 ;;
esac

host_os="$(uname -s)"
if [[ "$action" == status && ( $# == 0 || "${1:-}" == all ) ]]; then
    (( $# <= 1 )) || fail 'status all does not take service flags.'
    (( daemon_count > 0 )) || fail 'No daemons found under daemons/.'
    result=0
    for ((index = 0; index < daemon_count; index++)); do
        printf '\n==> %s\n' "${daemon_names[index]}"
        if ! supports_lifecycle "${daemon_platforms[index]}"; then
            printf 'Service management is unavailable on %s.\n' "$host_os"
        elif [[ ! -f "${daemon_dirs[index]}/manage.sh" && ! -f "${daemon_dirs[index]}/service.sh" ]]; then
            printf 'No service handler is defined.\n'
        elif ! run_action status "$index"; then
            result=1
        fi
    done
    exit "$result"
fi

(( $# >= 1 )) || fail "$action requires a daemon name. Run manage-daemon.sh --help."
daemon="$1"
shift
for ((index = 0; index < daemon_count; index++)); do
    if [[ "${daemon_names[index]}" == "$daemon" ]]; then
        run_action "$action" "$index" "$@"
        exit $?
    fi
done
fail "Unknown daemon '$daemon'. Run manage-daemon.sh --help."
