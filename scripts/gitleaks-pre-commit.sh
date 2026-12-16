#!/bin/sh
set -eu

if ! command -v gitleaks >/dev/null 2>&1; then
  cat >&2 <<'EOF'
gitleaks is required to run the pre-commit secret scan, but it was not found in PATH.

Install gitleaks:
  macOS (Homebrew): brew install gitleaks
  Other platforms:  https://github.com/gitleaks/gitleaks#installing

To bypass in an emergency only: git commit --no-verify
EOF
  exit 1
fi

repo_root=$(git rev-parse --show-toplevel)
exec gitleaks git --pre-commit --staged --redact --no-banner --verbose "$repo_root"
