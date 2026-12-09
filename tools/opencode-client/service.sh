#!/bin/bash
set -euo pipefail

LABEL="me.jaewook.nal.caddy-opencode"
HOSTNAME_REMOTE="opencode.jaewook.dev"
PORT="14096"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SOURCE_PLIST="$SCRIPT_DIR/${LABEL}.plist"
SOURCE_CADDYFILE="$SCRIPT_DIR/Caddyfile"
USER_ID="$(id -u)"
LAUNCH_AGENTS_DIR="$HOME/Library/LaunchAgents"
TARGET_PLIST="$LAUNCH_AGENTS_DIR/${LABEL}.plist"
CADDYFILE="$HOME/.config/caddy/opencode.Caddyfile"
LOG_DIR="$HOME/Library/Logs/caddy-opencode"
LOG_OUT="$LOG_DIR/caddy-opencode.log"
LOG_ERR="$LOG_DIR/caddy-opencode.err.log"
LOG_ACCESS="$LOG_DIR/caddy-access.log"
ENV_FILE="$SCRIPT_DIR/.env"

# Pre-capture environment variables so precedence is always: env > .env > prompts.
CF_ACCESS_CLIENT_ID="${CF_ACCESS_CLIENT_ID:-}"
CF_ACCESS_CLIENT_SECRET="${CF_ACCESS_CLIENT_SECRET:-}"
OPENCODE_PASSWORD="${OPENCODE_PASSWORD:-}"
CADDY_BIN=""
TMP_FILES=()

