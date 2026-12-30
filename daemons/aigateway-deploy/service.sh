#!/bin/bash
set -euo pipefail

LABEL="ai.nal.aigateway-deploy"
HOSTNAME_BIND="127.0.0.1"
DEFAULT_PORT="18420"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
SERVICE_SCRIPT="$SCRIPT_DIR/$(basename "${BASH_SOURCE[0]}")"
SERVER_SCRIPT="$SCRIPT_DIR/server.py"
ENV_FILE="$SCRIPT_DIR/.env"
SOURCE_PLIST="$SCRIPT_DIR/${LABEL}.plist"
USER_ID="$(id -u)"
LAUNCH_AGENTS_DIR="$HOME/Library/LaunchAgents"
TARGET_PLIST="$LAUNCH_AGENTS_DIR/${LABEL}.plist"
LOG_DIR="$HOME/Library/Logs/aigateway-deploy"
LOG_OUT="$LOG_DIR/aigateway-deploy.log"
LOG_ERR="$LOG_DIR/aigateway-deploy.err.log"
TMP_PLIST=""
ENV_LOADED=false

AIGATEWAY_DEPLOY_PORT="${AIGATEWAY_DEPLOY_PORT:-}"
DEPLOY_WEBHOOK_SECRET="${DEPLOY_WEBHOOK_SECRET:-}"
GITHUB_REPO="${GITHUB_REPO:-}"
GITHUB_BRANCH="${GITHUB_BRANCH:-}"
GITHUB_CONFIG_PATH="${GITHUB_CONFIG_PATH:-}"
GITHUB_TOKEN="${GITHUB_TOKEN:-}"
NAL_REPO_DIR="${NAL_REPO_DIR:-}"
AIGATEWAY_SERVICE_DIR="${AIGATEWAY_SERVICE_DIR:-}"
AIGATEWAY_STATE_DIR="${AIGATEWAY_STATE_DIR:-}"
AIGATEWAY_CONFIG_PATH="${AIGATEWAY_CONFIG_PATH:-}"
REQUIRE_OMLX_CHECK="${REQUIRE_OMLX_CHECK:-}"
OMLX_API_BASE="${OMLX_API_BASE:-}"
OMLX_API_KEY="${OMLX_API_KEY:-}"
OMLX_CHECK_VIA_DOCKER="${OMLX_CHECK_VIA_DOCKER:-}"
AIGATEWAY_CONTAINER_NAME="${AIGATEWAY_CONTAINER_NAME:-}"
AIGATEWAY_URL="${AIGATEWAY_URL:-}"
AIGATEWAY_API_KEY="${AIGATEWAY_API_KEY:-}"
HEALTH_TIMEOUT_SECONDS="${HEALTH_TIMEOUT_SECONDS:-}"
HEALTH_POLL_INTERVAL_SECONDS="${HEALTH_POLL_INTERVAL_SECONDS:-}"
REPLAY_WINDOW_SECONDS="${REPLAY_WINDOW_SECONDS:-}"
SLACK_WEBHOOK_URL="${SLACK_WEBHOOK_URL:-}"
DOCKER_BIN="${DOCKER_BIN:-}"

cleanup_tmp() {
    if [[ -n "${TMP_PLIST:-}" ]]; then
        rm -f "$TMP_PLIST"
    fi
}
trap cleanup_tmp EXIT

usage() {
    cat <<EOF
Usage: $(basename "$0") <install|uninstall|start|stop|restart|status|logs|help>

Manage the AI Gateway signed deploy webhook daemon on macOS via launchd.

Commands:
  install     Configure and register the LaunchAgent with launchd
  uninstall   Unload and remove the LaunchAgent plist
  start       Start the deploy webhook daemon (idempotent if already running)
  stop        Stop the deploy webhook daemon
  restart     Restart the deploy webhook daemon
  status      Show current service status, PID, and loopback health check
  logs        Tail stdout and stderr log files
  help        Show this help message

Copy $SCRIPT_DIR/.env.example to $ENV_FILE before running install/start.
EOF
}

require_non_root() {
    if (( USER_ID == 0 )); then
        echo "Error: do not run with sudo; $LABEL is a non-root user LaunchAgent." >&2
        exit 1
    fi
}

