#!/bin/bash
set -euo pipefail

LABEL="ai.omlx.server"
PORT="8000"
API_KEY="${OMLX_API_KEY:-omlx-local}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SOURCE_PLIST="$SCRIPT_DIR/${LABEL}.plist"
USER_ID="$(id -u)"
LAUNCH_AGENTS_DIR="$HOME/Library/LaunchAgents"
TARGET_PLIST="$LAUNCH_AGENTS_DIR/${LABEL}.plist"
LOG_DIR="$HOME/Library/Logs/omlx"
LOG_OUT="$LOG_DIR/omlx.log"
LOG_ERR="$LOG_DIR/omlx.err.log"
TMP_PLIST=""

cleanup_tmp() {
    if [[ -n "${TMP_PLIST:-}" ]]; then
        rm -f "$TMP_PLIST"
    fi
}
trap cleanup_tmp EXIT

usage() {
    cat <<EOF
Usage: $(basename "$0") <install|uninstall|start|stop|restart|status|logs|help>

Manage native non-root oMLX inference daemon on macOS via launchd.

Commands:
  install     Configure and register the LaunchAgent with launchd
  uninstall   Unload and remove the LaunchAgent plist
  start       Start the oMLX daemon service
  stop        Stop the oMLX daemon service
  restart     Restart the oMLX daemon service
  status      Show current service status, PID, port reachability, and loaded models
  logs        Tail the stdout and stderr log files
  help        Show this help message
EOF
}

require_non_root() {
    if (( USER_ID == 0 )); then
        echo "Error: do not run with sudo; $LABEL is a non-root user LaunchAgent." >&2
        exit 1
    fi
}

find_omlx() {
    if [[ -x "/opt/homebrew/bin/omlx" ]]; then
        echo "/opt/homebrew/bin/omlx"
    elif command -v omlx >/dev/null 2>&1; then
        command -v omlx
    elif [[ -x "$HOME/.local/bin/omlx" ]]; then
        echo "$HOME/.local/bin/omlx"
    else
        echo ""
    fi
}

find_lsof() {
    if command -v lsof >/dev/null 2>&1; then
        command -v lsof
    elif [[ -x "/usr/sbin/lsof" ]]; then
        echo "/usr/sbin/lsof"
    else
        echo ""
    fi
}

# Return the active launchd domain where $LABEL is currently loaded
# ("gui/<uid>" first, then "user/<uid>" for headless SSH sessions).
launchd_loaded_domain() {
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        echo "gui/$USER_ID"
    elif launchctl print "user/$USER_ID/$LABEL" >/dev/null 2>&1; then
        echo "user/$USER_ID"
    else
        echo ""
    fi
}

launchd_loaded_domain_count() {
    local count=0 d
    for d in "gui/$USER_ID" "user/$USER_ID"; do
        if launchctl print "$d/$LABEL" >/dev/null 2>&1; then
            count=$((count + 1))
        fi
    done
    echo "$count"
}

launchd_pid() {
    local domain="${1:-}"
    if [[ -z "$domain" ]]; then
        domain="$(launchd_loaded_domain)"
    fi
    [[ -n "$domain" ]] || return 0
    launchctl print "$domain/$LABEL" 2>/dev/null \
        | awk '/^[[:space:]]*pid = [0-9]+;?$/ { gsub(/;/, "", $3); print $3; exit }' || true
}

# True when $pid exists and is not an unreaped zombie (STAT=Z*).
pid_is_alive() {
    local pid="${1:-}" stat
    [[ -n "$pid" && "$pid" =~ ^[0-9]+$ && "$pid" != "0" ]] || return 1
    kill -0 "$pid" 2>/dev/null || return 1
    stat="$(ps -p "$pid" -o stat= 2>/dev/null | tr -d '[:space:]' || true)"
    if [[ -n "$stat" ]]; then
        [[ "$stat" != Z* ]]
        return $?
    fi
    kill -0 "$pid" 2>/dev/null
}

is_descendant_of() {
    local child="$1" ancestor="$2"
    [[ -n "$child" && -n "$ancestor" && "$ancestor" != "0" ]] || return 1
    local cur="$child" ppid
    while [[ -n "$cur" && "$cur" != "0" && "$cur" != "1" ]]; do
        [[ "$cur" == "$ancestor" ]] && return 0
        ppid="$(ps -p "$cur" -o ppid= 2>/dev/null | tr -d '[:space:]' || true)"
        [[ -n "$ppid" && "$ppid" != "$cur" ]] || break
        cur="$ppid"
    done
    return 1
}