cleanup_tmp_files() {
    if [[ ${#TMP_FILES[@]} -gt 0 ]]; then
        rm -f "${TMP_FILES[@]}"
    fi
}
trap cleanup_tmp_files EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

make_temp_file() {
    local var_name="$1" prefix="$2" dir="${3:-${TMPDIR:-/tmp}}" path
    path="$(mktemp "${dir}/${prefix}.XXXXXX")"
    chmod 600 "$path"
    TMP_FILES+=("$path")
    printf -v "$var_name" '%s' "$path"
}

usage() {
    cat <<EOF
Usage: $(basename "$0") <install|uninstall|start|stop|restart|status|logs|help>

Manage the OpenCode Desktop client terminator (local caddy on 127.0.0.1:$PORT
that injects Cloudflare Access + OpenCode Basic Auth headers) on macOS via
launchd. See README.md for the Access/Tunnel prerequisites.

Commands:
  install     Render Caddyfile + LaunchAgent plist and register with launchd
  uninstall   Unload and remove the LaunchAgent plist (keeps $CADDYFILE)
  start       Start the terminator service
  stop        Stop the terminator service
  restart     Re-render .env secrets (if present) and restart the service
  status      Show service status, PID, and terminator health (HTTP code)
  logs        Tail stdout, stderr, and Caddy access log files
  help        Show this help message

Secrets (CF_ACCESS_CLIENT_ID, CF_ACCESS_CLIENT_SECRET, OPENCODE_PASSWORD)
resolve from: environment > $ENV_FILE (copy from .env.example) > prompts.
EOF
}

find_caddy() {
    if command -v caddy >/dev/null 2>&1; then
        command -v caddy
    elif [[ -x "/opt/homebrew/bin/caddy" ]]; then
        echo "/opt/homebrew/bin/caddy"
    elif [[ -x "/usr/local/bin/caddy" ]]; then
        echo "/usr/local/bin/caddy"
    else
        echo ""
    fi
}

require_caddy() {
    [[ -n "$CADDY_BIN" ]] && return 0
    local resolved
    resolved="$(find_caddy)"
    if [[ -z "$resolved" ]]; then
        echo "Error: caddy not found. Install it first: brew install caddy" >&2
        exit 1
    fi
    CADDY_BIN="$resolved"
}

replace_in_var() {
    local var_name="$1" find="$2" rep="$3"
    local str="${!var_name}" out=""
    while [[ "$str" == *"$find"* ]]; do
        out="${out}${str%%"$find"*}${rep}"
        str="${str#*"$find"}"
    done
    printf -v "$var_name" '%s%s' "$out" "$str"
}

xml_escape_in_var() {
    local var_name="$1"
    replace_in_var "$var_name" "&" "&amp;"
    replace_in_var "$var_name" "<" "&lt;"
    replace_in_var "$var_name" ">" "&gt;"
}

curl_quote() {
    local val="$1"
    replace_in_var val '\' '\\'
    replace_in_var val '"' '\"'
    printf '"%s"' "$val"
}

is_safe_caddy_header_token() {
    local val="$1" rem
    [[ -n "$val" ]] || return 1
    # Apply LC_ALL=C to tr (strict ASCII graphic bytes 0x21-0x7E) and append a
    # sentinel so command substitution cannot strip trailing newlines.
    rem=$(printf '%s' "$val" | LC_ALL=C tr -d '[:graph:]'; printf 'x')
    [[ "$rem" == "x" ]] || return 1
    [[ "$val" != *'"'* && "$val" != *'\'* && "$val" != *'{'* && "$val" != *'}'* ]]
}

check_env_permissions() {
    [[ -f "$ENV_FILE" ]] || return 0
    local perms
    perms=$(stat -L -f '%Lp' "$ENV_FILE" 2>/dev/null || true)
    if [[ -n "$perms" && "$perms" =~ ^[0-7]{1,4}$ ]] && (( (8#$perms & 077) != 0 )); then
        echo "Warning: $ENV_FILE has permissions $perms (group/world accessible). Run: chmod 600 $ENV_FILE" >&2
    fi
}

load_env_file() {
    [[ -f "$ENV_FILE" ]] || return 0
    check_env_permissions

    local file_client_id="" file_client_secret="" file_password=""
    local has_client_id=false has_client_secret=false has_password=false
    local raw_line line key raw_val val trimmed first_char rest after after_trimmed

    while IFS= read -r raw_line || [[ -n "$raw_line" ]]; do
        line="${raw_line%$'\r'}"
        line="${line#"${line%%[![:space:]]*}"}"
        [[ -z "$line" || "$line" == \#* ]] && continue
        if [[ "$line" == export[[:space:]]* ]]; then
            line="${line#export}"
            line="${line#"${line%%[![:space:]]*}"}"
        fi
        [[ "$line" == *=* ]] || continue
        key="${line%%=*}"
        raw_val="${line#*=}"
        key="${key%"${key##*[![:space:]]}"}"
        val="${raw_val#"${raw_val%%[![:space:]]*}"}"

        # Handle `KEY= # comment` (whitespace before `#` with no value)
        if [[ "$raw_val" == [[:space:]]* && "$val" == \#* ]]; then
            val=""
        elif [[ -n "$val" ]]; then
            first_char="${val:0:1}"
            if [[ "$first_char" == "'" || "$first_char" == '"' ]]; then
                trimmed="${val%"${val##*[![:space:]]}"}"
                rest="${val:1}"
                if [[ "$rest" == *"$first_char"* ]]; then
                    after="${rest#*"$first_char"}"
                    after_trimmed="${after#"${after%%[![:space:]]*}"}"
                    if [[ -z "$after_trimmed" || "$after_trimmed" == \#* ]]; then
                        val="${rest%%"$first_char"*}"
                    elif [[ ${#trimmed} -ge 2 && "${trimmed:${#trimmed}-1:1}" == "$first_char" ]]; then
                        val="${trimmed:1:${#trimmed}-2}"
                    else
                        val="$trimmed"
                    fi
                else
                    val="$trimmed"
                fi
            else
                val="${val%%[[:space:]]#*}"
                val="${val%"${val##*[![:space:]]}"}"
            fi
        fi

        case "$key" in
            CF_ACCESS_CLIENT_ID)
                file_client_id="$val"
                has_client_id=true
                ;;
            CF_ACCESS_CLIENT_SECRET)
                file_client_secret="$val"
                has_client_secret=true
                ;;
            OPENCODE_PASSWORD)
                file_password="$val"
                has_password=true
                ;;
            *)
                echo "Warning: ignoring unsupported key '$key' in $ENV_FILE" >&2
                ;;
        esac
    done < "$ENV_FILE"

    # Precedence: non-empty environment > .env
    if [[ -z "$CF_ACCESS_CLIENT_ID" && "$has_client_id" == true ]]; then
        CF_ACCESS_CLIENT_ID="$file_client_id"
    fi
    if [[ -z "$CF_ACCESS_CLIENT_SECRET" && "$has_client_secret" == true ]]; then
        CF_ACCESS_CLIENT_SECRET="$file_client_secret"
    fi
    if [[ -z "$OPENCODE_PASSWORD" && "$has_password" == true ]]; then
        OPENCODE_PASSWORD="$file_password"
    fi
}

validate_secrets() {
    if ! is_safe_caddy_header_token "$CF_ACCESS_CLIENT_ID"; then
        echo "Error: CF_ACCESS_CLIENT_ID contains invalid characters (whitespace, control chars, quotes, backslashes, or braces)." >&2
        exit 1
    fi
    if ! is_safe_caddy_header_token "$CF_ACCESS_CLIENT_SECRET"; then
        echo "Error: CF_ACCESS_CLIENT_SECRET contains invalid characters (whitespace, control chars, quotes, backslashes, or braces)." >&2
        exit 1
    fi
    if [[ -z "$OPENCODE_PASSWORD" || "$OPENCODE_PASSWORD" == *$'\r'* || "$OPENCODE_PASSWORD" == *$'\n'* ]]; then
        echo "Error: OPENCODE_PASSWORD must be non-empty and single-line." >&2
        exit 1
    fi
}

ensure_secrets() {
    load_env_file

    local entry var label secret value
    for entry in "CF_ACCESS_CLIENT_ID:Client ID (ends in .access):0" \
                 "CF_ACCESS_CLIENT_SECRET:Client Secret:1" \
                 "OPENCODE_PASSWORD:OpenCode server password:1"; do
        var="${entry%%:*}"
        label="${entry#*:}"; label="${label%:*}"
        secret="${entry##*:}"
        while [[ -z "${!var}" ]]; do
            if [[ ! -t 0 ]]; then
                echo "Error: $var is required (export it or fill $ENV_FILE)." >&2
                exit 1
            fi
            if [[ "$secret" == 1 ]]; then
                if ! IFS= read -r -s -p "$var ($label): " value; then
                    echo >&2
                    echo "Error: $var is required." >&2
                    exit 1
                fi
                echo
            else
                if ! IFS= read -r -p "$var ($label): " value; then
                    echo >&2
                    echo "Error: $var is required." >&2
                    exit 1
                fi
            fi
            if [[ -z "$value" ]]; then
                echo "Error: $var cannot be empty." >&2
            else
                printf -v "$var" '%s' "$value"
            fi
        done
    done

    validate_secrets
}

validate_paths() {
    local p u2028 u2029
    u2028="$(printf '\342\200\250')"
    u2029="$(printf '\342\200\251')"
    for p in "$HOME" "$CADDY_BIN" "$CADDYFILE" "$LOG_OUT" "$LOG_ERR" "$LOG_ACCESS"; do
        if [[ "$p" == *$'\r'* || "$p" == *$'\n'* || "$p" == *"$u2028"* || "$p" == *"$u2029"* ]]; then
            echo "Error: path contains an unsupported line-separator character: $p" >&2
            exit 1
        fi
    done
    if [[ "$LOG_ACCESS" == *'"'* || "$LOG_ACCESS" == *'\'* || "$LOG_ACCESS" == *'{'* || "$LOG_ACCESS" == *'}'* ]]; then
        echo "Error: access log path contains Caddyfile-unsafe characters (\", \\, {, }): $LOG_ACCESS" >&2
        exit 1
    fi
}

render_caddyfile() {
    require_caddy
    validate_paths
    if [[ ! -f "$SOURCE_CADDYFILE" ]]; then
        echo "Error: Caddyfile template not found: $SOURCE_CADDYFILE" >&2
        exit 1
    fi

    local basic_auth tmp_caddyfile line
    basic_auth=$(printf 'opencode:%s' "$OPENCODE_PASSWORD" | base64 | tr -d '\r\n')

    mkdir -p "$(dirname "$CADDYFILE")" "$LOG_DIR"
    make_temp_file tmp_caddyfile ".${LABEL}.Caddyfile" "$(dirname "$CADDYFILE")"

    while IFS= read -r line || [[ -n "$line" ]]; do
        replace_in_var line "__PORT__" "$PORT"
        replace_in_var line "__HOSTNAME__" "$HOSTNAME_REMOTE"
        replace_in_var line "__ACCESS_LOG__" "$LOG_ACCESS"
        replace_in_var line "__CF_ACCESS_CLIENT_ID__" "$CF_ACCESS_CLIENT_ID"
        replace_in_var line "__CF_ACCESS_CLIENT_SECRET__" "$CF_ACCESS_CLIENT_SECRET"
        replace_in_var line "__OPENCODE_BASIC_AUTH__" "$basic_auth"
        printf '%s\n' "$line"
    done < "$SOURCE_CADDYFILE" > "$tmp_caddyfile"

    if ! "$CADDY_BIN" validate --config "$tmp_caddyfile" --adapter caddyfile >/dev/null; then
        echo "Error: rendered Caddyfile failed validation; existing $CADDYFILE was not modified." >&2
        exit 1
    fi

    if [[ -f "$CADDYFILE" ]] && ! cmp -s "$tmp_caddyfile" "$CADDYFILE"; then
        local backup_path="$CADDYFILE.bak.$(date +%Y%m%d%H%M%S)"
        (umask 077 && cp "$CADDYFILE" "$backup_path")
        chmod 600 "$backup_path"
        echo "Existing Caddyfile backed up as $backup_path"
    fi

    mv -f "$tmp_caddyfile" "$CADDYFILE"
    chmod 600 "$CADDYFILE"
    echo "Rendered $CADDYFILE"
}

render_plist_to() {
    local out_path="$1"
    require_caddy
    validate_paths
    if [[ ! -f "$SOURCE_PLIST" ]]; then
        echo "Error: LaunchAgent plist template not found: $SOURCE_PLIST" >&2
        exit 1
    fi

    local xml_home="$HOME" xml_caddy_bin="$CADDY_BIN" xml_caddyfile="$CADDYFILE"
    local xml_log_out="$LOG_OUT" xml_log_err="$LOG_ERR" line
    xml_escape_in_var xml_home
    xml_escape_in_var xml_caddy_bin
    xml_escape_in_var xml_caddyfile
    xml_escape_in_var xml_log_out
    xml_escape_in_var xml_log_err

    while IFS= read -r line || [[ -n "$line" ]]; do
        replace_in_var line "__HOME__" "$xml_home"
        replace_in_var line "__CADDY_BIN__" "$xml_caddy_bin"
        replace_in_var line "__CADDYFILE__" "$xml_caddyfile"
        replace_in_var line "__LOG_OUT__" "$xml_log_out"
        replace_in_var line "__LOG_ERR__" "$xml_log_err"
        printf '%s\n' "$line"
    done < "$SOURCE_PLIST" > "$out_path"

    if ! plutil -lint "$out_path" >/dev/null; then
        echo "Error: rendered LaunchAgent plist failed plutil validation." >&2
        exit 1
    fi
}

validate_remote() {
    echo "==> Verifying Cloudflare Access + OpenCode auth against https://$HOSTNAME_REMOTE ..."
    local tmp_body code body
    make_temp_file tmp_body "${LABEL}.check"

    code=$(curl -s -m 15 -K - -o "$tmp_body" -w '%{http_code}' "https://$HOSTNAME_REMOTE/api/info" <<EOF || true
header = $(curl_quote "CF-Access-Client-Id: $CF_ACCESS_CLIENT_ID")
header = $(curl_quote "CF-Access-Client-Secret: $CF_ACCESS_CLIENT_SECRET")
user = $(curl_quote "opencode:$OPENCODE_PASSWORD")
EOF
    )
    code="${code:-000}"
    code="${code:0:3}"
    body=$(head -c 200 "$tmp_body" 2>/dev/null || true)

    case "$code" in
        200) echo "    Remote OK" ;;
        401)
            if printf '%s' "$body" | grep -qi '<html\|<!doctype'; then
                echo "Error: 401 from Cloudflare — service token headers rejected. Re-check Client ID/Secret." >&2
            else
                echo "Error: 401 from OpenCode — wrong OPENCODE_PASSWORD. Verify on Axis: curl -u opencode:<pass> http://127.0.0.1:4096/api/info" >&2
            fi
            exit 1 ;;
        403) echo "Error: 403 — Access rejected the token. Check Service Auth policy is attached to the $HOSTNAME_REMOTE application. See README." >&2; exit 1 ;;
        302|301) echo "Error: Redirect to login — service token not accepted (same fix as 403)." >&2; exit 1 ;;
        000) echo "Error: Could not reach https://$HOSTNAME_REMOTE — check DNS/tunnel/egress." >&2; exit 1 ;;
        *)   echo "Error: Unexpected HTTP $code: $body" >&2; exit 1 ;;
    esac
}

launchd_pid_for_label() {
    local target_label="$1"
    launchctl print "gui/$USER_ID/$target_label" 2>/dev/null \
        | awk '/^[[:space:]]*pid = [0-9]+;?$/ { gsub(/;/, "", $3); print $3; exit }' || true
}

launchd_pid() {
    launchd_pid_for_label "$LABEL"
}

launchd_plist_path() {
    launchctl print "gui/$USER_ID/$LABEL" 2>/dev/null \
        | awk '/^[[:space:]]*path = / { sub(/^[[:space:]]*path = /, ""); sub(/;$/, ""); print; exit }' || true
}

is_caddy_argv0() {
    local argv0="$1"
    [[ ( -n "$CADDY_BIN" && "$argv0" == "$CADDY_BIN" ) || "$argv0" == "caddy" || "$argv0" == */caddy ]]
}

# Emit PIDs of `caddy run --config <CADDYFILE>` processes owned by this user.
caddy_terminator_pids() {
    [[ -n "$CADDY_BIN" ]] || CADDY_BIN="$(find_caddy || true)"
    local line pid rest argv0 args
    while IFS= read -r line; do
        line="${line#"${line%%[![:space:]]*}"}"
        [[ -n "$line" ]] || continue
        pid="${line%% *}"
        rest="${line#"$pid"}"
        rest="${rest#"${rest%%[![:space:]]*}"}"
        if [[ -n "$CADDY_BIN" && "$rest" == "$CADDY_BIN "* ]]; then
            args="${rest#"$CADDY_BIN"}"
        else
            argv0="${rest%% *}"
            is_caddy_argv0 "$argv0" || continue
            args="${rest#"$argv0"}"
        fi
        args="${args#"${args%%[![:space:]]*}"}"
        if [[ "$args" == "run --config $CADDYFILE" || "$args" == "run --config $CADDYFILE "* ]]; then
            printf '%s\n' "$pid"
        fi
    done < <(ps -u "$USER_ID" -ww -o pid=,args= 2>/dev/null || true)
}

is_caddy_pid() {
    local pid="$1" line proc_uid args argv0
    [[ -n "$CADDY_BIN" ]] || CADDY_BIN="$(find_caddy || true)"
    # Note: on macOS BSD ps, -u and -p are OR'ed (union), so select by -p only
    # and check uid explicitly.
    line=$(ps -p "$pid" -ww -o uid=,args= 2>/dev/null | head -n 1 || true)
    line="${line#"${line%%[![:space:]]*}"}"
    [[ -n "$line" ]] || return 1
    proc_uid="${line%% *}"
    [[ "$proc_uid" == "$USER_ID" ]] || return 1
    args="${line#"$proc_uid"}"
    args="${args#"${args%%[![:space:]]*}"}"
    [[ -n "$args" ]] || return 1
    if [[ -n "$CADDY_BIN" && ( "$args" == "$CADDY_BIN" || "$args" == "$CADDY_BIN "* ) ]]; then
        return 0
    fi
    argv0="${args%% *}"
    is_caddy_argv0 "$argv0"
}

terminate_pid() {
    local pid="$1" tries=0
    kill "$pid" 2>/dev/null || return 0
    while kill -0 "$pid" 2>/dev/null && (( tries < 15 )); do
        sleep 0.2
        tries=$((tries + 1))
    done
    if kill -0 "$pid" 2>/dev/null; then
        echo "Warning: PID $pid did not exit after SIGTERM; sending SIGKILL..." >&2
        kill -9 "$pid" 2>/dev/null || true
        tries=0
        while kill -0 "$pid" 2>/dev/null && (( tries < 5 )); do
            sleep 0.2
            tries=$((tries + 1))
        done
    fi
}

stop_remaining_terminators() {
    local pids pid
    pids=$(caddy_terminator_pids)
    if [[ -n "$pids" ]]; then
        echo "Stopping remaining caddy terminator process(es): $pids"
        while IFS= read -r pid; do
            [[ -n "$pid" ]] && terminate_pid "$pid"
        done <<< "$pids"
    fi
}

check_port_conflict() {
    local port_pids managed_pid brew_pid="" pid proc_name
    local has_foreign_caddy=false brew_holds_port=false
    port_pids=$(lsof -nP -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true)
    [[ -z "$port_pids" ]] && return 0

    managed_pid="$(launchd_pid)"
    brew_pid="$(launchd_pid_for_label "homebrew.mxcl.caddy")"

    for pid in $port_pids; do
        [[ -z "$pid" || "$pid" == "$managed_pid" ]] && continue
        if [[ -n "$brew_pid" && "$pid" == "$brew_pid" ]]; then
            brew_holds_port=true
            has_foreign_caddy=true
            break
        fi
        if is_caddy_pid "$pid"; then
            has_foreign_caddy=true
        fi
    done

    # Stop brew-managed caddy only when it is the process holding port $PORT
    # (or when its launchd PID cannot be resolved and a foreign caddy holds the port),
    # so an unrelated brew caddy on other ports is left running.
    if [[ "$brew_holds_port" == true || ( -z "$brew_pid" && "$has_foreign_caddy" == true ) ]] \
        && command -v brew >/dev/null 2>&1 \
        && brew services list 2>/dev/null | awk -v l=caddy '$1==l && $2=="started"' | grep -q .; then
        echo "Stopping brew services caddy; $LABEL takes over port $PORT."
        brew services stop caddy || true
        sleep 1
        port_pids=$(lsof -nP -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true)
        [[ -z "$port_pids" ]] && return 0
    fi

    for pid in $port_pids; do
        [[ -z "$pid" || "$pid" == "$managed_pid" ]] && continue
        proc_name=$(ps -p "$pid" -o comm= 2>/dev/null || echo "unknown")
        if is_caddy_pid "$pid"; then
            echo "Warning: Port $PORT held by stray caddy PID $pid ($proc_name). Terminating it..." >&2
            terminate_pid "$pid"
        else
            echo "Warning: Port $PORT is held by an unrelated process (PID $pid, $proc_name). Leaving it running; $LABEL may fail to bind." >&2
        fi
    done
}

wait_for_bootout() {
    local old_pid="${1:-}" tries=0
    while (( tries < 25 )); do
        if ! launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
            if [[ -z "$old_pid" ]] || ! kill -0 "$old_pid" 2>/dev/null; then
                return 0
            fi
        fi
        sleep 0.2
        tries=$((tries + 1))
    done
}

wait_for_port() {
    local old_pid="${1:-}" tries=0 current_pid port_pids p
    while (( tries < 25 )); do
        current_pid="$(launchd_pid)"
        port_pids=$(lsof -nP -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true)
        if [[ -n "$port_pids" ]]; then
            if [[ -n "$old_pid" ]]; then
                for p in $port_pids; do
                    if [[ "$p" != "$old_pid" && ( -z "$current_pid" || "$p" == "$current_pid" ) ]]; then
                        return 0
                    fi
                done
            elif [[ -n "$current_pid" ]]; then
                for p in $port_pids; do
                    if [[ "$p" == "$current_pid" ]]; then
                        return 0
                    fi
                done
            else
                return 0
            fi
        fi
        sleep 0.2
        tries=$((tries + 1))
    done
}

load_launch_agent() {
    local bootstrap_err
    launchctl enable "gui/$USER_ID/$LABEL" 2>/dev/null || true
    if bootstrap_err=$(launchctl bootstrap "gui/$USER_ID" "$TARGET_PLIST" 2>&1); then
        echo "Service bootstrapped successfully."
    else
        echo "Warning: launchctl bootstrap failed (${bootstrap_err:-unknown error}); trying legacy launchctl load..." >&2
        if ! launchctl load -w "$TARGET_PLIST"; then
            echo "Error: failed to load $TARGET_PLIST into launchd." >&2
            exit 1
        fi
        echo "Service loaded via legacy launchctl."
    fi
}

install_or_reload_plist() {
    mkdir -p "$LAUNCH_AGENTS_DIR"
    local tmp_plist loaded_plist="" old_pid=""
    make_temp_file tmp_plist ".${LABEL}.plist" "$LAUNCH_AGENTS_DIR"
    render_plist_to "$tmp_plist"

    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        loaded_plist="$(launchd_plist_path)"
        old_pid="$(launchd_pid)"
        if [[ ( -z "$loaded_plist" || "$loaded_plist" == "$TARGET_PLIST" ) \
            && -f "$TARGET_PLIST" ]] && cmp -s "$tmp_plist" "$TARGET_PLIST"; then
            echo "LaunchAgent plist is already up to date. Reloading service via launchd..."
            if launchctl kickstart -k "gui/$USER_ID/$LABEL" 2>/dev/null; then
                rm -f "$tmp_plist"
                wait_for_port "$old_pid"
                return 0
            fi
            echo "Warning: launchctl kickstart failed; re-bootstrapping service..." >&2
        fi
    fi

    mv -f "$tmp_plist" "$TARGET_PLIST"
    chmod 600 "$TARGET_PLIST"

    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        [[ -n "$old_pid" ]] || old_pid="$(launchd_pid)"
        echo "Service already loaded. Booting out existing service..."
        launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
        wait_for_bootout "$old_pid"
    fi

    # RunAtLoad=true starts the process on bootstrap; do not follow with
    # `kickstart -k`, which would immediately kill it and hit ThrottleInterval.
    load_launch_agent
    wait_for_port "$old_pid"
}

cmd_install() {
    echo "==> Installing $LABEL LaunchAgent..."
    require_caddy
    ensure_secrets
    validate_remote

    mkdir -p "$LAUNCH_AGENTS_DIR" "$LOG_DIR"
    render_caddyfile
    check_port_conflict
    install_or_reload_plist

    echo "==> $LABEL successfully installed and registered."
    cmd_status
}

cmd_uninstall() {
    echo "==> Uninstalling $LABEL..."
    local foreign_loaded=false old_pid=""
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        local loaded_plist
        loaded_plist="$(launchd_plist_path)"
        if [[ -n "$loaded_plist" && "$loaded_plist" != "$TARGET_PLIST" ]]; then
            echo "Warning: loaded $LABEL belongs to $loaded_plist (not $TARGET_PLIST); skipping launchctl bootout." >&2
            foreign_loaded=true
        else
            old_pid="$(launchd_pid)"
            launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
            wait_for_bootout "$old_pid"
        fi
    elif [[ -f "$TARGET_PLIST" ]]; then
        # Omit `-w` so launchd does not record Disabled=true for future installs.
        launchctl unload "$TARGET_PLIST" 2>/dev/null || true
    fi

    if [[ "$foreign_loaded" == false ]]; then
        stop_remaining_terminators
    fi

    if [[ -f "$TARGET_PLIST" ]]; then
        rm -f "$TARGET_PLIST"
        echo "Removed $TARGET_PLIST"
    fi
    echo "==> $LABEL successfully uninstalled. ($CADDYFILE kept; delete it manually to remove local credentials.)"
}

cmd_start() {
    echo "==> Starting $LABEL..."
    if [[ ! -f "$TARGET_PLIST" || ! -f "$CADDYFILE" ]]; then
        echo "LaunchAgent plist or Caddyfile not found. Running install first..."
        cmd_install
        return
    fi

    require_caddy
    if ! "$CADDY_BIN" validate --config "$CADDYFILE" --adapter caddyfile >/dev/null; then
        echo "Error: existing $CADDYFILE failed validation. Run '$(basename "$0") install' to regenerate it." >&2
        exit 1
    fi

    mkdir -p "$LOG_DIR"
    check_port_conflict

    local was_loaded=true old_pid=""
    if ! launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        was_loaded=false
        load_launch_agent
    fi

    if [[ "$was_loaded" == true ]]; then
        old_pid="$(launchd_pid)"
        if ! launchctl kickstart -k "gui/$USER_ID/$LABEL" 2>/dev/null; then
            if ! launchctl start "$LABEL" 2>/dev/null; then
                echo "Error: failed to start $LABEL via launchctl." >&2
                exit 1
            fi
        fi
    fi

    echo "==> Start command issued."
    wait_for_port "$old_pid"
    cmd_status
}

cmd_stop() {
    echo "==> Stopping $LABEL..."
    local old_pid=""
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        local loaded_plist
        loaded_plist="$(launchd_plist_path)"
        if [[ -n "$loaded_plist" && "$loaded_plist" != "$TARGET_PLIST" ]]; then
            echo "Warning: loaded $LABEL belongs to $loaded_plist (not $TARGET_PLIST); skipping stop." >&2
            return 0
        fi
        old_pid="$(launchd_pid)"
        launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
        wait_for_bootout "$old_pid"
    elif [[ -f "$TARGET_PLIST" ]]; then
        launchctl unload "$TARGET_PLIST" 2>/dev/null || true
    fi

    stop_remaining_terminators
    echo "==> Stop command completed."
}

cmd_restart() {
    echo "==> Restarting $LABEL..."
    if [[ ! -f "$TARGET_PLIST" ]]; then
        echo "LaunchAgent plist not found. Running install first..."
        cmd_install
        return
    fi

    require_caddy
    if [[ -f "$ENV_FILE" || -n "$CF_ACCESS_CLIENT_ID" || -n "$CF_ACCESS_CLIENT_SECRET" || -n "$OPENCODE_PASSWORD" || ! -f "$CADDYFILE" ]]; then
        ensure_secrets
        validate_remote
        render_caddyfile
    else
        echo "No $ENV_FILE or secret env vars set; restarting with existing $CADDYFILE."
        if ! "$CADDY_BIN" validate --config "$CADDYFILE" --adapter caddyfile >/dev/null; then
            echo "Error: existing $CADDYFILE failed validation. Run '$(basename "$0") install' to regenerate it." >&2
            exit 1
        fi
    fi

    mkdir -p "$LOG_DIR"
    check_port_conflict
    install_or_reload_plist

    echo "==> Restart command issued."
    cmd_status
}

cmd_status() {
    echo "--------------------------------------------------"
    echo "Service: $LABEL (LaunchAgent)"

    local running=false pid="" code tmp_body body
    if launchctl print "gui/$USER_ID/$LABEL" >/dev/null 2>&1; then
        pid="$(launchd_pid)"
        if [[ -n "$pid" && "$pid" != "0" ]]; then
            running=true
        fi
    fi
    if [[ "$running" == false ]]; then
        pid=$(caddy_terminator_pids | head -n 1 || true)
        [[ -n "$pid" ]] && running=true
    fi

    if [[ "$running" == true && -n "$pid" ]]; then
        echo "Status:  RUNNING (PID: $pid)"
    else
        echo "Status:  STOPPED"
    fi

    make_temp_file tmp_body "${LABEL}.status"
    echo -n "Port:    http://127.0.0.1:$PORT "
    code=$(curl -s --noproxy '127.0.0.1' -o "$tmp_body" -w '%{http_code}' -m 10 "http://127.0.0.1:$PORT/api/info" || true)
    code="${code:-000}"
    code="${code:0:3}"
    body=$(head -c 200 "$tmp_body" 2>/dev/null || true)

    case "$code" in
        200)  echo "REACHABLE (terminator healthy)" ;;
        401)
            if printf '%s' "$body" | grep -qi '<html\|<!doctype'; then
                echo "401 — Cloudflare Access rejected service token (re-check .env and restart)"
            else
                echo "401 — OpenCode password mismatch (Axis restarted? update .env and restart)"
            fi ;;
        403)  echo "403 — Access rejected (token revoked / policy detached, see README)" ;;
        301|302) echo "HTTP $code — Redirect to Access login (service token not accepted, see README)" ;;
        000)  echo "NOT reachable" ;;
        *)    echo "HTTP $code" ;;
    esac
    echo "Config:  $CADDYFILE"
    echo "Logs:    $LOG_OUT"
    echo "         $LOG_ERR"
    echo "         $LOG_ACCESS"
    echo "--------------------------------------------------"
}

cmd_logs() {
    mkdir -p "$LOG_DIR"
    touch "$LOG_OUT" "$LOG_ERR" "$LOG_ACCESS"
    echo "Tailing logs ($LOG_OUT, $LOG_ERR, $LOG_ACCESS) - press Ctrl+C to exit:"
    tail -n 50 -f "$LOG_OUT" "$LOG_ERR" "$LOG_ACCESS"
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
