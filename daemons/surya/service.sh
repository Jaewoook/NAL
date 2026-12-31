#!/bin/bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
label=ai.surya.server
domain="gui/$(id -u)"
target="$domain/$label"
legacy_plist="$HOME/Library/LaunchAgents/$label.plist"
data_dir="${SURYA_DATA_DIR:-$HOME/.local/share/nal-surya}"
plist="$data_dir/$label.plist"
log_dir="$HOME/Library/Logs/surya"
python="$data_dir/venv/bin/python"
cache_dir="$data_dir/huggingface"
port=8768
owner="$data_dir/.marker-runner-owned"

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

is_loaded() {
    launchctl print "$target" >/dev/null 2>&1
}

stop() {
    if ! is_loaded; then
        return
    fi
    launchctl bootout "$target"
    local attempt
    for ((attempt = 0; attempt < 50; attempt++)); do
        if ! is_loaded; then
            return
        fi
        sleep 0.2
    done
    fail 'Surya is still shutting down. Check status before starting it again.'
}

start() {
    [[ -f "$plist" ]] || fail 'Install Surya with ./manage-daemon.sh install surya first.'
    if ! is_loaded; then
        if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
            fail "TCP port $port is already in use."
        fi
        launchctl enable "$target"
        launchctl bootstrap "$domain" "$plist"
    fi
    printf 'Surya is registered with launchd. Check status for model readiness.\n'
}

restart() {
    if is_loaded; then
        launchctl kickstart -k "$target"
    else
        start
    fi
}

install_service() (
    launchctl print "$domain" >/dev/null 2>&1 || fail 'Install from the macOS user session on Atlas.'
    command -v uv >/dev/null 2>&1 || fail 'Install uv (brew install uv) and make it available on PATH.'
    [[ "$data_dir" = /* ]] || fail 'SURYA_DATA_DIR must be an absolute path.'
    mkdir -p "$data_dir" "$log_dir" "$(dirname "$plist")"

    if [[ ! -x "$python" ]]; then
        uv venv --python 3.12 "$data_dir/venv"
    fi
    uv pip install --python "$python" -r "$script_dir/requirements.txt"

    local model staged
    model="$(HF_HOME="$cache_dir" "$python" - <<'PY'
from huggingface_hub import snapshot_download

print(snapshot_download(
    "kltng/surya-ocr-2.5-mlx-8bit",
    revision="0b0c4457ebca2c4bf499c18e1cc611189ea5e095",
))
PY
)"

    staged="$(mktemp "$(dirname "$plist")/.$label.XXXXXX")"
    trap 'rm -f "$staged"' EXIT
    "$python" - "$script_dir/$label.plist" "$staged" "$model" "$cache_dir" "$log_dir" <<'PY'
import plistlib
from pathlib import Path
import sys

template, staged, model, cache, logs = sys.argv[1:]
with open(template, "rb") as file:
    config = plistlib.load(file)
config["ProgramArguments"][0] = sys.executable
config["ProgramArguments"][-1] = model
config["EnvironmentVariables"]["HF_HOME"] = cache
config["StandardOutPath"] = str(Path(logs) / "surya.log")
config["StandardErrorPath"] = str(Path(logs) / "surya.err.log")
with open(staged, "wb") as file:
    plistlib.dump(config, file)
PY
    plutil -lint "$staged" >/dev/null

    stop
    rm -f "$owner"
    mv -f "$staged" "$plist"
    if [[ -f "$legacy_plist" ]]; then
        mv -f "$legacy_plist" "$data_dir/$label.previous.plist"
    fi
    printf 'Installed the on-demand Surya service. The Marker runner starts it when needed.\n'
)

status() {
    if ! is_loaded; then
        if [[ -f "$plist" ]]; then
            printf 'Surya is stopped.\n'
        else
            printf 'Surya is not installed for this user.\n'
        fi
        return
    fi

    launchctl print "$target" | awk '/^[[:space:]]+(state|pid) = / { print }'
    local health installed_python
    if health="$(curl --noproxy '*' -fsS --max-time 2 "http://127.0.0.1:$port/health" 2>/dev/null)"; then
        installed_python="$(plutil -extract ProgramArguments.0 raw -o - "$plist")"
        printf '%s' "$health" | "$installed_python" -c 'import json, sys; model=json.load(sys.stdin).get("loaded_model"); print(f"Loaded model: {model}" if model else "Server is up. No model is loaded.")'
    else
        printf 'Surya is waiting for HTTP readiness at http://127.0.0.1:%s.\n' "$port"
    fi
    printf 'Logs: %s\n' "$log_dir"
}

case "${1:-status}" in
    help|-h|--help)
        printf 'Usage: %s <install|uninstall|start|stop|restart|status|logs>\n' "$(basename "$0")"
        exit 0
        ;;
esac

[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || fail 'Surya MLX requires Apple Silicon macOS.'

case "${1:-status}" in
    runner-start)
        if ! is_loaded; then
            start
            touch "$owner"
        fi
        ;;
    runner-stop)
        if [[ -f "$owner" ]]; then
            stop
            rm -f "$owner"
        fi
        ;;
    install) install_service ;;
    uninstall) stop; rm -f "$owner" "$plist" "$legacy_plist" ;;
    start) rm -f "$owner"; start ;;
    stop) stop; rm -f "$owner" ;;
    restart) rm -f "$owner"; restart ;;
    status) status ;;
    logs) exec tail -n 50 -f "$log_dir/surya.log" "$log_dir/surya.err.log" ;;
    *) fail 'Unknown action. Run service.sh --help.' ;;
esac