# Emit PIDs of user-owned `omlx serve` processes (direct binary, macOS
# Framework `Python` / `python*` console-script wrappers, or `python -m omlx serve`).
omlx_serve_pids() {
    local omlx_bin line pid base0 idx tok next after after2 skip_line
    local -a tokens=()
    omlx_bin="$(find_omlx)"
    while IFS= read -r line; do
        read -r -a tokens <<< "$line" || true
        (( ${#tokens[@]} >= 3 )) || continue
        pid="${tokens[0]}"
        [[ "$pid" =~ ^[0-9]+$ && "$pid" != "$$" ]] || continue

        if [[ ( -n "$omlx_bin" && "${tokens[1]}" == "$omlx_bin" ) || "${tokens[1]}" == "omlx" || "${tokens[1]}" == */omlx ]]; then
            [[ "${tokens[2]}" == "serve" ]] && printf '%s\n' "$pid"
            continue
        fi

        base0="${tokens[1]##*/}"
        if [[ "$base0" == [Pp]ython* ]]; then
            idx=2
            skip_line=false
            while (( idx < ${#tokens[@]} )); do
                tok="${tokens[idx]}"
                if [[ "$tok" == "-c" ]]; then
                    skip_line=true
                    break
                elif [[ "$tok" == "-W" || "$tok" == "-X" ]]; then
                    idx=$((idx + 2))
                elif [[ "$tok" =~ ^-[bBdEiIOPqsSuvx]+$ ]]; then
                    idx=$((idx + 1))
                else
                    break
                fi
            done
            [[ "$skip_line" == false ]] || continue
            (( idx + 1 < ${#tokens[@]} )) || continue
            next="${tokens[idx]}"
            after="${tokens[idx + 1]}"
            if [[ ( ( -n "$omlx_bin" && "$next" == "$omlx_bin" ) || "$next" == "omlx" || "$next" == */omlx ) && "$after" == "serve" ]]; then
                printf '%s\n' "$pid"
            elif [[ "$next" == "-m" && ( "$after" == "omlx" || "$after" == omlx.* ) ]] && (( idx + 2 < ${#tokens[@]} )); then
                after2="${tokens[idx + 2]}"
                [[ "$after2" == "serve" ]] && printf '%s\n' "$pid"
            fi
        fi
    done < <(ps -u "$USER_ID" -ww -o pid=,args= 2>/dev/null || true)
}

is_omlx_pid() {
    local pid="$1"
    [[ -n "$(omlx_serve_pids | grep -x "$pid" || true)" ]]
}

is_omlx_or_child_pid() {
    local pid="$1" omlx_pid
    while IFS= read -r omlx_pid; do
        [[ -n "$omlx_pid" ]] || continue
        if is_descendant_of "$pid" "$omlx_pid"; then
            return 0
        fi
    done < <(omlx_serve_pids)
    return 1
}

port_listen_pids() {
    local lsof_bin
    lsof_bin="$(find_lsof)"
    [[ -n "$lsof_bin" ]] || return 0
    "$lsof_bin" -nP -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true
}

http_status_code() {
    local timeout="${1:-1}"
    curl -s -m "$timeout" -o /dev/null -w '%{http_code}' \
        -H "Authorization: Bearer $API_KEY" \
        "http://127.0.0.1:$PORT/v1/models" 2>/dev/null || echo "000"
}

wait_for_service_unloaded() {
    local timeout="${1:-15}"
    local attempts=$((timeout * 2))
    local deadline=$(($(date +%s) + timeout))
    local i=0
    while (( i < attempts && $(date +%s) < deadline )); do
        if [[ -z "$(launchd_loaded_domain)" ]]; then
            return 0
        fi
        sleep 0.5
        i=$((i + 1))
    done
    [[ -z "$(launchd_loaded_domain)" ]]
}

wait_for_pids_exit() {
    local timeout="$1"
    shift
    local attempts=$((timeout * 2))
    local deadline=$(($(date +%s) + timeout))
    local i=0 p alive
    local -a remaining=()
    while (( i < attempts && $(date +%s) < deadline )); do
        alive=false
        for p in "$@"; do
            if pid_is_alive "$p"; then
                alive=true
                break
            fi
        done
        if [[ "$alive" == false ]]; then
            return 0
        fi
        sleep 0.5
        i=$((i + 1))
    done

    remaining=()
    for p in "$@"; do
        if pid_is_alive "$p"; then
            remaining+=("$p")
        fi
    done
    if (( ${#remaining[@]} > 0 )); then
        echo "Warning: process(es) ${remaining[*]} did not exit after ${timeout}s; sending SIGKILL..." >&2
        kill -9 "${remaining[@]}" 2>/dev/null || true
        deadline=$(($(date +%s) + 3))
        i=0
        while (( i < 6 && $(date +%s) < deadline )); do
            alive=false
            for p in "${remaining[@]}"; do
                if pid_is_alive "$p"; then
                    alive=true
                    break
                fi
            done
            if [[ "$alive" == false ]]; then
                return 0
            fi
            sleep 0.5
            i=$((i + 1))
        done
        for p in "${remaining[@]}"; do
            if pid_is_alive "$p"; then
                return 1
            fi
        done
    fi
    return 0
}

wait_for_port_free() {
    local timeout="${1:-10}"
    local attempts=$((timeout * 2))
    local deadline=$(($(date +%s) + timeout))
    local i=0
    while (( i < attempts && $(date +%s) < deadline )); do
        if [[ -z "$(port_listen_pids)" ]]; then
            return 0
        fi
        sleep 0.5
        i=$((i + 1))
    done
    [[ -z "$(port_listen_pids)" ]]
}

wait_for_service_started() {
    local old_pid="${1:-}"
    local timeout="${2:-20}"
    local attempts=$((timeout * 2))
    local deadline=$(($(date +%s) + timeout))
    local i=0 domain pid ready_i ready_deadline code

    while (( i < attempts && $(date +%s) < deadline )); do
        # Never accept a restart as complete while the old PID is still alive.
        if [[ -n "$old_pid" ]] && pid_is_alive "$old_pid"; then
            sleep 0.5
            i=$((i + 1))
            continue
        fi

        domain="$(launchd_loaded_domain)"
        if [[ -n "$domain" ]]; then
            pid="$(launchd_pid "$domain")"
        else
            pid="$(omlx_serve_pids | head -n 1 || true)"
        fi
        if [[ -n "$pid" && "$pid" != "0" ]] \
            && [[ -z "$old_pid" || "$pid" != "$old_pid" ]] \
            && pid_is_alive "$pid"; then
            # Confirm the new process stays alive briefly and give the HTTP
            # endpoint a bounded window (up to 5s, capped by overall deadline)
            # to come up before reporting status.
            ready_deadline=$(($(date +%s) + 5))
            if (( ready_deadline > deadline )); then
                ready_deadline=$deadline
            fi
            ready_i=0
            while (( ready_i < 10 )); do
                if ! pid_is_alive "$pid"; then
                    break
                fi
                code="$(http_status_code 1)"
                if [[ "$code" == "200" || "$code" == "401" || "$code" == "403" ]]; then
                    if pid_is_alive "$pid"; then
                        return 0
                    fi
                    break
                fi
                if (( $(date +%s) >= ready_deadline )); then
                    break
                fi
                sleep 0.5
                ready_i=$((ready_i + 1))
            done
            if pid_is_alive "$pid"; then
                return 0
            fi
        fi
        sleep 0.5
        i=$((i + 1))
    done
    return 1
}

launchd_bootstrap() {
    local err_out="" first_err=""
    if launchctl print "gui/$USER_ID" >/dev/null 2>&1; then
        launchctl enable "gui/$USER_ID/$LABEL" 2>/dev/null || true
        for _ in 1 2 3; do
            if err_out="$(launchctl bootstrap "gui/$USER_ID" "$TARGET_PLIST" 2>&1)"; then
                echo "Service bootstrapped into launchd (gui/$USER_ID)."
                return 0
            fi
            sleep 1
        done
        first_err="gui/$USER_ID: $err_out"
        echo "Warning: launchctl bootstrap gui/$USER_ID failed${err_out:+ ($err_out)}." >&2
    fi

    # Never bootstrap into a second domain if the service is already loaded.
    if [[ -n "$(launchd_loaded_domain)" ]]; then
        echo "Error: $LABEL is still loaded in $(launchd_loaded_domain); refusing to bootstrap a duplicate." >&2
        return 1
    fi

    if launchctl print "user/$USER_ID" >/dev/null 2>&1; then
        launchctl enable "user/$USER_ID/$LABEL" 2>/dev/null || true
        for _ in 1 2 3; do
            if err_out="$(launchctl bootstrap "user/$USER_ID" "$TARGET_PLIST" 2>&1)"; then
                echo "Service bootstrapped into launchd (user/$USER_ID)."
                return 0
            fi
            sleep 1
        done
        [[ -n "$first_err" ]] || first_err="user/$USER_ID: $err_out"
        echo "Warning: launchctl bootstrap user/$USER_ID failed${err_out:+ ($err_out)}." >&2
    fi

    if [[ -n "$(launchd_loaded_domain)" ]]; then
        echo "Error: $LABEL is still loaded in $(launchd_loaded_domain); refusing legacy load." >&2
        return 1
    fi

    if err_out="$(launchctl load -w "$TARGET_PLIST" 2>&1)"; then
        echo "Service loaded via legacy launchctl."
        return 0
    fi
    [[ -n "$first_err" ]] || first_err="$err_out"

    echo "Error: failed to load $TARGET_PLIST into launchd${first_err:+ ($first_err)}." >&2
    return 1
}

bootout_all_domains() {
    local d pid found_loaded=false bootout_failed=false
    local -a tracked_pids=()
    for d in "gui/$USER_ID" "user/$USER_ID"; do
        if launchctl print "$d/$LABEL" >/dev/null 2>&1; then
            found_loaded=true
            pid="$(launchd_pid "$d")"
            if [[ -n "$pid" && "$pid" != "0" ]]; then
                tracked_pids+=("$pid")
            fi
            if ! launchctl bootout "$d/$LABEL" 2>/dev/null; then
                if [[ -f "$TARGET_PLIST" ]] && launchctl bootout "$d" "$TARGET_PLIST" 2>/dev/null; then
                    :
                else
                    bootout_failed=true
                fi
            fi
        fi
    done

    if [[ "$found_loaded" == true ]]; then
        if [[ -n "$(launchd_loaded_domain)" ]]; then
            wait_for_service_unloaded 15 || true
        fi
    elif [[ -f "$TARGET_PLIST" ]]; then
        launchctl unload "$TARGET_PLIST" 2>/dev/null || true
    fi

    # Ensure any previously managed PID actually exits (even if argv changed)
    if (( ${#tracked_pids[@]} > 0 )); then
        if [[ "$bootout_failed" == true ]]; then
            kill "${tracked_pids[@]}" 2>/dev/null || true
        fi
        wait_for_pids_exit 10 "${tracked_pids[@]}" || true
        if [[ -n "$(launchd_loaded_domain)" ]]; then
            wait_for_service_unloaded 5 || true
        fi
    fi
}

check_port_conflict() {
    local port_pids managed_pid pid proc_name
    port_pids="$(port_listen_pids)"
    [[ -n "$port_pids" ]] || return 0

    managed_pid="$(launchd_pid)"
    while IFS= read -r pid; do
        [[ "$pid" =~ ^[0-9]+$ ]] || continue
        if [[ -n "$managed_pid" ]] && is_descendant_of "$pid" "$managed_pid"; then
            continue
        fi
        proc_name="$(ps -p "$pid" -o comm= 2>/dev/null || echo "unknown")"
        if is_omlx_or_child_pid "$pid"; then
            echo "Warning: Port $PORT is currently held by unmanaged omlx PID $pid ($proc_name)." >&2
            echo "Terminating conflicting process $pid..." >&2
            kill "$pid" 2>/dev/null || true
            wait_for_pids_exit 10 "$pid" || true
        else
            echo "Warning: Port $PORT is held by an unrelated process (PID $pid, $proc_name). Leaving it running; oMLX may fail to bind." >&2
        fi
    done <<< "$port_pids"
}

stop_remaining_processes() {
    local pids
    pids="$(omlx_serve_pids)"
    if [[ -n "$pids" ]]; then
        local -a pid_list=()
        local p
        while IFS= read -r p; do
            [[ -n "$p" ]] && pid_list+=("$p")
        done <<< "$pids"
        if (( ${#pid_list[@]} > 0 )); then
            echo "Stopping remaining omlx serve process(es): ${pid_list[*]}"
            kill "${pid_list[@]}" 2>/dev/null || true
            wait_for_pids_exit 10 "${pid_list[@]}" || true
        fi
    fi
}

render_plist_to() {
    local omlx_bin="$1" dest="$2"
    if [[ "$HOME" =~ [\|\&\<\>] || "$omlx_bin" =~ [\|\&\<\>] ]]; then
        echo "Error: path contains '|', '&', '<', or '>', which cannot be safely substituted into the plist template." >&2
        return 1
    fi
    sed -e "s|__OMLX_BIN__|$omlx_bin|g" \
        -e "s|__HOME__|$HOME|g" \
        "$SOURCE_PLIST" > "$dest"
    chmod 644 "$dest"
    if command -v plutil >/dev/null 2>&1; then
        if ! plutil -lint "$dest" >/dev/null 2>&1; then
            echo "Error: rendered plist failed plutil validation: $dest" >&2
            return 1
        fi
    fi
}

warn_if_plist_drifted() {
    [[ -f "$TARGET_PLIST" ]] || return 0
    local configured_bin
    configured_bin="$(awk '
        /<key>ProgramArguments<\/key>/ { in_args=1; next }
        in_args && /<string>/ {
            sub(/.*<string>/, "")
            sub(/<\/string>.*/, "")
            print
            exit
        }
    ' "$TARGET_PLIST" 2>/dev/null || true)"
    if [[ -n "$configured_bin" && ! -x "$configured_bin" ]]; then
        echo "Warning: binary referenced in $TARGET_PLIST is not executable: $configured_bin (run install to update)." >&2
    fi

    local omlx_bin
    omlx_bin="$(find_omlx)"
    if [[ -n "$omlx_bin" && -f "$SOURCE_PLIST" ]]; then
        TMP_PLIST="$(mktemp "${TMPDIR:-/tmp}/${LABEL}.plist.XXXXXX")"
        if render_plist_to "$omlx_bin" "$TMP_PLIST" 2>/dev/null; then
            if ! cmp -s "$TMP_PLIST" "$TARGET_PLIST"; then
                echo "Note: $TARGET_PLIST differs from $SOURCE_PLIST. Run './manage-daemon.sh install omlx' to apply template changes." >&2
            fi
        fi
        rm -f "$TMP_PLIST"
        TMP_PLIST=""
    fi
}

cmd_install() {
    require_non_root
    echo "==> Installing $LABEL LaunchAgent..."
    local omlx_bin domain domain_count old_pid="" err_out=""
    omlx_bin="$(find_omlx)"
    if [[ -z "$omlx_bin" ]]; then
        echo "Error: omlx executable not found. Please ensure omlx is installed." >&2
        exit 1
    fi

    mkdir -p "$LAUNCH_AGENTS_DIR"
    mkdir -p "$LOG_DIR"

    # Generate and validate target plist into a temp file first
    TMP_PLIST="$(mktemp "${TMPDIR:-/tmp}/${LABEL}.plist.XXXXXX")"
    if ! render_plist_to "$omlx_bin" "$TMP_PLIST"; then
        exit 1
    fi

    # If loaded cleanly in a single domain with an identical plist, restart atomically
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count == 1 )) && [[ -n "$domain" && -f "$TARGET_PLIST" ]] && cmp -s "$TMP_PLIST" "$TARGET_PLIST"; then
        rm -f "$TMP_PLIST"
        TMP_PLIST=""
        echo "LaunchAgent plist is already up to date. Restarting service via launchd..."
        old_pid="$(launchd_pid "$domain")"
        check_port_conflict
        launchctl enable "$domain/$LABEL" 2>/dev/null || true
        if err_out="$(launchctl kickstart -k "$domain/$LABEL" 2>&1)"; then
            if wait_for_service_started "$old_pid" 20; then
                echo "==> $LABEL successfully installed and registered."
                cmd_status
                return 0
            fi
            echo "Warning: launchctl kickstart did not produce a new running PID; re-bootstrapping..." >&2
        else
            echo "Warning: launchctl kickstart failed for $domain/$LABEL${err_out:+ ($err_out)}; re-bootstrapping..." >&2
        fi
        bootout_all_domains
    else
        # Stop any existing instance(s) before swapping the plist and bootstrapping
        if (( domain_count > 0 )); then
            if (( domain_count > 1 )); then
                echo "Warning: $LABEL is loaded in multiple launchd domains; resetting..." >&2
            else
                echo "Service already loaded in $domain. Booting out existing service..."
            fi
            bootout_all_domains
        fi
        mv -f "$TMP_PLIST" "$TARGET_PLIST"
        TMP_PLIST=""
    fi

    stop_remaining_processes
    check_port_conflict
    wait_for_port_free 10 || true

    # Bootstrap service into launchd. RunAtLoad=true starts the process
    # automatically; avoid following with `kickstart -k`, which kills the
    # newly spawned process and triggers ThrottleInterval.
    if ! launchd_bootstrap; then
        exit 1
    fi

    if ! wait_for_service_started "" 20; then
        echo "Error: $LABEL failed to start after installation." >&2
        cmd_status
        exit 1
    fi

    echo "==> $LABEL successfully installed and registered."
    cmd_status
}

cmd_uninstall() {
    require_non_root
    echo "==> Uninstalling $LABEL..."
    bootout_all_domains
    stop_remaining_processes

    if [[ -f "$TARGET_PLIST" ]]; then
        rm -f "$TARGET_PLIST"
        echo "Removed $TARGET_PLIST"
    fi
    echo "==> $LABEL successfully uninstalled."
}

cmd_start() {
    require_non_root
    echo "==> Starting $LABEL..."
    if ! [[ -f "$TARGET_PLIST" ]]; then
        echo "LaunchAgent plist not found. Running install first..."
        cmd_install
        return
    fi

    warn_if_plist_drifted

    local domain domain_count existing_pid="" err_out=""
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count > 1 )); then
        echo "Warning: $LABEL is loaded in multiple launchd domains; resetting before start..." >&2
        bootout_all_domains
        stop_remaining_processes
        wait_for_port_free 10 || true
        domain=""
    fi

    if [[ -n "$domain" ]]; then
        existing_pid="$(launchd_pid "$domain")"
        if pid_is_alive "$existing_pid"; then
            echo "Service is already running (PID: $existing_pid)."
            cmd_status
            return 0
        fi
        check_port_conflict
        launchctl enable "$domain/$LABEL" 2>/dev/null || true
        if ! err_out="$(launchctl kickstart "$domain/$LABEL" 2>&1)"; then
            if ! err_out="$(launchctl kickstart -k "$domain/$LABEL" 2>&1)"; then
                echo "Warning: launchctl kickstart failed for $domain/$LABEL${err_out:+ ($err_out)}; re-bootstrapping..." >&2
                bootout_all_domains
                stop_remaining_processes
                wait_for_port_free 10 || true
                if ! launchd_bootstrap; then
                    exit 1
                fi
            fi
        fi
    else
        check_port_conflict
        # RunAtLoad=true starts the process automatically on bootstrap; do not
        # follow with `kickstart -k` (which would kill the freshly started PID).
        if ! launchd_bootstrap; then
            exit 1
        fi
    fi

    if ! wait_for_service_started "" 20; then
        echo "Error: $LABEL failed to start." >&2
        cmd_status
        exit 1
    fi

    echo "==> Start command completed."
    cmd_status
}

cmd_stop() {
    require_non_root
    echo "==> Stopping $LABEL..."
    bootout_all_domains

    # Wait for any leftover or unmanaged process to exit and free the port
    stop_remaining_processes
    wait_for_port_free 10 || true

    local remaining_domain remaining_pids
    remaining_domain="$(launchd_loaded_domain)"
    remaining_pids="$(omlx_serve_pids)"
    if [[ -n "$remaining_domain" || -n "$remaining_pids" ]]; then
        echo "Error: failed to stop $LABEL completely (domain=${remaining_domain:-none}, pids=${remaining_pids:-none})." >&2
        exit 1
    fi
    echo "==> Stop command completed."
}

cmd_restart() {
    require_non_root
    echo "==> Restarting $LABEL..."
    if ! [[ -f "$TARGET_PLIST" ]]; then
        echo "LaunchAgent plist not found. Running install first..."
        cmd_install
        return
    fi

    warn_if_plist_drifted

    local domain domain_count old_pid="" err_out=""
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count > 1 )); then
        echo "Warning: $LABEL is loaded in multiple launchd domains; resetting via stop/start..." >&2
    elif [[ -n "$domain" ]]; then
        old_pid="$(launchd_pid "$domain")"
        check_port_conflict
        launchctl enable "$domain/$LABEL" 2>/dev/null || true

        # Prefer an atomic launchd restart (`kickstart -k`) when the
        # LaunchAgent is already loaded in a single domain. This avoids the
        # asynchronous `bootout` -> `bootstrap` race where `cmd_start` sees
        # the old tearing-down job and skips bootstrap.
        if err_out="$(launchctl kickstart -k "$domain/$LABEL" 2>&1)"; then
            if wait_for_service_started "$old_pid" 20; then
                echo "==> Restart command completed."
                cmd_status
                return 0
            fi
            echo "Warning: launchctl kickstart did not produce a new running PID; falling back to stop/start..." >&2
        else
            echo "Warning: launchctl kickstart failed for $domain/$LABEL${err_out:+ ($err_out)}; falling back to stop/start..." >&2
        fi
    fi

    cmd_stop
    cmd_start
}

cmd_status() {
    echo "--------------------------------------------------"
    echo "Service: $LABEL (LaunchAgent)"

    local running=false
    local domain=""
    local pid=""
    local source_label=""

    # Check via launchctl print (gui/<uid> then user/<uid>)
    domain="$(launchd_loaded_domain)"
    if [[ -n "$domain" ]]; then
        pid="$(launchd_pid "$domain")"
        if pid_is_alive "$pid"; then
            running=true
            source_label="$domain"
        fi
    fi

    # Fallback check via anchored ps matching
    if [[ "$running" == false ]]; then
        pid="$(omlx_serve_pids | head -n 1 || true)"
        if pid_is_alive "$pid"; then
            running=true
            source_label="unmanaged"
        fi
    fi

    if [[ "$running" == true && -n "$pid" ]]; then
        echo "Status:  RUNNING (PID: $pid, $source_label)"
        local cpu mem cputime stats
        stats="$(ps -p "$pid" -o %cpu=,%mem=,time=,command= 2>/dev/null | head -n 1 || true)"
        read -r cpu mem cputime _ <<< "$stats" || true
        if [[ -n "$cpu" ]]; then
            echo "CPU:     ${cpu}% | Memory: ${mem}% | CPU Time: ${cputime}"
        fi
    else
        echo "Status:  STOPPED"
    fi

    echo -n "Port:    "
    local raw_resp http_code body
    raw_resp="$(curl -s -m 2 -w '\n%{http_code}' -H "Authorization: Bearer $API_KEY" "http://127.0.0.1:$PORT/v1/models" 2>/dev/null || printf '\n000')"
    http_code="${raw_resp##*$'\n'}"
    body="${raw_resp%$'\n'*}"

    if [[ "$http_code" == "200" ]]; then
        echo "http://0.0.0.0:$PORT is REACHABLE (oMLX API Online)"

        echo "Models:"
        local models
        models="$(printf '%s\n' "$body" | grep -Eo '"id"[[:space:]]*:[[:space:]]*"[^"]*"' | cut -d'"' -f4 || true)"
        if [[ -n "$models" ]]; then
            while IFS= read -r m; do
                echo "  - $m"
            done <<< "$models"
        else
            echo "  (No models currently listed)"
        fi
    elif [[ "$http_code" == "401" || "$http_code" == "403" ]]; then
        echo "http://0.0.0.0:$PORT is REACHABLE (HTTP $http_code - check OMLX_API_KEY)"
    elif [[ "$http_code" != "000" && -n "$http_code" ]]; then
        echo "http://127.0.0.1:$PORT returned HTTP $http_code (not ready)"
    else
        echo "http://127.0.0.1:$PORT is NOT reachable"
    fi
    echo "Logs:    $LOG_OUT"
    echo "         $LOG_ERR"
    echo "--------------------------------------------------"
}

cmd_logs() {
    mkdir -p "$LOG_DIR"
    touch "$LOG_OUT" "$LOG_ERR"
    echo "Tailing logs ($LOG_OUT and $LOG_ERR) - press Ctrl+C to exit:"
    tail -n 50 -f "$LOG_OUT" "$LOG_ERR"
}

case "${1:-status}" in
    install)    cmd_install ;;
    uninstall)  cmd_uninstall ;;
    start)      cmd_start ;;
    stop)       cmd_stop ;;
    restart)    cmd_restart ;;
    status)     cmd_status ;;
    logs)       cmd_logs ;;
    help|--help|-h) usage ;;
    *)
        echo "Unknown command: $1" >&2
        usage >&2
        exit 1
        ;;
esac