expand_home_path() {
    local val="$1"
    if [[ "$val" == "~" ]]; then
        printf '%s' "$HOME"
    elif [[ "$val" == "~/"* ]]; then
        printf '%s/%s' "$HOME" "${val#\~/}"
    elif [[ "$val" == '$HOME' ]]; then
        printf '%s' "$HOME"
    elif [[ "$val" == '$HOME/'* ]]; then
        printf '%s/%s' "$HOME" "${val#\$HOME/}"
    elif [[ "$val" == '${HOME}' ]]; then
        printf '%s' "$HOME"
    elif [[ "$val" == '${HOME}/'* ]]; then
        printf '%s/%s' "$HOME" "${val#\$\{HOME\}/}"
    else
        printf '%s' "$val"
    fi
}

load_env() {
    [[ "$ENV_LOADED" == true ]] && return 0
    ENV_LOADED=true

    if [[ -f "$ENV_FILE" ]]; then
        local raw_line line key val first_char last_char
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
            val="${line#*=}"
            key="${key%"${key##*[![:space:]]}"}"
            val="${val#"${val%%[![:space:]]*}"}"

            if [[ ${#val} -ge 2 ]]; then
                first_char="${val:0:1}"
                last_char="${val:${#val}-1:1}"
                if [[ "$first_char" == '"' && "$last_char" == '"' ]] \
                    || [[ "$first_char" == "'" && "$last_char" == "'" ]]; then
                    val="${val:1:${#val}-2}"
                else
                    val="${val%%[[:space:]]#*}"
                    val="${val%"${val##*[![:space:]]}"}"
                fi
            else
                val="${val%"${val##*[![:space:]]}"}"
            fi

            case "$key" in
                AIGATEWAY_DEPLOY_PORT) [[ -z "$AIGATEWAY_DEPLOY_PORT" ]] && AIGATEWAY_DEPLOY_PORT="$val" ;;
                DEPLOY_WEBHOOK_SECRET) [[ -z "$DEPLOY_WEBHOOK_SECRET" ]] && DEPLOY_WEBHOOK_SECRET="$val" ;;
                GITHUB_REPO) [[ -z "$GITHUB_REPO" ]] && GITHUB_REPO="$val" ;;
                GITHUB_BRANCH) [[ -z "$GITHUB_BRANCH" ]] && GITHUB_BRANCH="$val" ;;
                GITHUB_CONFIG_PATH) [[ -z "$GITHUB_CONFIG_PATH" ]] && GITHUB_CONFIG_PATH="$val" ;;
                GITHUB_TOKEN) [[ -z "$GITHUB_TOKEN" ]] && GITHUB_TOKEN="$val" ;;
                NAL_REPO_DIR) [[ -z "$NAL_REPO_DIR" ]] && NAL_REPO_DIR="$val" ;;
                AIGATEWAY_SERVICE_DIR) [[ -z "$AIGATEWAY_SERVICE_DIR" ]] && AIGATEWAY_SERVICE_DIR="$val" ;;
                AIGATEWAY_STATE_DIR) [[ -z "$AIGATEWAY_STATE_DIR" ]] && AIGATEWAY_STATE_DIR="$val" ;;
                AIGATEWAY_CONFIG_PATH) [[ -z "$AIGATEWAY_CONFIG_PATH" ]] && AIGATEWAY_CONFIG_PATH="$val" ;;
                REQUIRE_OMLX_CHECK) [[ -z "$REQUIRE_OMLX_CHECK" ]] && REQUIRE_OMLX_CHECK="$val" ;;
                OMLX_API_BASE) [[ -z "$OMLX_API_BASE" ]] && OMLX_API_BASE="$val" ;;
                OMLX_API_KEY) [[ -z "$OMLX_API_KEY" ]] && OMLX_API_KEY="$val" ;;
                OMLX_CHECK_VIA_DOCKER) [[ -z "$OMLX_CHECK_VIA_DOCKER" ]] && OMLX_CHECK_VIA_DOCKER="$val" ;;
                AIGATEWAY_CONTAINER_NAME) [[ -z "$AIGATEWAY_CONTAINER_NAME" ]] && AIGATEWAY_CONTAINER_NAME="$val" ;;
                AIGATEWAY_URL) [[ -z "$AIGATEWAY_URL" ]] && AIGATEWAY_URL="$val" ;;
                AIGATEWAY_API_KEY) [[ -z "$AIGATEWAY_API_KEY" ]] && AIGATEWAY_API_KEY="$val" ;;
                HEALTH_TIMEOUT_SECONDS) [[ -z "$HEALTH_TIMEOUT_SECONDS" ]] && HEALTH_TIMEOUT_SECONDS="$val" ;;
                HEALTH_POLL_INTERVAL_SECONDS) [[ -z "$HEALTH_POLL_INTERVAL_SECONDS" ]] && HEALTH_POLL_INTERVAL_SECONDS="$val" ;;
                REPLAY_WINDOW_SECONDS) [[ -z "$REPLAY_WINDOW_SECONDS" ]] && REPLAY_WINDOW_SECONDS="$val" ;;
                SLACK_WEBHOOK_URL) [[ -z "$SLACK_WEBHOOK_URL" ]] && SLACK_WEBHOOK_URL="$val" ;;
                DOCKER_BIN) [[ -z "$DOCKER_BIN" ]] && DOCKER_BIN="$val" ;;
                *) echo "Warning: ignoring unsupported key '$key' in $ENV_FILE" >&2 ;;
            esac
        done < "$ENV_FILE"
    fi

    AIGATEWAY_DEPLOY_PORT="${AIGATEWAY_DEPLOY_PORT:-$DEFAULT_PORT}"
    NAL_REPO_DIR="$(expand_home_path "${NAL_REPO_DIR:-$REPO_DIR}")"
    AIGATEWAY_STATE_DIR="$(expand_home_path "${AIGATEWAY_STATE_DIR:-$HOME/.local/state/nal-aigateway-deploy}")"
    AIGATEWAY_CONFIG_PATH="$(expand_home_path "${AIGATEWAY_CONFIG_PATH:-$AIGATEWAY_STATE_DIR/active-config.yaml}")"
    if [[ -n "$AIGATEWAY_SERVICE_DIR" ]]; then
        AIGATEWAY_SERVICE_DIR="$(expand_home_path "$AIGATEWAY_SERVICE_DIR")"
    fi
    REQUIRE_OMLX_CHECK="${REQUIRE_OMLX_CHECK:-true}"
}

