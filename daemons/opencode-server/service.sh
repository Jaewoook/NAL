#!/bin/bash
set -euo pipefail

LABEL="ai.opencode.server"
# Always bind to loopback only (exposed externally via Cloudflare Tunnel).
HOSTNAME_BIND="127.0.0.1"
DEFAULT_PORT="4096"
DEFAULT_WORKDIR="$HOME/repos"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVICE_SCRIPT="$SCRIPT_DIR/$(basename "${BASH_SOURCE[0]}")"
ENV_FILE="$SCRIPT_DIR/.env"
SOURCE_PLIST="$SCRIPT_DIR/${LABEL}.plist"
USER_ID="$(id -u)"
LAUNCH_AGENTS_DIR="$HOME/Library/LaunchAgents"
TARGET_PLIST="$LAUNCH_AGENTS_DIR/${LABEL}.plist"
LOG_DIR="$HOME/Library/Logs/opencode"
LOG_OUT="$LOG_DIR/opencode.log"
LOG_ERR="$LOG_DIR/opencode.err.log"
# Effective configuration populated by load_env (precedence: env > .env > default).
OPENCODE_PORT="${OPENCODE_PORT:-}"
OPENCODE_WORKDIR="${OPENCODE_WORKDIR:-}"
OPENCODE_PASSWORD="${OPENCODE_PASSWORD:-}"
PORT="$DEFAULT_PORT"
ENV_LOADED=false
# Absolute path of the resolved opencode binary; set by require_opencode and
# used to identify our processes (ps-based matching) precisely.
OPENCODE_BIN=""

usage() {
    cat <<EOF
Usage: $(basename "$0") <install|uninstall|start|stop|restart|status|logs|help>

Manage the OpenCode v2 API/web server ("opencode serve") on macOS via launchd.

Commands:
  install     Configure and register the LaunchAgent with launchd
  uninstall   Unload and remove the LaunchAgent plist
  start       Start the opencode server service
  stop        Stop the opencode server service
  restart     Restart the opencode server service
  status      Show current service status, PID, and port reachability
  logs        Tail the stdout and stderr log files
  help        Show this help message

Configuration (environment > $ENV_FILE > defaults):
  OPENCODE_PORT       Loopback port on $HOSTNAME_BIND (default: $DEFAULT_PORT)
  OPENCODE_WORKDIR    Working directory for opencode serve (default: ~/repos)
  OPENCODE_PASSWORD   Required server auth password (username is always 'opencode')

Copy .env.example to .env and run restart to apply changes.
EOF
}

