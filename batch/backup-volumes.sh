#!/bin/bash
set -eo pipefail

usage() {
    cat <<EOF
Usage: $(basename "$0") [volume...]

Back up docker volumes to a remote/cloud destination via rclone.

  - No arguments: back up every named (non-anonymous) volume on this host,
    except any listed in \$NAL_BACKUP_EXCLUDE (space-separated volume names).
  - One or more volume names: back up only those volumes.

Requires:
  - rclone installed and configured (see: rclone config)
  - NAL_BACKUP_REMOTE set to an rclone remote:path, e.g. "b2:my-bucket/nal"

Each volume is archived as a gzip tarball in a temporary file, checked
with gzip -t, uploaded to \$NAL_BACKUP_REMOTE/<volume>_<timestamp>.tar.gz,
and verified by remote size (rclone size). A volume only counts as backed
up when all steps pass.

  --dry-run       List the volumes that would be backed up and exit.
EOF
}

DRY_RUN=0
if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
    usage
    exit 0
fi
if [[ "${1:-}" == "--dry-run" ]]; then
    DRY_RUN=1
    shift
fi

if ! command -v docker &>/dev/null; then
    echo "Error: docker command is not available." >&2
    exit 1
fi
if ! command -v rclone &>/dev/null; then
    echo "Error: rclone command is not available. Install it and run 'rclone config' first." >&2
    exit 1
fi
if [[ -z "${NAL_BACKUP_REMOTE:-}" ]]; then
    echo "Error: NAL_BACKUP_REMOTE is not set (expected an rclone remote:path)." >&2
    exit 1
fi

is_anonymous_volume() {
    [[ "$1" =~ ^[0-9a-f]{64}$ ]]
}

is_excluded() {
    local name="$1" excluded
    for excluded in ${NAL_BACKUP_EXCLUDE:-}; do
        [[ "$name" == "$excluded" ]] && return 0
    done
    return 1
}

targets=()
if [[ $# -gt 0 ]]; then
    targets=("$@")
else
    while IFS= read -r name; do
        is_anonymous_volume "$name" && continue
        is_excluded "$name" && continue
        targets+=("$name")
    done < <(docker volume ls -q | sort)
fi

if [[ ${#targets[@]} -eq 0 ]]; then
    echo "No volumes to back up." >&2
    exit 0
fi

if [[ "$DRY_RUN" == "1" ]]; then
    for name in "${targets[@]}"; do
        if docker volume inspect "$name" &>/dev/null; then
            echo "$name"
        else
            echo "Error: volume '$name' does not exist, skipping." >&2
        fi
    done
    exit 0
fi

timestamp="$(date +%Y%m%d-%H%M%S)"
failures=0
for name in "${targets[@]}"; do
    if ! docker volume inspect "$name" &>/dev/null; then
        echo "Error: volume '$name' does not exist, skipping." >&2
        failures=$((failures + 1))
        continue
    fi
    dest="${NAL_BACKUP_REMOTE%/}/${name}_${timestamp}.tar.gz"
    echo "==> backing up $name -> $dest"
    local_dir="$(mktemp -d)"
    archive="${local_dir}/${name}_${timestamp}.tar.gz"
    # Archive to the temp file, then count bytes. `set -e` alone would exit
    # on a failed tar before the failure counter; the `if !` form keeps the
    # per-volume failure handling and the final exit status.
    if ! docker run --rm -v "${name}:/volume:ro" alpine \
        tar czf - -C /volume . > "$archive"; then
        echo "Error: $name archive command failed; nothing uploaded." >&2
        rm -rf "$local_dir"
        failures=$((failures + 1))
        continue
    fi
    streamed=$(wc -c < "$archive" | tr -d '[:space:]')
    if [[ -z "$streamed" || "$streamed" -eq 0 ]]; then
        echo "Error: $name produced no bytes; nothing uploaded." >&2
        rm -rf "$local_dir"
        failures=$((failures + 1))
        continue
    fi
    if ! gzip -t "$archive"; then
        echo "Error: $name archive failed integrity check; nothing uploaded." >&2
        rm -rf "$local_dir"
        failures=$((failures + 1))
        continue
    fi
    rclone copyto "$archive" "$dest"
    remote_size=$(rclone size --json "$dest" | sed -n 's/.*"bytes":[[:space:]]*\([0-9][0-9]*\).*/\1/p')
    if [[ "$remote_size" != "$streamed" ]]; then
        echo "Error: $dest is ${remote_size:-unknown} bytes on the remote, expected $streamed." >&2
        failures=$((failures + 1))
    else
        echo "==> verified $dest ($remote_size bytes)"
    fi
    rm -rf "$local_dir"
done

if [[ "$failures" -gt 0 ]]; then
    echo "Error: $failures volume backup(s) failed." >&2
    exit 1
fi