validate_config() {
    if [[ ! "$AIGATEWAY_DEPLOY_PORT" =~ ^[1-9][0-9]{0,4}$ ]] || (( AIGATEWAY_DEPLOY_PORT > 65535 )); then
        echo "Error: invalid AIGATEWAY_DEPLOY_PORT '$AIGATEWAY_DEPLOY_PORT' (must be 1-65535)." >&2
        exit 1
    fi
    if [[ ${#DEPLOY_WEBHOOK_SECRET} -lt 32 ]]; then
        echo "Error: DEPLOY_WEBHOOK_SECRET must be at least 32 characters. Configure $ENV_FILE." >&2
        exit 1
    fi
    local req_lower
    req_lower="$(printf '%s' "$REQUIRE_OMLX_CHECK" | tr '[:upper:]' '[:lower:]')"
    if [[ "$req_lower" == "true" || "$req_lower" == "1" || "$req_lower" == "yes" || "$req_lower" == "on" ]] \
        && [[ -z "$OMLX_API_BASE" ]]; then
        echo "Error: OMLX_API_BASE is required when REQUIRE_OMLX_CHECK is enabled. Configure $ENV_FILE." >&2
        exit 1
    fi
    if [[ ! -d "$NAL_REPO_DIR" ]]; then
        echo "Error: NAL_REPO_DIR does not exist: $NAL_REPO_DIR" >&2
        exit 1
    fi
    if [[ -d "$AIGATEWAY_CONFIG_PATH" ]]; then
        echo "Error: AIGATEWAY_CONFIG_PATH is a directory ($AIGATEWAY_CONFIG_PATH). Remove it and seed a file." >&2
        exit 1
    fi
}

find_python() {
    if [[ -x "/opt/homebrew/bin/python3" ]]; then
        echo "/opt/homebrew/bin/python3"
    elif command -v python3 >/dev/null 2>&1; then
        command -v python3
    elif [[ -x "/usr/bin/python3" ]]; then
        echo "/usr/bin/python3"
    else
        echo ""
    fi
}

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
    [[ -n "$domain" ]] || domain="$(launchd_loaded_domain)"
    [[ -n "$domain" ]] || return 0
    launchctl print "$domain/$LABEL" 2>/dev/null \
        | awk '/^[[:space:]]*pid = [0-9]+;?$/ { gsub(/;/, "", $3); print $3; exit }' || true
}

pid_is_alive() {
    local pid="${1:-}"
    [[ -n "$pid" && "$pid" =~ ^[0-9]+$ && "$pid" != "0" ]] || return 1
    kill -0 "$pid" 2>/dev/null
}

wait_for_service_unloaded() {
    local timeout="${1:-10}" i=0 attempts=$((timeout * 2))
    while (( i < attempts )); do
        [[ -z "$(launchd_loaded_domain)" ]] && return 0
        sleep 0.5
        i=$((i + 1))
    done
    [[ -z "$(launchd_loaded_domain)" ]]
}

wait_for_pid_exit() {
    local pid="${1:-}" timeout="${2:-10}" i=0 attempts=$((timeout * 2))
    pid_is_alive "$pid" || return 0
    while (( i < attempts )); do
        pid_is_alive "$pid" || return 0
        sleep 0.5
        i=$((i + 1))
    done
    kill -9 "$pid" 2>/dev/null || true
    sleep 0.5
    ! pid_is_alive "$pid"
}

render_plist_to() {
    local dest="$1"
    if [[ "$HOME" =~ [\|\&\<\>] || "$SERVICE_SCRIPT" =~ [\|\&\<\>] || "$NAL_REPO_DIR" =~ [\|\&\<\>] ]]; then
        echo "Error: path contains '|', '&', '<', or '>', which cannot be safely written into the plist." >&2
        return 1
    fi
    sed -e "s|__SERVICE_SCRIPT__|$SERVICE_SCRIPT|g" \
        -e "s|__REPO_DIR__|$NAL_REPO_DIR|g" \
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
    [[ -f "$TARGET_PLIST" && -f "$SOURCE_PLIST" ]] || return 0
    TMP_PLIST="$(mktemp "${TMPDIR:-/tmp}/${LABEL}.plist.XXXXXX")"
    if render_plist_to "$TMP_PLIST" 2>/dev/null; then
        if ! cmp -s "$TMP_PLIST" "$TARGET_PLIST"; then
            echo "Note: $TARGET_PLIST differs from $SOURCE_PLIST. Run './manage-daemon.sh install aigateway-deploy' to update." >&2
        fi
    fi
    rm -f "$TMP_PLIST"
    TMP_PLIST=""
}

launchd_bootstrap() {
    local err_out=""
    if launchctl print "gui/$USER_ID" >/dev/null 2>&1; then
        launchctl enable "gui/$USER_ID/$LABEL" 2>/dev/null || true
        for _ in 1 2 3; do
            if err_out="$(launchctl bootstrap "gui/$USER_ID" "$TARGET_PLIST" 2>&1)"; then
                echo "Service bootstrapped into launchd (gui/$USER_ID)."
                return 0
            fi
            sleep 1
        done
        echo "Warning: launchctl bootstrap gui/$USER_ID failed ($err_out)." >&2
    fi

    if [[ -n "$(launchd_loaded_domain)" ]]; then
        echo "Error: $LABEL is already loaded in $(launchd_loaded_domain); refusing duplicate bootstrap." >&2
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
        echo "Warning: launchctl bootstrap user/$USER_ID failed ($err_out)." >&2
    fi

    if [[ -n "$(launchd_loaded_domain)" ]]; then
        echo "Error: $LABEL is already loaded in $(launchd_loaded_domain); refusing legacy load." >&2
        return 1
    fi

    if launchctl load -w "$TARGET_PLIST" 2>/dev/null; then
        echo "Service loaded via legacy launchctl."
        return 0
    fi
    echo "Error: failed to load $TARGET_PLIST into launchd." >&2
    return 1
}

bootout_all_domains() {
    local d pid found_loaded=false
    local -a tracked_pids=()
    for d in "gui/$USER_ID" "user/$USER_ID"; do
        if launchctl print "$d/$LABEL" >/dev/null 2>&1; then
            found_loaded=true
            pid="$(launchd_pid "$d")"
            if pid_is_alive "$pid"; then
                tracked_pids+=("$pid")
            fi
            launchctl bootout "$d/$LABEL" 2>/dev/null || true
        fi
    done

    if [[ "$found_loaded" == true ]]; then
        wait_for_service_unloaded 10 || true
    elif [[ -f "$TARGET_PLIST" ]]; then
        launchctl unload "$TARGET_PLIST" 2>/dev/null || true
    fi

    if (( ${#tracked_pids[@]} > 0 )); then
        for pid in "${tracked_pids[@]}"; do
            wait_for_pid_exit "$pid" 10 || true
        done
    fi
}

wait_for_started_and_healthy() {
    local old_pid="${1:-}" attempts="${2:-20}" i=0 domain pid code
    while (( i < attempts )); do
        if [[ -n "$old_pid" ]] && pid_is_alive "$old_pid"; then
            sleep 0.5
            i=$((i + 1))
            continue
        fi
        domain="$(launchd_loaded_domain)"
        pid="$(launchd_pid "$domain")"
        if pid_is_alive "$pid" && [[ -z "$old_pid" || "$pid" != "$old_pid" ]]; then
            code="$(curl -s -m 1 -o /dev/null -w '%{http_code}' "http://$HOSTNAME_BIND:$AIGATEWAY_DEPLOY_PORT/health" 2>/dev/null || true)"
            code="${code:-000}"
            if [[ "$code" == "200" ]]; then
                return 0
            fi
        fi
        sleep 0.5
        i=$((i + 1))
    done
    return 1
}

seed_active_config_if_missing() {
    mkdir -p "$(dirname "$AIGATEWAY_CONFIG_PATH")"
    if [[ ! -f "$AIGATEWAY_CONFIG_PATH" ]]; then
        local src_dir="${AIGATEWAY_SERVICE_DIR:-$NAL_REPO_DIR/services/aigateway}"
        if [[ -f "$src_dir/config.yaml" ]]; then
            cp "$src_dir/config.yaml" "$AIGATEWAY_CONFIG_PATH"
            chmod 644 "$AIGATEWAY_CONFIG_PATH"
            echo "Seeded initial active config: $AIGATEWAY_CONFIG_PATH"
        fi
    fi
}

cmd_install() {
    require_non_root
    load_env
    validate_config

    local python_bin
    python_bin="$(find_python)"
    if [[ -z "$python_bin" ]]; then
        echo "Error: python3 executable not found." >&2
        exit 1
    fi

    echo "==> Installing $LABEL LaunchAgent..."
    mkdir -p "$LAUNCH_AGENTS_DIR" "$LOG_DIR" "$AIGATEWAY_STATE_DIR"
    seed_active_config_if_missing

    TMP_PLIST="$(mktemp "${TMPDIR:-/tmp}/${LABEL}.plist.XXXXXX")"
    render_plist_to "$TMP_PLIST"

    local domain domain_count old_pid=""
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count == 1 )) && [[ -n "$domain" && -f "$TARGET_PLIST" ]] && cmp -s "$TMP_PLIST" "$TARGET_PLIST"; then
        rm -f "$TMP_PLIST"
        TMP_PLIST=""
        echo "LaunchAgent plist is already up to date. Restarting via launchd..."
        old_pid="$(launchd_pid "$domain")"
        launchctl kickstart -k "$domain/$LABEL"
    else
        bootout_all_domains
        mv -f "$TMP_PLIST" "$TARGET_PLIST"
        TMP_PLIST=""
        launchd_bootstrap
    fi

    if ! wait_for_started_and_healthy "$old_pid" 20; then
        echo "Error: $LABEL did not become healthy on http://$HOSTNAME_BIND:$AIGATEWAY_DEPLOY_PORT/health." >&2
        cmd_status
        exit 1
    fi
    echo "==> $LABEL installed and running."
    cmd_status
}

cmd_uninstall() {
    require_non_root
    echo "==> Uninstalling $LABEL..."
    bootout_all_domains
    if [[ -f "$TARGET_PLIST" ]]; then
        rm -f "$TARGET_PLIST"
        echo "Removed $TARGET_PLIST"
    fi
    echo "==> $LABEL uninstalled."
}

cmd_start() {
    require_non_root
    load_env
    validate_config
    if [[ ! -f "$TARGET_PLIST" ]]; then
        cmd_install
        return
    fi
    warn_if_plist_drifted
    seed_active_config_if_missing

    local domain domain_count existing_pid=""
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count > 1 )); then
        bootout_all_domains
        domain=""
    fi

    if [[ -n "$domain" ]]; then
        existing_pid="$(launchd_pid "$domain")"
        if pid_is_alive "$existing_pid"; then
            echo "Service is already running (PID: $existing_pid)."
            cmd_status
            return 0
        fi
        launchctl kickstart "$domain/$LABEL"
    else
        launchd_bootstrap
    fi

    if ! wait_for_started_and_healthy "" 20; then
        echo "Error: $LABEL failed health check after start." >&2
        cmd_status
        exit 1
    fi
    cmd_status
}

cmd_stop() {
    require_non_root
    echo "==> Stopping $LABEL..."
    bootout_all_domains
    echo "==> Stop command completed."
}

cmd_restart() {
    require_non_root
    load_env
    validate_config
    if [[ ! -f "$TARGET_PLIST" ]]; then
        cmd_install
        return
    fi
    warn_if_plist_drifted
    seed_active_config_if_missing

    local domain domain_count old_pid=""
    domain="$(launchd_loaded_domain)"
    domain_count="$(launchd_loaded_domain_count)"
    if (( domain_count > 1 )); then
        bootout_all_domains
        launchd_bootstrap
    elif [[ -n "$domain" ]]; then
        old_pid="$(launchd_pid "$domain")"
        launchctl kickstart -k "$domain/$LABEL"
    else
        launchd_bootstrap
    fi

    if ! wait_for_started_and_healthy "$old_pid" 20; then
        echo "Error: $LABEL failed health check after restart." >&2
        cmd_status
        exit 1
    fi
    cmd_status
}

cmd_run() {
    load_env
    validate_config
    local python_bin
    python_bin="$(find_python)"
    if [[ -z "$python_bin" ]]; then
        echo "Error: python3 executable not found." >&2
        exit 1
    fi
    export AIGATEWAY_DEPLOY_PORT DEPLOY_WEBHOOK_SECRET GITHUB_REPO GITHUB_BRANCH GITHUB_CONFIG_PATH
    export GITHUB_TOKEN NAL_REPO_DIR AIGATEWAY_SERVICE_DIR AIGATEWAY_STATE_DIR AIGATEWAY_CONFIG_PATH
    export REQUIRE_OMLX_CHECK OMLX_API_BASE OMLX_API_KEY OMLX_CHECK_VIA_DOCKER AIGATEWAY_CONTAINER_NAME AIGATEWAY_URL
    export AIGATEWAY_API_KEY HEALTH_TIMEOUT_SECONDS HEALTH_POLL_INTERVAL_SECONDS REPLAY_WINDOW_SECONDS
    export SLACK_WEBHOOK_URL DOCKER_BIN
    exec "$python_bin" "$SERVER_SCRIPT"
}

cmd_status() {
    load_env
    echo "--------------------------------------------------"
    echo "Service: $LABEL (LaunchAgent)"
    local domain pid code
    domain="$(launchd_loaded_domain)"
    pid="$(launchd_pid "$domain")"
    if [[ -n "$domain" ]] && pid_is_alive "$pid"; then
        echo "Status:  RUNNING (PID: $pid, $domain)"
    else
        echo "Status:  STOPPED"
    fi
    code="$(curl -s -m 2 -o /dev/null -w '%{http_code}' "http://$HOSTNAME_BIND:$AIGATEWAY_DEPLOY_PORT/health" 2>/dev/null || true)"
    code="${code:-000}"
    if [[ "$code" == "200" ]]; then
        echo "Health:  http://$HOSTNAME_BIND:$AIGATEWAY_DEPLOY_PORT/health OK (HTTP 200)"
    else
        echo "Health:  http://$HOSTNAME_BIND:$AIGATEWAY_DEPLOY_PORT/health UNREACHABLE (HTTP $code)"
    fi
    echo "Config:  $AIGATEWAY_CONFIG_PATH"
    local env_state="missing"
    [[ -f "$ENV_FILE" ]] && env_state="present"
    echo "Env:     $ENV_FILE ($env_state)"
    echo "Logs:    $LOG_OUT"
    echo "         $LOG_ERR"
    echo "--------------------------------------------------"
}

cmd_logs() {
    mkdir -p "$LOG_DIR"
    touch "$LOG_OUT" "$LOG_ERR"
    tail -n 50 -f "$LOG_OUT" "$LOG_ERR"
}

case "${1:-status}" in
    install) cmd_install ;;
    uninstall) cmd_uninstall ;;
    start) cmd_start ;;
    stop) cmd_stop ;;
    restart) cmd_restart ;;
    status) cmd_status ;;
    logs) cmd_logs ;;
    _run) cmd_run ;;
    help|--help|-h) usage ;;
    *)
        echo "Unknown command: $1" >&2
        usage >&2
        exit 1
        ;;
esac