load_env() {
    [[ "$ENV_LOADED" == true ]] && return 0
    ENV_LOADED=true

    local file_port="" file_workdir="" file_password=""
    local has_file_port=false has_file_workdir=false has_file_password=false

    if [[ -f "$ENV_FILE" ]]; then
        local raw_line line key val first_char last_char
        while IFS= read -r raw_line || [[ -n "$raw_line" ]]; do
            # Strip trailing CR (CRLF files)
            line="${raw_line%$'\r'}"
            # Strip leading whitespace
            line="${line#"${line%%[![:space:]]*}"}"
            # Skip blank lines and comments
            [[ -z "$line" || "$line" == \#* ]] && continue
            # Allow optional leading `export `
            if [[ "$line" == export[[:space:]]* ]]; then
                line="${line#export}"
                line="${line#"${line%%[![:space:]]*}"}"
            fi
            # Must contain `=`
            [[ "$line" == *=* ]] || continue
            key="${line%%=*}"
            val="${line#*=}"
            # Trim trailing whitespace on key and leading whitespace on value
            key="${key%"${key##*[![:space:]]}"}"
            val="${val#"${val%%[![:space:]]*}"}"

            if [[ ${#val} -ge 2 ]]; then
                first_char="${val:0:1}"
                last_char="${val:${#val}-1:1}"
                if [[ "$first_char" == '"' && "$last_char" == '"' ]] \
                    || [[ "$first_char" == "'" && "$last_char" == "'" ]]; then
                    val="${val:1:${#val}-2}"
                else
                    # Strip unquoted inline comments preceded by whitespace, then trailing whitespace
                    val="${val%%[[:space:]]#*}"
                    val="${val%"${val##*[![:space:]]}"}"
                fi
            else
                val="${val%"${val##*[![:space:]]}"}"
            fi

            case "$key" in
                OPENCODE_PORT)
                    file_port="$val"
                    has_file_port=true
                    ;;
                OPENCODE_WORKDIR)
                    file_workdir="$val"
                    has_file_workdir=true
                    ;;
                OPENCODE_PASSWORD)
                    file_password="$val"
                    has_file_password=true
                    ;;
                *)
                    echo "Warning: ignoring unsupported key '$key' in $ENV_FILE" >&2
                    ;;
            esac
        done < "$ENV_FILE"
    fi

    # Precedence: non-empty environment > .env > defaults
    if [[ -z "$OPENCODE_PORT" ]]; then
        if [[ "$has_file_port" == true && -n "$file_port" ]]; then
            OPENCODE_PORT="$file_port"
        else
            OPENCODE_PORT="$DEFAULT_PORT"
        fi
    fi

    if [[ -z "$OPENCODE_WORKDIR" ]]; then
        if [[ "$has_file_workdir" == true && -n "$file_workdir" ]]; then
            OPENCODE_WORKDIR="$file_workdir"
        else
            OPENCODE_WORKDIR="$DEFAULT_WORKDIR"
        fi
    fi

    if [[ -z "$OPENCODE_PASSWORD" && "$has_file_password" == true ]]; then
        OPENCODE_PASSWORD="$file_password"
    fi

    # Expand leading ~ or $HOME in OPENCODE_WORKDIR
    if [[ "$OPENCODE_WORKDIR" == "~" ]]; then
        OPENCODE_WORKDIR="$HOME"
    elif [[ "$OPENCODE_WORKDIR" == "~/"* ]]; then
        OPENCODE_WORKDIR="$HOME/${OPENCODE_WORKDIR#\~/}"
    elif [[ "$OPENCODE_WORKDIR" == '$HOME' ]]; then
        OPENCODE_WORKDIR="$HOME"
    elif [[ "$OPENCODE_WORKDIR" == '$HOME/'* ]]; then
        OPENCODE_WORKDIR="$HOME/${OPENCODE_WORKDIR#\$HOME/}"
    elif [[ "$OPENCODE_WORKDIR" == '${HOME}' ]]; then
        OPENCODE_WORKDIR="$HOME"
    elif [[ "$OPENCODE_WORKDIR" == '${HOME}/'* ]]; then
        OPENCODE_WORKDIR="$HOME/${OPENCODE_WORKDIR#\$\{HOME\}/}"
    fi

    PORT="$OPENCODE_PORT"
}

validate_config() {
    if [[ ! "$OPENCODE_PORT" =~ ^[1-9][0-9]{0,4}$ ]] || (( OPENCODE_PORT > 65535 )); then
        echo "Error: invalid OPENCODE_PORT '$OPENCODE_PORT' (must be 1-65535). Check $ENV_FILE." >&2
        exit 1
    fi

    if [[ ! -d "$OPENCODE_WORKDIR" ]]; then
        echo "Error: OPENCODE_WORKDIR does not exist or is not a directory: $OPENCODE_WORKDIR" >&2
        echo "Create the directory or update OPENCODE_WORKDIR in $ENV_FILE." >&2
        exit 1
    fi

    if [[ -z "$OPENCODE_PASSWORD" ]]; then
        echo "Error: OPENCODE_PASSWORD is required." >&2
        echo "Copy $SCRIPT_DIR/.env.example to $ENV_FILE and set OPENCODE_PASSWORD." >&2
        exit 1
    fi
}

find_opencode() {
    if [[ -x "/opt/homebrew/bin/opencode" ]]; then
        echo "/opt/homebrew/bin/opencode"
    elif command -v opencode >/dev/null 2>&1; then
        command -v opencode
    elif [[ -x "$HOME/.local/bin/opencode" ]]; then
        echo "$HOME/.local/bin/opencode"
    else
        echo ""
    fi
}

require_opencode() {
    # Resolve the binary once and keep the absolute path in $OPENCODE_BIN so
    # every process-matching helper (pgrep/ps) can identify our server exactly.
    [[ -n "$OPENCODE_BIN" ]] && return 0
    local resolved
    resolved="$(find_opencode)"
    if [[ -z "$resolved" ]]; then
        echo "Error: opencode executable not found. Please ensure opencode is installed." >&2
        exit 1
    fi
    OPENCODE_BIN="$resolved"
}

launchd_pid() {
    # launchd's `pid = N` line (some macOS versions append `;`); empty when the
    # service is stopped/not loaded. Anchored on the exact line with a first
    # match only so unrelated lines (e.g. `pedantic = 0`) cannot match.
    # `|| true`: launchctl exits non-zero when the service is not loaded,
    # which would abort callers under `set -e -o pipefail`.
    launchctl print "gui/$USER_ID/$LABEL" 2>/dev/null \
        | awk '/^[[:space:]]*pid = [0-9]+;?$/ { gsub(/;/, "", $3); print $3; exit }' || true
}

launchd_plist_path() {
    launchctl print "gui/$USER_ID/$LABEL" 2>/dev/null \
        | awk '/^[[:space:]]*path = / { sub(/^[[:space:]]*path = /, ""); sub(/;$/, ""); print; exit }' || true
}

# Return 0 if this script is running inside the process tree of the launchd-
# managed opencode server (e.g. from an OpenCode PTY/agent session). Calling
# `launchctl bootout` from inside that tree kills this script before it can
# call `bootstrap`, leaving the server permanently stopped.
is_inside_managed_service() {
    local managed_pid cur ppid
    managed_pid="$(launchd_pid)"
    [[ -n "$managed_pid" && "$managed_pid" != "0" ]] || return 1
    cur="$$"
    while [[ -n "$cur" && "$cur" != "0" && "$cur" != "1" ]]; do
        [[ "$cur" == "$managed_pid" ]] && return 0
        ppid=$(ps -p "$cur" -o ppid= 2>/dev/null | tr -d '[:space:]' || true)
        [[ -n "$ppid" && "$ppid" != "$cur" ]] || break
        cur="$ppid"
    done
    return 1
}

plist_is_current() {
    [[ -f "$TARGET_PLIST" ]] \
        && grep -Fq "<string>$SERVICE_SCRIPT</string>" "$TARGET_PLIST" \
        && grep -Fq "<string>_run</string>" "$TARGET_PLIST"
}

# Emit the PIDs of `opencode serve ...` processes owned by this user.
# Detection is ps + bash string ops (NOT pgrep -f, whose loose match also
# hits shells, editors, or grep commands that merely contain the string).
# argv is read from the `args` column (full, un-truncated), never the 16-byte
# `comm` column. Rules:
#   * argv[0] must be exactly the resolved binary path, or bare "opencode"
#     (PATH form), or a path ending in /opencode. A renamed copy of another
#     binary cannot match: its args line starts with its own path.
#   * argv[1] must be exactly "serve" - a whole-word check on the field, so
#     "serve" buried in a string, argument value, or comment never matches.
#   * only "serve" as the FIRST argument counts (our launchd form); daemon
#     forms with flags before the subcommand are not matched (conservative:
#     an unrelated "prog --flag serve" sharing argv[0] would otherwise kill
#     it).
opencode_serve_pids() {
    # `-u <uid>` restricts the scan to this user's processes: kill() across
    # users would fail anyway, and a system daemon whose command line
    # contains the same string must never be matched.
    [[ -n "$OPENCODE_BIN" ]] || OPENCODE_BIN=$(find_opencode || true)
    [[ -n "$OPENCODE_BIN" ]] || return 0
    local line pid rest argv0 argv1
    while IFS= read -r line; do
        line=${line#"${line%%[![:space:]]*}"}
        pid=${line%% *}
        rest=${line#"$pid"}
        rest=${rest#"${rest%%[![:space:]]*}"}
        argv0=${rest%% *}
        [[ "$argv0" == "$OPENCODE_BIN" || "$argv0" == opencode || "$argv0" == */opencode ]] || continue
        argv1=${rest#"$argv0"}
        argv1=${argv1#"${argv1%%[![:space:]]*}"}
        argv1=${argv1%% *}
        [[ "$argv1" == "serve" ]] && printf '%s\n' "$pid"
    done < <(ps -u "$USER_ID" -ww -o pid=,args= 2>/dev/null | awk '{ pid = $1; args = $0; sub(/^[0-9]+ +/, "", args); print pid " " args }')
}

is_opencode_pid() {
    local pid="$1"
    [[ -z "$OPENCODE_BIN" ]] && OPENCODE_BIN=$(find_opencode || true)
    [[ -n "$OPENCODE_BIN" ]] || return 1
    # `|| true` inside the substitution: with `set -e -o pipefail`, grep
    # exiting non-zero (PID not found - the common case) would abort the
    # caller with 141 instead of returning false.
    [[ -n "$(opencode_serve_pids | grep -x "$pid" || true)" ]]
}

check_port_conflict() {
    local port_pids managed_pid pid proc_name
    port_pids=$(lsof -nP -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true)
    [[ -z "$port_pids" ]] && return 0
    managed_pid="$(launchd_pid)"

    for pid in $port_pids; do
        [[ -z "$pid" ]] && continue
        # Never touch the PID launchd is currently running for us.
        [[ "$pid" == "$managed_pid" ]] && continue
        # Only terminate confirmed opencode server processes; anything else
        # (e.g. a proxy or dev server bound to the port) is reported, not
        # killed - the service will fail to bind and launchd retries via
        # ThrottleInterval.
        if is_opencode_pid "$pid"; then
            proc_name=$(ps -p "$pid" -o comm= 2>/dev/null || echo "unknown")
            echo "Port $PORT is held by opencode process PID $pid ($proc_name). Terminating it..." >&2
            kill "$pid" 2>/dev/null || true
            sleep 1
        else
            proc_name=$(ps -p "$pid" -o comm= 2>/dev/null || echo "unknown")
            echo "Warning: Port $PORT is held by an unrelated process (PID $pid, $proc_name). Leaving it running; the opencode server may fail to bind." >&2
        fi
    done
}

cmd_install() {
    echo "==> Installing $LABEL LaunchAgent..."
    load_env
    validate_config
    require_opencode
    local bin_dir
    bin_dir="$(dirname "$OPENCODE_BIN")"

    # Every substitution value below is inserted into the plist inside XML
    # <string> elements. XML cannot encode U+2028/U+2029 line/paragraph
    # separators safely in all parsers, so refuse paths containing them.
    # Use UTF-8 octal bytes via printf (macOS /bin/bash 3.2 does not support
    # `$'\u2028'`, treating it as literal characters `\`, `u`, `2`, `0`, `8`).
    local p u2028 u2029
    u2028="$(printf '\342\200\250')"
    u2029="$(printf '\342\200\251')"
    for p in "$HOME" "$SERVICE_SCRIPT" "$bin_dir"; do
        if [[ "$p" == *"$u2028"* || "$p" == *"$u2029"* ]]; then
            echo "Error: path contains a character (U+2028/U+2029) that cannot be written to the plist: $p" >&2
            exit 1
        fi
    done

    # The launchd-bootstrapped plist passes through execve, so the whole
    # rendered file must stay under the 4096-byte execve argument cap; the
    # template's fixed part leaves less than 2 KB for substituted values.
    if (( 4 * ${#HOME} + ${#SERVICE_SCRIPT} + ${#bin_dir} > 1600 )); then
        echo "Error: combined path lengths are too long for the launchd-rendered plist (execve 4096-byte cap)." >&2
        exit 1
    fi

    mkdir -p "$LAUNCH_AGENTS_DIR"
    mkdir -p "$LOG_DIR"

    # Check and clear conflicting processes before bootstrapping
    check_port_conflict

    # Generate target plist with dynamically resolved values. `|` is the sed
    # delimiter, `&` means "the matched text" in sed, and `<`/`>` break XML.
    if [[ "$HOME" =~ [\|\&\<\>] || "$SERVICE_SCRIPT" =~ [\|\&\<\>] || "$bin_dir" =~ [\|\&\<\>] ]]; then
        echo "Error: path contains '|', '&', '<', or '>', which cannot be safely substituted into the plist template." >&2
        exit 1
    fi
    local tmp_plist
    tmp_plist="$(mktemp "${TMPDIR:-/tmp}/${LABEL}.plist.XXXXXX")"
    sed -e "s|__SERVICE_SCRIPT__|$SERVICE_SCRIPT|g" \
        -e "s|__BIN_DIR__|$bin_dir|g" \
        -e "s|__HOME__|$HOME|g" \
        "$SOURCE_PLIST" > "$tmp_plist"
    chmod 644 "$tmp_plist"

    # If the service is already loaded with an identical plist, restart via
    # launchd (`kickstart -k`) instead of bootout + bootstrap. That avoids
    # unnecessary teardown and stays safe even when invoked from inside an
    # OpenCode session.
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1 \
        && [[ -f "$TARGET_PLIST" ]] && cmp -s "$tmp_plist" "$TARGET_PLIST"; then
        rm -f "$tmp_plist"
        echo "LaunchAgent plist is already up to date. Restarting service via launchd..."
        launchctl kickstart -k "gui/$USER_ID/$LABEL" 2>/dev/null \
            || launchctl start "gui/$USER_ID/$LABEL" 2>/dev/null || true
        sleep 1
        echo "==> $LABEL successfully installed and registered."
        cmd_status
        return
    fi

    # A changed plist requires bootout + bootstrap. Refuse if called from a
    # child of the managed server, because bootout would kill this script
    # before bootstrap runs and leave the server stopped.
    if is_inside_managed_service; then
        rm -f "$tmp_plist"
        echo "Error: cannot reinstall $LABEL from inside an OpenCode session." >&2
        echo "Updating the plist requires 'launchctl bootout', which would terminate this shell before 'bootstrap' can run and leave the server down." >&2
        echo "Run './service.sh install' from a regular terminal or SSH session outside OpenCode." >&2
        exit 1
    fi

    mv -f "$tmp_plist" "$TARGET_PLIST"

    # Stop any conflicting instance first
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        echo "Service already loaded. Booting out existing service..."
        launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
    fi

    # Bootstrap service into modern macOS launchd domain. RunAtLoad=true
    # starts the process automatically; avoid immediately following with
    # `kickstart -k`, which would kill the newly spawned process and trigger
    # ThrottleInterval.
    if launchctl bootstrap "gui/$USER_ID" "$TARGET_PLIST" 2>/dev/null; then
        echo "Service bootstrapped successfully."
    else
        # Fallback to legacy launchctl load
        if ! launchctl load -w "$TARGET_PLIST"; then
            echo "Error: failed to load $TARGET_PLIST into launchd." >&2
            exit 1
        fi
        echo "Service loaded via legacy launchctl."
    fi

    sleep 1
    echo "==> $LABEL successfully installed and registered."
    cmd_status
}

cmd_uninstall() {
    echo "==> Uninstalling $LABEL..."
    if is_inside_managed_service && [[ "${OPENCODE_ALLOW_SELF_STOP:-0}" != "1" ]]; then
        echo "Error: refusing to uninstall $LABEL from inside an OpenCode session (this would kill the host server and disconnect the session)." >&2
        echo "Run './service.sh uninstall' from a regular terminal or SSH session outside OpenCode, or set OPENCODE_ALLOW_SELF_STOP=1 to override." >&2
        exit 1
    fi

    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        local loaded_plist
        loaded_plist="$(launchd_plist_path)"
        if [[ -n "$loaded_plist" && "$loaded_plist" != "$TARGET_PLIST" ]]; then
            echo "Warning: loaded $LABEL belongs to $loaded_plist (not $TARGET_PLIST); skipping launchctl bootout." >&2
        else
            launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
        fi
    elif [[ -f "$TARGET_PLIST" ]]; then
        launchctl unload -w "$TARGET_PLIST" 2>/dev/null || true
    fi

    if [[ -f "$TARGET_PLIST" ]]; then
        rm -f "$TARGET_PLIST"
        echo "Removed $TARGET_PLIST"
    fi
    echo "==> $LABEL successfully uninstalled."
}

cmd_start() {
    echo "==> Starting $LABEL..."
    load_env
    validate_config

    if ! [[ -f "$TARGET_PLIST" ]]; then
        echo "LaunchAgent plist not found. Running install first..."
        cmd_install
        return
    fi

    require_opencode

    # An old plist rendered before the .env runner (or moved repo path) is
    # replaced on the next start.
    if ! plist_is_current; then
        echo "Existing LaunchAgent plist is outdated. Re-rendering..."
        cmd_install
        return
    fi

    check_port_conflict

    local was_loaded=true
    if ! launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        was_loaded=false
        if launchctl bootstrap "gui/$USER_ID" "$TARGET_PLIST" 2>/dev/null; then
            echo "Service bootstrapped into launchd."
        elif ! launchctl load -w "$TARGET_PLIST"; then
            echo "Error: failed to load $TARGET_PLIST into launchd." >&2
            exit 1
        fi
    fi

    # Only kickstart when the service was already loaded; a fresh bootstrap
    # starts it via RunAtLoad without hitting ThrottleInterval.
    if [[ "$was_loaded" == true ]]; then
        launchctl kickstart -k "gui/$USER_ID/$LABEL" 2>/dev/null \
            || launchctl start "gui/$USER_ID/$LABEL" 2>/dev/null || true
    fi

    echo "==> Start command issued."
    sleep 1
    cmd_status
}

cmd_stop() {
    echo "==> Stopping $LABEL..."
    if is_inside_managed_service && [[ "${OPENCODE_ALLOW_SELF_STOP:-0}" != "1" ]]; then
        echo "Error: refusing to stop $LABEL from inside an OpenCode session (this would kill the host server and disconnect the session)." >&2
        echo "Run './service.sh stop' from a regular terminal or SSH session outside OpenCode, or set OPENCODE_ALLOW_SELF_STOP=1 to override." >&2
        exit 1
    fi
    require_opencode
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        local loaded_plist
        loaded_plist="$(launchd_plist_path)"
        if [[ -n "$loaded_plist" && "$loaded_plist" != "$TARGET_PLIST" ]]; then
            echo "Warning: loaded $LABEL belongs to $loaded_plist (not $TARGET_PLIST); skipping stop." >&2
            return 0
        fi
        launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
    elif [[ -f "$TARGET_PLIST" ]]; then
        launchctl unload "$TARGET_PLIST" 2>/dev/null || true
    fi

    # Kill any leftover or unmanaged process if still running (ps-based,
    # exact argv matching - see opencode_serve_pids).
    local pids
    pids=$(opencode_serve_pids)
    if [[ -n "$pids" ]]; then
        echo "Stopping remaining opencode serve process(es): $pids"
        kill $pids 2>/dev/null || true
    fi
    echo "==> Stop command completed."
}

cmd_restart() {
    echo "==> Restarting $LABEL..."
    load_env
    validate_config
    require_opencode

    # Prefer an atomic launchd restart (`kickstart -k`) when the LaunchAgent
    # is already loaded with a current plist. Because launchd (PID 1) performs
    # the stop + respawn itself, restarting from inside an OpenCode session
    # cannot kill this script mid-bootout and leave the server stopped.
    if plist_is_current && launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        check_port_conflict
        if launchctl kickstart -k "gui/$USER_ID/$LABEL"; then
            echo "==> Restart command issued."
            sleep 1
            cmd_status
            return
        fi
    fi

    if is_inside_managed_service; then
        echo "Error: cannot run bootout/bootstrap for $LABEL from inside an OpenCode session." >&2
        echo "Bootout would terminate this shell before bootstrap can run, leaving the server down." >&2
        echo "Run './service.sh install' from a regular terminal or SSH session outside OpenCode." >&2
        exit 1
    fi

    cmd_stop
    sleep 1
    cmd_start
}

cmd_run() {
    load_env
    validate_config
    require_opencode
    cd "$OPENCODE_WORKDIR"
    export OPENCODE_PASSWORD
    exec "$OPENCODE_BIN" serve --hostname "$HOSTNAME_BIND" --port "$OPENCODE_PORT"
}

cmd_status() {
    load_env
    echo "--------------------------------------------------"
    echo "Service: $LABEL (LaunchAgent)"

    local running=false
    local pid=""

    # Status needs no binary; a missing opencode must not abort here (the
    # launchd check below still reports the truth). Default guards so the
    # anchored patterns still match a bare `opencode serve ...` argv.
    if [[ -z "$OPENCODE_BIN" ]]; then
        OPENCODE_BIN=$(find_opencode || true)
        OPENCODE_BIN=${OPENCODE_BIN:-opencode}
    fi

    # Check via launchctl print
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        pid=$(launchd_pid)
        if [[ -n "$pid" && "$pid" != "0" ]]; then
            running=true
        fi
    fi

    # Fallback check (anchored argv match via opencode_serve_pids: only a
    # real `opencode serve` invocation, not any process containing the
    # string).
    if [[ "$running" == false ]]; then
        pid=$(opencode_serve_pids | head -n 1 || true)
        if [[ -n "$pid" ]]; then
            running=true
        fi
    fi

    if [[ "$running" == true && -n "$pid" ]]; then
        echo "Status:  RUNNING (PID: $pid)"
        if kill -0 "$pid" 2>/dev/null; then
            # `=` headers suppress the header row; command is last so the
            # fixed fields split cleanly into cpu/mem/time.
            local cpu mem cputime stats
            stats=$(ps -p "$pid" -o %cpu=,%mem=,time=,command= 2>/dev/null | head -n 1)
            read -r cpu mem cputime _ <<<"$stats"
            if [[ -n "$cpu" ]]; then
                echo "CPU:     ${cpu}% | Memory: ${mem}% | CPU Time: ${cputime}"
            fi
        fi
    else
        echo "Status:  STOPPED"
    fi

    echo -n "Port:    "
    if curl -s -m 2 -o /dev/null "http://$HOSTNAME_BIND:$OPENCODE_PORT/" 2>/dev/null; then
        echo "http://$HOSTNAME_BIND:$OPENCODE_PORT is REACHABLE (OpenCode server online)"
    else
        echo "http://$HOSTNAME_BIND:$OPENCODE_PORT is NOT reachable"
    fi
    echo "Workdir: $OPENCODE_WORKDIR"
    if [[ -n "$OPENCODE_PASSWORD" ]]; then
        echo "Auth:    OPENCODE_PASSWORD configured"
    else
        echo "Auth:    OPENCODE_PASSWORD NOT set (configure $ENV_FILE)"
    fi
    if [[ -f "$ENV_FILE" ]]; then
        echo "Env:     $ENV_FILE"
    else
        echo "Env:     $ENV_FILE (not found; using defaults)"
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
    _run)       cmd_run ;;
    help|--help|-h) usage ;;
    *)
        echo "Unknown command: $1" >&2
        usage >&2
        exit 1
        ;;
esac
