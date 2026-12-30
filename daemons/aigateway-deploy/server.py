#!/usr/bin/env python3
"""Signed webhook receiver on Axis for automated AI Gateway config.yaml deploys.

Security model:
- Listens on loopback (127.0.0.1) only; external ingress arrives via
  Cloudflare Tunnel -> Nginx Proxy Manager (or cloudflared -> host.internal).
- Authenticates POST /deploy and GET /deploy/<job_id> using HMAC-SHA256 over
  "<METHOD>\\n<PATH>\\n<timestamp>.<nonce>.<body>" with bounded timestamp skew
  and nonce replay protection.
- Runs deployments asynchronously (POST /deploy returns 202 Accepted with a
  job_id, polled via signed GET /deploy/<job_id>) so every HTTP request stays
  well under Cloudflare's 100-second origin timeout even during a full health
  timeout + automatic rollback.
- Never accepts config content from the request body: verifies that the
  requested commit belongs to the configured branch on GitHub and fetches
  services/aigateway/config.yaml directly from GitHub by immutable commit SHA.
- Validates YAML syntax, schema, public_model_groups consistency, and live
  Atlas oMLX /v1/models membership BEFORE touching the running container.
- Applies config atomically to an isolated runtime path outside ~/repos/NAL,
  recreates the aigateway container, verifies /health/liveliness,
  /health/readiness, and optional /v1/models, and automatically rolls back to
  the last known-good config on failure with Slack notifications.
"""

from __future__ import annotations

import collections
import dataclasses
import hashlib
import hmac
import importlib.machinery
import importlib.util
import json
import logging
import os
import re
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable

LOGGER = logging.getLogger("aigateway-deploy")

MAX_BODY_BYTES = 16 * 1024
MAX_CONFIG_BYTES = 1024 * 1024
MIN_SECRET_LENGTH = 32
MAX_NONCE_CACHE = 10_000
MAX_JOB_HISTORY = 50
SHA40_RE = re.compile(r"^[0-9a-f]{40}$")
JOB_ID_RE = re.compile(r"^[0-9a-f]{32}$")
TIMESTAMP_RE = re.compile(r"^[0-9]{10,12}$")
NONCE_RE = re.compile(r"^[A-Za-z0-9._-]{8,128}$")
SIGNATURE_RE = re.compile(r"^sha256=([0-9a-f]{64})$")
SENSITIVE_LOG_RE = re.compile(
    r"(?i)(authorization:\s*bearer\s+[^\s\"']+|x-api-key:\s*[^\s\"']+|sk-[A-Za-z0-9_-]{8,}|postgresql://[^\s\"']+|postgres://[^\s\"']+)"
)
OMLX_DOCKER_MODES = {"auto", "always", "never"}
DOCKER_OMLX_FETCH_SCRIPT = (
    "import json, sys, urllib.request; "
    "cfg = json.load(sys.stdin); "
    "url = cfg['url']; "
    "key = cfg.get('api_key', ''); "
    "hdrs = {'Accept': 'application/json'}; "
    "hdrs.update({'Authorization': 'Bearer ' + key} if key else {}); "
    "req = urllib.request.Request(url, headers=hdrs, method='GET'); "
    "resp = urllib.request.urlopen(req, timeout=10); "
    "code = getattr(resp, 'status', 200); "
    "code == 200 or sys.exit(f'unexpected HTTP {code}'); "
    "payload = json.loads(resp.read(1024 * 1024).decode('utf-8', errors='replace')); "
    "resp.close(); "
    "data = payload.get('data') if isinstance(payload, dict) else None; "
    "isinstance(data, list) or sys.exit('oMLX response missing data list'); "
    "print(json.dumps(sorted({item['id'].strip() for item in data if isinstance(item, dict) and isinstance(item.get('id'), str) and item['id'].strip()})))"
)


def is_local_network_block_error(message: str) -> bool:
    """Detect macOS 15+ LaunchAgent Local Network privacy blocks (Errno 65/51/1)."""
    lowered = message.lower()
    if re.search(r"\berrno (?:1|51|65)\b", lowered):
        return True
    return any(
        needle in lowered
        for needle in (
            "no route to host",
            "ehostunreach",
            "host is unreachable",
            "network is unreachable",
            "operation not permitted",
        )
    )


def _is_container_unavailable_error(message: str) -> bool:
    lowered = message.lower()
    return any(
        needle in lowered
        for needle in ("is not running", "no such container", "is restarting", "is paused")
    )


@dataclasses.dataclass(frozen=True)
class DeployConfig:
    listen_host: str
    listen_port: int
    webhook_secret: str
    github_repo: str
    github_branch: str
    github_config_path: str
    github_token: str
    repo_dir: Path
    service_dir: Path
    validator_script: Path
    state_dir: Path
    active_config_path: Path
    container_name: str
    aigateway_url: str
    aigateway_api_key: str
    omlx_api_base: str
    omlx_api_key: str
    require_omlx_check: bool
    omlx_check_via_docker: str
    health_timeout_seconds: int
    health_poll_interval_seconds: float
    replay_window_seconds: int
    slack_webhook_url: str
    docker_bin: str

    @classmethod
    def from_env(cls, env: dict[str, str] | None = None) -> "DeployConfig":
        source = os.environ if env is None else env
        default_repo = Path(__file__).resolve().parents[2]
        repo_dir = Path(source.get("NAL_REPO_DIR") or str(default_repo)).expanduser().resolve()
        service_dir = Path(
            source.get("AIGATEWAY_SERVICE_DIR") or str(repo_dir / "services" / "aigateway")
        ).expanduser().resolve()
        validator_script = Path(
            source.get("AIGATEWAY_VALIDATOR_SCRIPT")
            or str(service_dir / "scripts" / "validate-config.py")
        ).expanduser().resolve()
        state_dir = Path(
            source.get("AIGATEWAY_STATE_DIR")
            or str(Path.home() / ".local" / "state" / "nal-aigateway-deploy")
        ).expanduser().resolve()
        active_config_path = Path(
            source.get("AIGATEWAY_CONFIG_PATH") or str(state_dir / "active-config.yaml")
        ).expanduser().resolve()

        port_raw = (source.get("AIGATEWAY_DEPLOY_PORT") or "").strip() or "18420"
        try:
            listen_port = int(port_raw)
        except ValueError as exc:
            raise ValueError(f"Invalid AIGATEWAY_DEPLOY_PORT: {port_raw!r}") from exc
        if not (1 <= listen_port <= 65535):
            raise ValueError(f"AIGATEWAY_DEPLOY_PORT must be in 1..65535, got {listen_port}")

        webhook_secret = (source.get("DEPLOY_WEBHOOK_SECRET") or "").strip()
        if len(webhook_secret) < MIN_SECRET_LENGTH:
            raise ValueError(
                f"DEPLOY_WEBHOOK_SECRET must be at least {MIN_SECRET_LENGTH} characters"
            )

        github_repo = (source.get("GITHUB_REPO") or "Jaewoook/NAL").strip()
        if not re.match(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", github_repo):
            raise ValueError(f"Invalid GITHUB_REPO: {github_repo!r}")

        github_branch = (source.get("GITHUB_BRANCH") or "main").strip()
        if not github_branch or " " in github_branch:
            raise ValueError(f"Invalid GITHUB_BRANCH: {github_branch!r}")

        github_config_path = (
            source.get("GITHUB_CONFIG_PATH") or "services/aigateway/config.yaml"
        ).strip().lstrip("/")
        if not github_config_path or ".." in Path(github_config_path).parts:
            raise ValueError(f"Invalid GITHUB_CONFIG_PATH: {github_config_path!r}")

        omlx_api_base = (source.get("OMLX_API_BASE") or "").strip()
        require_omlx_raw = (source.get("REQUIRE_OMLX_CHECK") or "true").strip().lower()
        require_omlx_check = require_omlx_raw in {"1", "true", "yes", "on"}
        if require_omlx_check and not omlx_api_base:
            raise ValueError(
                "OMLX_API_BASE is required when REQUIRE_OMLX_CHECK is enabled "
                "(e.g. http://192.168.0.4:8000/v1)"
            )

        omlx_via_docker = ((source.get("OMLX_CHECK_VIA_DOCKER") or "").strip() or "auto").lower()
        if omlx_via_docker not in OMLX_DOCKER_MODES:
            raise ValueError(
                f"Invalid OMLX_CHECK_VIA_DOCKER {omlx_via_docker!r}; expected one of {sorted(OMLX_DOCKER_MODES)}"
            )

        health_timeout = int((source.get("HEALTH_TIMEOUT_SECONDS") or "").strip() or "90")
        health_poll = float((source.get("HEALTH_POLL_INTERVAL_SECONDS") or "").strip() or "2")
        replay_window = int((source.get("REPLAY_WINDOW_SECONDS") or "").strip() or "300")
        if health_timeout < 5:
            raise ValueError("HEALTH_TIMEOUT_SECONDS must be >= 5")
        if health_poll <= 0:
            raise ValueError("HEALTH_POLL_INTERVAL_SECONDS must be > 0")
        if replay_window < 30:
            raise ValueError("REPLAY_WINDOW_SECONDS must be >= 30")

        docker_bin = (source.get("DOCKER_BIN") or "").strip() or (
            shutil.which("docker") or "/opt/homebrew/bin/docker"
        )

        return cls(
            listen_host="127.0.0.1",
            listen_port=listen_port,
            webhook_secret=webhook_secret,
            github_repo=github_repo,
            github_branch=github_branch,
            github_config_path=github_config_path,
            github_token=(source.get("GITHUB_TOKEN") or "").strip(),
            repo_dir=repo_dir,
            service_dir=service_dir,
            validator_script=validator_script,
            state_dir=state_dir,
            active_config_path=active_config_path,
            container_name=(source.get("AIGATEWAY_CONTAINER_NAME") or "aigateway").strip(),
            aigateway_url=(source.get("AIGATEWAY_URL") or "http://127.0.0.1:4000").strip().rstrip("/"),
            aigateway_api_key=(source.get("AIGATEWAY_API_KEY") or "").strip(),
            omlx_api_base=omlx_api_base,
            omlx_api_key=(source.get("OMLX_API_KEY") or "omlx-local").strip(),
            require_omlx_check=require_omlx_check,
            omlx_check_via_docker=omlx_via_docker,
            health_timeout_seconds=health_timeout,
            health_poll_interval_seconds=health_poll,
            replay_window_seconds=replay_window,
            slack_webhook_url=(source.get("SLACK_WEBHOOK_URL") or "").strip(),
            docker_bin=docker_bin,
        )


def compute_signature(
    secret: str,
    method: str,
    path: str,
    timestamp: str,
    nonce: str,
    raw_body: bytes,
) -> str:
    """Compute sha256=<hex> HMAC over '<METHOD>\\n<PATH>\\n<timestamp>.<nonce>.<body>'."""
    signing_input = (
        f"{method.upper()}\n{path}\n{timestamp}.{nonce}.".encode("utf-8") + raw_body
    )
    digest = hmac.new(secret.encode("utf-8"), signing_input, hashlib.sha256).hexdigest()
    return f"sha256={digest}"


class ReplayGuard:
    """Thread-safe nonce replay cache with timestamp skew enforcement."""

    def __init__(self, window_seconds: int = 300, max_entries: int = MAX_NONCE_CACHE) -> None:
        self._window = window_seconds
        self._max_entries = max_entries
        self._seen: collections.OrderedDict[str, float] = collections.OrderedDict()
        self._lock = threading.Lock()

    def verify_and_record(
        self,
        *,
        secret: str,
        method: str,
        path: str,
        timestamp_header: str,
        nonce_header: str,
        signature_header: str,
        raw_body: bytes,
        now: float | None = None,
    ) -> tuple[bool, str]:
        current = time.time() if now is None else now
        if not timestamp_header or not nonce_header or not signature_header:
            return False, "Missing required authentication headers"

        ts_str = timestamp_header.strip()
        if not TIMESTAMP_RE.match(ts_str):
            return False, "Invalid X-Deploy-Timestamp header"
        ts = int(ts_str)

        if abs(current - ts) > self._window:
            return False, "Request timestamp outside allowed replay window"

        nonce = nonce_header.strip()
        if not NONCE_RE.match(nonce):
            return False, "Invalid X-Deploy-Nonce header"

        sig = signature_header.strip()
        if not SIGNATURE_RE.match(sig):
            return False, "Invalid X-Deploy-Signature format"

        expected = compute_signature(secret, method, path, ts_str, nonce, raw_body)
        if not hmac.compare_digest(expected, sig):
            return False, "Signature verification failed"

        with self._lock:
            cutoff = current - self._window
            while self._seen:
                oldest_key, oldest_ts = next(iter(self._seen.items()))
                if oldest_ts < cutoff:
                    self._seen.popitem(last=False)
                else:
                    break
            if nonce in self._seen:
                return False, "Duplicate nonce (replay rejected)"
            self._seen[nonce] = current
            while len(self._seen) > self._max_entries:
                self._seen.popitem(last=False)

        return True, "ok"


def load_validator(script_path: Path) -> Any:
    """Dynamically load services/aigateway/scripts/validate-config.py."""
    if not script_path.is_file():
        raise RuntimeError(f"Validator script not found: {script_path}")
    module_name = "aigateway_validate_config"
    loader = importlib.machinery.SourceFileLoader(module_name, str(script_path))
    spec = importlib.util.spec_from_loader(module_name, loader)
    if spec is None:
        raise RuntimeError(f"Unable to build module spec for {script_path}")
    module = importlib.util.module_from_spec(spec)
    sys.modules[module_name] = module
    try:
        loader.exec_module(module)
    except BaseException:
        sys.modules.pop(module_name, None)
        raise
    return module


def redact_text(text: str) -> str:
    """Redact potential bearer tokens, API keys, or DB URLs from log excerpts."""
    return SENSITIVE_LOG_RE.sub("<redacted>", text)


def slack_escape(text: str) -> str:
    """Escape Slack mrkdwn control characters in untrusted or dynamic strings."""
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def diff_models(
    old_models: list[dict[str, Any]], new_models: list[dict[str, Any]]
) -> dict[str, list[str]]:
    """Compute added, removed, and updated model names between configs."""
    old_map = {m["model_name"]: m for m in old_models if m.get("model_name")}
    new_map = {m["model_name"]: m for m in new_models if m.get("model_name")}

    added = sorted(set(new_map) - set(old_map))
    removed = sorted(set(old_map) - set(new_map))
    updated = sorted(
        name
        for name in (set(old_map) & set(new_map))
        if old_map[name].get("upstream_model") != new_map[name].get("upstream_model")
        or old_map[name].get("api_base") != new_map[name].get("api_base")
    )
    return {"added": added, "removed": removed, "updated": updated}


def atomic_write_bytes(target_path: Path, content: bytes, mode: int = 0o644) -> None:
    """Write bytes atomically into target_path using a sibling temp file."""
    if target_path.is_dir():
        raise IsADirectoryError(
            f"Target config path {target_path} is a directory (remove it and seed a config file)"
        )
    target_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{target_path.name}.", dir=str(target_path.parent))
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(content)
            fh.flush()
            os.fsync(fh.fileno())
        os.chmod(tmp_path, mode)
        os.replace(tmp_path, target_path)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise


class GitHubFetcher:
    """Verify commit membership on main and fetch config.yaml by immutable SHA."""

    def __init__(self, repo: str, branch: str, config_path: str, token: str = "") -> None:
        self.repo = repo
        self.branch = branch
        self.config_path = config_path
        self.token = token

    def _headers(self, accept: str = "application/vnd.github+json") -> dict[str, str]:
        headers = {
            "Accept": accept,
            "User-Agent": "nal-aigateway-deploy/1.0",
        }
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"
        return headers

    def _get_json(self, url: str, timeout: float = 15.0) -> tuple[int, dict[str, Any]]:
        req = urllib.request.Request(url, headers=self._headers(), method="GET")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                status = getattr(resp, "status", 200)
                raw = resp.read(MAX_CONFIG_BYTES).decode("utf-8", errors="replace")
        except urllib.error.HTTPError as exc:
            if exc.code == 404:
                return 404, {}
            raise RuntimeError(f"GitHub API {url} returned HTTP {exc.code}: {exc.reason}") from exc
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            raise RuntimeError(f"Failed to contact GitHub API {url}: {exc}") from exc
        try:
            data = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"GitHub API {url} returned invalid JSON: {exc}") from exc
        if not isinstance(data, dict):
            raise RuntimeError(f"GitHub API {url} returned unexpected JSON type")
        return status, data

    def resolve_verified_branch_sha(self, requested_sha: str) -> str:
        """Verify requested_sha is on self.branch and return the current branch HEAD SHA."""
        head_url = f"https://api.github.com/repos/{self.repo}/commits/{self.branch}"
        head_code, head_data = self._get_json(head_url)
        if head_code == 404:
            raise RuntimeError(f"Branch {self.branch!r} not found in {self.repo}")
        head_sha = str(head_data.get("sha") or "").strip().lower()
        if not SHA40_RE.match(head_sha):
            raise RuntimeError(f"GitHub returned invalid HEAD SHA for {self.branch}: {head_sha!r}")

        if requested_sha == head_sha:
            return head_sha

        compare_url = (
            f"https://api.github.com/repos/{self.repo}/compare/{requested_sha}...{head_sha}"
        )
        compare_code, compare_data = self._get_json(compare_url)
        if compare_code == 404:
            raise PermissionError(
                f"Requested commit {requested_sha[:12]} was not found on {self.repo} ({self.branch})"
            )
        status = str(compare_data.get("status") or "")
        if status in {"identical", "ahead"}:
            return head_sha

        raise PermissionError(
            f"Requested commit {requested_sha[:12]} is not on {self.branch} "
            f"(HEAD is {head_sha[:12]}, compare status: {status!r})"
        )

    def fetch_config_at_sha(self, sha: str) -> bytes:
        """Fetch raw config.yaml bytes at an exact 40-char commit SHA."""
        if not SHA40_RE.match(sha):
            raise ValueError(f"Invalid commit SHA: {sha!r}")
        raw_url = f"https://raw.githubusercontent.com/{self.repo}/{sha}/{self.config_path}"
        req = urllib.request.Request(
            raw_url,
            headers=self._headers(accept="text/plain"),
            method="GET",
        )
        try:
            with urllib.request.urlopen(req, timeout=15.0) as resp:
                data = resp.read(MAX_CONFIG_BYTES + 1)
        except urllib.error.HTTPError as exc:
            raise RuntimeError(
                f"Failed to fetch {self.config_path} at {sha[:12]}: HTTP {exc.code}"
            ) from exc
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            raise RuntimeError(f"Failed to fetch {self.config_path} at {sha[:12]}: {exc}") from exc

        if len(data) > MAX_CONFIG_BYTES:
            raise RuntimeError(f"Fetched {self.config_path} exceeds {MAX_CONFIG_BYTES} bytes")
        if not data:
            raise RuntimeError(f"Fetched {self.config_path} at {sha[:12]} is empty")
        return data


class SlackNotifier:
    """Optional incoming-webhook Slack notifier for deploy outcomes."""

    def __init__(self, webhook_url: str) -> None:
        self.webhook_url = webhook_url.strip()

    def send(self, text: str) -> bool:
        if not self.webhook_url:
            return False
        payload = json.dumps({"text": text}).encode("utf-8")
        req = urllib.request.Request(
            self.webhook_url,
            data=payload,
            headers={"Content-Type": "application/json", "User-Agent": "nal-aigateway-deploy/1.0"},
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=10.0) as resp:
                return 200 <= getattr(resp, "status", 200) < 300
        except Exception as exc:  # noqa: BLE001
            LOGGER.warning("Failed to send Slack notification: %s", exc)
            return False


class DeployManager:
    """Orchestrates validated AI Gateway config updates with automatic rollback."""

    def __init__(
        self,
        config: DeployConfig,
        *,
        fetcher: GitHubFetcher | None = None,
        notifier: SlackNotifier | None = None,
        validator_module: Any = None,
        clock: Any = time,
    ) -> None:
        self.config = config
        self.fetcher = fetcher or GitHubFetcher(
            config.github_repo,
            config.github_branch,
            config.github_config_path,
            config.github_token,
        )
        self.notifier = notifier or SlackNotifier(config.slack_webhook_url)
        self.validator = validator_module or load_validator(config.validator_script)
        self.clock = clock
        self._deploy_lock = threading.Lock()
        self.previous_config_path = config.state_dir / "previous-config.yaml"
        self.state_file_path = config.state_dir / "state.json"

    def _run_docker(
        self,
        args: list[str],
        *,
        env_extra: dict[str, str] | None = None,
        stdin_text: str | None = None,
        timeout: int = 60,
    ) -> subprocess.CompletedProcess[str]:
        env = os.environ.copy()
        if env_extra:
            env.update(env_extra)
        cmd = [self.config.docker_bin, *args]
        try:
            return subprocess.run(
                cmd,
                cwd=str(self.config.service_dir),
                env=env,
                input=stdin_text,
                text=True,
                capture_output=True,
                timeout=timeout,
                check=False,
            )
        except subprocess.TimeoutExpired:
            return subprocess.CompletedProcess(
                args=cmd,
                returncode=124,
                stdout="",
                stderr=f"docker command timed out after {timeout}s",
            )
        except OSError as exc:
            return subprocess.CompletedProcess(
                args=cmd,
                returncode=127,
                stdout="",
                stderr=f"failed to execute docker binary {self.config.docker_bin!r}: {exc}",
            )

    def recreate_gateway(self) -> tuple[bool, str]:
        """Recreate the aigateway container using the managed active config path."""
        proc = self._run_docker(
            [
                "compose",
                "--project-directory",
                str(self.config.service_dir),
                "up",
                "-d",
                "--force-recreate",
                "aigateway",
            ],
            env_extra={"AIGATEWAY_CONFIG_PATH": str(self.config.active_config_path)},
            timeout=90,
        )
        if proc.returncode != 0:
            detail = redact_text((proc.stderr or proc.stdout).strip())
            return False, f"docker compose recreate failed (exit {proc.returncode}): {detail}"
        return True, "recreated"

    def get_container_state(self) -> tuple[str, int]:
        proc = self._run_docker(
            [
                "inspect",
                "--format",
                "{{.State.Status}} {{.RestartCount}}",
                self.config.container_name,
            ],
            timeout=10,
        )
        if proc.returncode != 0:
            return "unknown", 0
        parts = proc.stdout.strip().split()
        status = parts[0] if parts else "unknown"
        restarts = int(parts[1]) if len(parts) > 1 and parts[1].isdigit() else 0
        return status, restarts

    def get_mounted_config_source(self) -> str:
        """Return the host source path mounted at /app/config.yaml inside aigateway."""
        proc = self._run_docker(
            [
                "inspect",
                "--format",
                '{{range .Mounts}}{{if eq .Destination "/app/config.yaml"}}{{.Source}}{{end}}{{end}}',
                self.config.container_name,
            ],
            timeout=10,
        )
        if proc.returncode != 0:
            return ""
        return proc.stdout.strip()

    def get_container_logs_tail(self, lines: int = 30) -> str:
        proc = self._run_docker(
            ["logs", "--tail", str(lines), self.config.container_name],
            timeout=10,
        )
        combined = (proc.stderr or "") + ("\n" + proc.stdout if proc.stdout else "")
        return redact_text(combined.strip())[-2000:]

    def _fetch_omlx_models_via_docker(self, omlx_url: str, api_key: str) -> list[str]:
        """Query Atlas oMLX /v1/models from the Docker/OrbStack network.

        Passes URL and API key over stdin (never in process argv) to `docker exec -i`
        against the running aigateway container; if that container is stopped or
        missing, falls back to a one-shot `docker compose run --rm --no-deps -T`
        so recovery PRs still work even when aigateway is down.
        """
        endpoint = self.validator.normalize_omlx_models_url(omlx_url)
        stdin_payload = json.dumps({"url": endpoint, "api_key": api_key})
        proc = self._run_docker(
            [
                "exec",
                "-i",
                self.config.container_name,
                "python3",
                "-c",
                DOCKER_OMLX_FETCH_SCRIPT,
            ],
            stdin_text=stdin_payload,
            timeout=20,
        )
        if proc.returncode != 0 and _is_container_unavailable_error(
            (proc.stderr or "") + "\n" + (proc.stdout or "")
        ):
            LOGGER.info(
                "Container '%s' is unavailable for docker exec; probing oMLX via ephemeral compose container",
                self.config.container_name,
            )
            proc = self._run_docker(
                [
                    "compose",
                    "--project-directory",
                    str(self.config.service_dir),
                    "run",
                    "--rm",
                    "--no-deps",
                    "-T",
                    "--entrypoint",
                    "python3",
                    "aigateway",
                    "-c",
                    DOCKER_OMLX_FETCH_SCRIPT,
                ],
                env_extra={"AIGATEWAY_CONFIG_PATH": str(self.config.active_config_path)},
                stdin_text=stdin_payload,
                timeout=30,
            )
        if proc.returncode != 0:
            detail = redact_text((proc.stderr or proc.stdout).strip())
            raise RuntimeError(
                f"Failed to reach oMLX endpoint {endpoint} via Docker network "
                f"(exit {proc.returncode}): {detail}"
            )
        try:
            parsed = json.loads(proc.stdout.strip())
        except json.JSONDecodeError as exc:
            raise RuntimeError(
                f"Container oMLX probe for {endpoint} returned invalid JSON: {exc}"
            ) from exc
        if not isinstance(parsed, list) or not all(isinstance(item, str) for item in parsed):
            raise RuntimeError(f"Container oMLX probe for {endpoint} returned invalid model list")
        return sorted(set(parsed))

    def fetch_omlx_models(self, omlx_url: str) -> list[str]:
        """Fetch Atlas oMLX model IDs directly, falling back to container network on Errno 65."""
        mode = self.config.omlx_check_via_docker
        if mode == "always":
            return self._fetch_omlx_models_via_docker(omlx_url, self.config.omlx_api_key)
        try:
            return self.validator.fetch_omlx_models(
                omlx_url, api_key=self.config.omlx_api_key, timeout=10.0
            )
        except RuntimeError as exc:
            if mode == "auto" and is_local_network_block_error(str(exc)):
                LOGGER.info(
                    "Direct oMLX check hit macOS local network block (%s); retrying via container '%s'",
                    exc,
                    self.config.container_name,
                )
                return self._fetch_omlx_models_via_docker(omlx_url, self.config.omlx_api_key)
            raise

    def _http_get(
        self, url: str, *, headers: dict[str, str] | None = None, timeout: float = 5.0
    ) -> tuple[int, str]:
        req = urllib.request.Request(url, headers=headers or {}, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                status = getattr(resp, "status", 200)
                body = resp.read(256 * 1024).decode("utf-8", errors="replace")
                return status, body
        except urllib.error.HTTPError as exc:
            body = exc.read(64 * 1024).decode("utf-8", errors="replace")
            return exc.code, body
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            return 0, str(exc)

    def check_gateway_once(self, expected_models: list[str] | None = None) -> tuple[bool, str]:
        """Single health probe checking liveliness, readiness, and optional /v1/models."""
        live_code, live_body = self._http_get(f"{self.config.aigateway_url}/health/liveliness")
        if live_code != 200:
            return False, f"/health/liveliness returned HTTP {live_code}: {live_body[:200]}"

        ready_code, ready_body = self._http_get(f"{self.config.aigateway_url}/health/readiness")
        if ready_code != 200:
            return False, f"/health/readiness returned HTTP {ready_code}: {ready_body[:200]}"
        try:
            ready_json = json.loads(ready_body)
            if isinstance(ready_json, dict):
                if ready_json.get("status") not in {None, "healthy"}:
                    return False, f"/health/readiness reported status={ready_json.get('status')!r}"
                if ready_json.get("db") == "disconnected":
                    return False, "/health/readiness reported database disconnected"
        except json.JSONDecodeError:
            pass

        if self.config.aigateway_api_key and expected_models:
            models_code, models_body = self._http_get(
                f"{self.config.aigateway_url}/v1/models",
                headers={"Authorization": f"Bearer {self.config.aigateway_api_key}"},
            )
            if models_code != 200:
                return False, f"/v1/models returned HTTP {models_code}: {models_body[:200]}"
            try:
                models_json = json.loads(models_body)
                loaded = {
                    item["id"]
                    for item in (models_json.get("data") or [])
                    if isinstance(item, dict) and isinstance(item.get("id"), str)
                }
            except (json.JSONDecodeError, AttributeError) as exc:
                return False, f"/v1/models returned invalid JSON: {exc}"
            missing = sorted(set(expected_models) - loaded)
            if missing:
                return False, f"/v1/models missing expected models: {missing}"

        return True, "healthy"

    def wait_for_healthy(self, expected_models: list[str] | None = None) -> tuple[bool, str]:
        """Poll container status and LiteLLM health endpoints until ready or timeout."""
        deadline = self.clock.monotonic() + self.config.health_timeout_seconds
        last_reason = "health check timed out"
        while self.clock.monotonic() < deadline:
            status, restarts = self.get_container_state()
            if status in {"exited", "dead"}:
                return False, f"Container {self.config.container_name} entered state '{status}'"
            if status == "restarting" and restarts >= 2:
                return (
                    False,
                    f"Container {self.config.container_name} is crash-looping (restarts={restarts})",
                )
            ok, reason = self.check_gateway_once(expected_models=expected_models)
            if ok:
                return True, reason
            last_reason = reason
            self.clock.sleep(self.config.health_poll_interval_seconds)
        return False, f"Timed out after {self.config.health_timeout_seconds}s: {last_reason}"

    def _load_state(self) -> dict[str, Any]:
        if not self.state_file_path.is_file():
            return {}
        try:
            data = json.loads(self.state_file_path.read_text(encoding="utf-8"))
            return data if isinstance(data, dict) else {}
        except (OSError, json.JSONDecodeError):
            return {}

    def _bootstrap_active_config_if_missing(self) -> None:
        self.config.state_dir.mkdir(parents=True, exist_ok=True)
        if self.config.active_config_path.is_dir():
            raise IsADirectoryError(
                f"Active config path {self.config.active_config_path} is a directory; "
                "remove it and seed a valid config.yaml file"
            )
        if not self.config.active_config_path.exists():
            repo_config = self.config.service_dir / "config.yaml"
            if repo_config.is_file():
                atomic_write_bytes(self.config.active_config_path, repo_config.read_bytes(), 0o644)

    def _extract_models_from_file(self, path: Path) -> list[dict[str, Any]]:
        if not path.is_file():
            return []
        result = self.validator.validate_config_file(path)
        return list(result.get("models") or [])

    def _format_slack_context(self, resolved_sha: str, actor: str, run_url: str) -> str:
        commit_url = f"https://github.com/{self.config.github_repo}/commit/{resolved_sha}"
        parts = [f"Commit: <{commit_url}|`{resolved_sha[:8]}`>"]
        if actor:
            parts.append(f"By: `{slack_escape(actor)}`")
        if run_url:
            parts.append(f"<{run_url}|Actions Run>")
        return " | ".join(parts)

    def _notify_success(
        self, resolved_sha: str, actor: str, run_url: str, diff: dict[str, list[str]], total: int
    ) -> None:
        lines = [
            f":white_check_mark: *AI Gateway 배포 완료* (`{total}`개 모델 활성)",
            self._format_slack_context(resolved_sha, actor, run_url),
        ]
        if diff["added"]:
            lines.append("• 추가: " + ", ".join(f"`{slack_escape(m)}`" for m in diff["added"]))
        if diff["updated"]:
            lines.append("• 변경: " + ", ".join(f"`{slack_escape(m)}`" for m in diff["updated"]))
        if diff["removed"]:
            lines.append("• 제거: " + ", ".join(f"`{slack_escape(m)}`" for m in diff["removed"]))
        self.notifier.send("\n".join(lines))

    def _notify_validation_failed(
        self, resolved_sha: str, actor: str, run_url: str, errors: list[str]
    ) -> None:
        bullet_errors = "\n".join(f"• {slack_escape(err)}" for err in errors[:5])
        text = (
            ":warning: *AI Gateway 배포 차단 (사전 검증 실패)*\n"
            f"{self._format_slack_context(resolved_sha, actor, run_url)}\n"
            f"{bullet_errors}\n"
            "_기존 실행 중인 AI Gateway 설정은 변경되지 않았습니다._"
        )
        self.notifier.send(text)

    def _notify_rollback(
        self,
        resolved_sha: str,
        actor: str,
        run_url: str,
        failure_reason: str,
        rollback_ok: bool,
        rollback_detail: str,
    ) -> None:
        status_line = (
            ":arrows_counterclockwise: *이전 설정으로 자동 롤백 완료*"
            if rollback_ok
            else f":rotating_light: *자동 롤백 실패 — 수동 개입 필요* (`{slack_escape(rollback_detail[:200])}`)"
        )
        text = (
            ":x: *AI Gateway 배포 실패*\n"
            f"{self._format_slack_context(resolved_sha, actor, run_url)}\n"
            f"• 원인: `{slack_escape(failure_reason[:300])}`\n"
            f"{status_line}"
        )
        self.notifier.send(text)

    def _rollback(self, expected_previous_models: list[str]) -> tuple[bool, str]:
        if not self.previous_config_path.is_file():
            return False, "No previous-config.yaml backup available"
        atomic_write_bytes(
            self.config.active_config_path,
            self.previous_config_path.read_bytes(),
            0o644,
        )
        recreated, recreate_detail = self.recreate_gateway()
        if not recreated:
            return False, f"Rollback recreate failed: {recreate_detail}"
        return self.wait_for_healthy(expected_models=expected_previous_models)

    def _is_already_deployed_and_mounted(
        self, candidate_sha256: str, expected_models: list[str]
    ) -> bool:
        """True only when active config, recorded state, container mount, and health all agree."""
        state = self._load_state()
        if state.get("config_sha256") != candidate_sha256:
            return False
        if not self.config.active_config_path.is_file():
            return False
        current_sha256 = hashlib.sha256(self.config.active_config_path.read_bytes()).hexdigest()
        if current_sha256 != candidate_sha256:
            return False
        mounted = self.get_mounted_config_source()
        if not mounted:
            return False
        try:
            if Path(mounted).expanduser().resolve() != self.config.active_config_path.resolve():
                return False
        except OSError:
            return False
        healthy, _ = self.check_gateway_once(expected_models=expected_models)
        return healthy

    def validate_payload(self, payload: dict[str, Any]) -> tuple[bool, str, dict[str, str]]:
        repo = str(payload.get("repository") or "").strip()
        ref = str(payload.get("ref") or "").strip()
        requested_sha = str(payload.get("sha") or "").strip().lower()
        actor = str(payload.get("actor") or "").strip()[:80]
        run_url = str(payload.get("run_url") or "").strip()

        expected_ref = f"refs/heads/{self.config.github_branch}"
        if repo != self.config.github_repo:
            return False, f"Unexpected repository: {repo!r}", {}
        if ref != expected_ref:
            return False, f"Unexpected ref: {ref!r} (expected {expected_ref!r})", {}
        if not SHA40_RE.match(requested_sha):
            return False, f"Invalid commit SHA: {requested_sha!r}", {}
        if run_url and not run_url.startswith(f"https://github.com/{self.config.github_repo}/"):
            run_url = ""

        return True, "", {
            "repository": repo,
            "ref": ref,
            "sha": requested_sha,
            "actor": actor,
            "run_url": run_url,
        }

    def handle_deploy(
        self,
        payload: dict[str, Any],
        *,
        on_stage: Callable[[str], None] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        """Validate webhook payload and perform a serialized config deployment."""
        valid, err, cleaned = self.validate_payload(payload)
        if not valid:
            return 400, {"status": "rejected", "error": err}

        requested_sha = cleaned["sha"]
        actor = cleaned["actor"]
        run_url = cleaned["run_url"]

        def report(stage: str) -> None:
            if on_stage is not None:
                on_stage(stage)

        with self._deploy_lock:
            report("fetching")
            try:
                resolved_sha = self.fetcher.resolve_verified_branch_sha(requested_sha)
                candidate_bytes = self.fetcher.fetch_config_at_sha(resolved_sha)
            except PermissionError as exc:
                return 403, {"status": "forbidden", "error": str(exc)}
            except RuntimeError as exc:
                return 502, {"status": "fetch_failed", "error": str(exc)}

            try:
                self._bootstrap_active_config_if_missing()
            except OSError as exc:
                return 500, {"status": "state_error", "sha": resolved_sha, "error": str(exc)}

            candidate_sha256 = hashlib.sha256(candidate_bytes).hexdigest()

            report("validating")
            fd, tmp_name = tempfile.mkstemp(
                prefix=".candidate-config-", suffix=".yaml", dir=str(self.config.state_dir)
            )
            candidate_tmp = Path(tmp_name)
            try:
                with os.fdopen(fd, "wb") as fh:
                    fh.write(candidate_bytes)
                omlx_url = (
                    self.config.omlx_api_base
                    if (self.config.require_omlx_check or self.config.omlx_api_base)
                    else None
                )
                validation = self.validator.validate_config_file(
                    candidate_tmp,
                    omlx_url=None,
                )
            finally:
                candidate_tmp.unlink(missing_ok=True)

            if validation.get("ok") and omlx_url:
                validation["omlx_checked"] = True
                try:
                    available_models = self.fetch_omlx_models(omlx_url)
                except RuntimeError as exc:
                    validation["errors"].append(str(exc))
                    validation["ok"] = False
                else:
                    validation["omlx_available_models"] = available_models
                    omlx_errors = self.validator.validate_omlx_models(
                        validation.get("models") or [], available_models
                    )
                    if omlx_errors:
                        validation["errors"].extend(omlx_errors)
                        validation["ok"] = False

            if not validation.get("ok"):
                errors = list(validation.get("errors") or ["Validation failed"])
                self._notify_validation_failed(resolved_sha, actor, run_url, errors)
                return 422, {
                    "status": "validation_failed",
                    "sha": resolved_sha,
                    "errors": errors,
                    "warnings": validation.get("warnings", []),
                    "omlx_checked": validation.get("omlx_checked", False),
                    "omlx_available_models": validation.get("omlx_available_models", []),
                }

            new_models = list(validation.get("models") or [])
            new_model_names = [m["model_name"] for m in new_models]
            old_models = self._extract_models_from_file(self.config.active_config_path)
            old_model_names = [m["model_name"] for m in old_models]

            if self._is_already_deployed_and_mounted(candidate_sha256, new_model_names):
                self._save_state(resolved_sha, candidate_sha256, new_model_names, actor)
                return 200, {
                    "status": "noop",
                    "message": "Configuration unchanged and AI Gateway is already healthy",
                    "sha": resolved_sha,
                    "config_sha256": candidate_sha256,
                    "models": new_model_names,
                    "omlx_checked": validation.get("omlx_checked", False),
                    "warnings": validation.get("warnings", []),
                }

            report("applying")
            # Preserve the last known-good backup: only update previous-config.yaml
            # when active-config.yaml is verified good (or no backup exists yet).
            if self.config.active_config_path.is_file():
                active_bytes = self.config.active_config_path.read_bytes()
                active_sha256 = hashlib.sha256(active_bytes).hexdigest()
                prior_state = self._load_state()
                last_good_sha256 = prior_state.get("config_sha256")
                if not self.previous_config_path.is_file() or (
                    last_good_sha256 and active_sha256 == last_good_sha256
                ):
                    atomic_write_bytes(self.previous_config_path, active_bytes, 0o644)

            atomic_write_bytes(self.config.active_config_path, candidate_bytes, 0o644)

            recreated, recreate_detail = self.recreate_gateway()
            if recreated:
                report("healthcheck")
                healthy, health_detail = self.wait_for_healthy(expected_models=new_model_names)
            else:
                healthy, health_detail = False, recreate_detail

            if healthy:
                diff = diff_models(old_models, new_models)
                self._save_state(resolved_sha, candidate_sha256, new_model_names, actor)
                self._notify_success(resolved_sha, actor, run_url, diff, len(new_model_names))
                return 200, {
                    "status": "deployed",
                    "sha": resolved_sha,
                    "config_sha256": candidate_sha256,
                    "models": new_model_names,
                    "diff": diff,
                    "omlx_checked": validation.get("omlx_checked", False),
                    "warnings": validation.get("warnings", []),
                    "health": health_detail,
                }

            report("rolling_back")
            logs_tail = self.get_container_logs_tail()
            rollback_models = [
                m["model_name"]
                for m in self._extract_models_from_file(self.previous_config_path)
            ] or old_model_names
            rollback_ok, rollback_detail = self._rollback(rollback_models)
            self._notify_rollback(
                resolved_sha, actor, run_url, health_detail, rollback_ok, rollback_detail
            )
            return 500, {
                "status": "rolled_back" if rollback_ok else "rollback_failed",
                "sha": resolved_sha,
                "error": health_detail,
                "rollback_ok": rollback_ok,
                "rollback_detail": rollback_detail,
                "container_logs_tail": logs_tail,
            }

    def _save_state(
        self, sha: str, config_sha256: str, models: list[str], actor: str
    ) -> None:
        state = {
            "sha": sha,
            "config_sha256": config_sha256,
            "models": models,
            "actor": actor,
            "deployed_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        atomic_write_bytes(
            self.state_file_path,
            (json.dumps(state, indent=2, ensure_ascii=False) + "\n").encode("utf-8"),
            0o644,
        )


class JobStore:
    """Thread-safe bounded store for async deploy jobs (avoids Cloudflare 100s 524 timeouts)."""

    def __init__(self, max_jobs: int = MAX_JOB_HISTORY) -> None:
        self._max_jobs = max_jobs
        self._jobs: collections.OrderedDict[str, dict[str, Any]] = collections.OrderedDict()
        self._lock = threading.Lock()

    def submit(self, manager: DeployManager, payload: dict[str, Any]) -> dict[str, Any]:
        job_id = secrets.token_hex(16)
        record: dict[str, Any] = {
            "job_id": job_id,
            "done": False,
            "status": "queued",
            "stage": "queued",
            "sha": str(payload.get("sha") or "").strip().lower(),
            "created_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        with self._lock:
            self._jobs[job_id] = record
            while len(self._jobs) > self._max_jobs:
                self._jobs.popitem(last=False)

        def _worker() -> None:
            def _on_stage(stage: str) -> None:
                with self._lock:
                    if job_id in self._jobs:
                        self._jobs[job_id]["status"] = "running"
                        self._jobs[job_id]["stage"] = stage

            try:
                http_code, result = manager.handle_deploy(payload, on_stage=_on_stage)
            except Exception as exc:  # noqa: BLE001
                LOGGER.exception("Unhandled error during deploy job %s", job_id)
                http_code = 500
                result = {"status": "internal_error", "error": redact_text(str(exc))}

            with self._lock:
                if job_id in self._jobs:
                    self._jobs[job_id]["done"] = True
                    self._jobs[job_id]["status"] = result.get("status", "finished")
                    self._jobs[job_id]["stage"] = "done"
                    self._jobs[job_id]["http_status"] = http_code
                    self._jobs[job_id]["result"] = result
                    self._jobs[job_id]["finished_at"] = time.strftime(
                        "%Y-%m-%dT%H:%M:%SZ", time.gmtime()
                    )

        thread = threading.Thread(target=_worker, name=f"deploy-{job_id[:8]}", daemon=True)
        thread.start()
        return {"status": "accepted", "job_id": job_id, "sha": record["sha"]}

    def get(self, job_id: str) -> dict[str, Any] | None:
        with self._lock:
            record = self._jobs.get(job_id)
            return dict(record) if record is not None else None


def dispatch_http_request(
    *,
    method: str,
    path: str,
    headers: dict[str, str],
    raw_body: bytes,
    config: DeployConfig,
    replay_guard: ReplayGuard,
    manager: DeployManager,
    job_store: JobStore | None = None,
) -> tuple[int, dict[str, Any]]:
    """Pure request router used by the HTTP handler and unit tests."""
    parsed_url = urllib.parse.urlsplit(path)
    clean_path = parsed_url.path
    query = urllib.parse.parse_qs(parsed_url.query)

    if method == "GET" and clean_path == "/health":
        return 200, {"status": "ok"}

    is_deploy_trigger = clean_path == "/deploy"
    is_job_poll = clean_path.startswith("/deploy/")
    if not is_deploy_trigger and not is_job_poll:
        return 404, {"status": "not_found", "error": "Unknown endpoint"}

    if is_deploy_trigger and method != "POST":
        return 405, {"status": "method_not_allowed", "error": "Use POST /deploy"}
    if is_job_poll and method != "GET":
        return 405, {"status": "method_not_allowed", "error": "Use GET /deploy/<job_id>"}

    if len(raw_body) > MAX_BODY_BYTES:
        return 413, {"status": "payload_too_large", "error": "Request body exceeds limit"}

    lower_headers = {k.lower(): v for k, v in headers.items()}
    ok, reason = replay_guard.verify_and_record(
        secret=config.webhook_secret,
        method=method,
        path=clean_path,
        timestamp_header=lower_headers.get("x-deploy-timestamp", ""),
        nonce_header=lower_headers.get("x-deploy-nonce", ""),
        signature_header=lower_headers.get("x-deploy-signature", ""),
        raw_body=raw_body,
    )
    if not ok:
        LOGGER.warning("Rejected unauthorized %s %s request: %s", method, clean_path, reason)
        return 401, {"status": "unauthorized", "error": reason}

    if is_job_poll:
        job_id = clean_path[len("/deploy/") :]
        if not JOB_ID_RE.match(job_id) or job_store is None:
            return 404, {"status": "not_found", "error": "Unknown deploy job"}
        record = job_store.get(job_id)
        if record is None:
            return 404, {"status": "not_found", "error": "Unknown deploy job"}
        return 200, record

    try:
        payload = json.loads(raw_body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        return 400, {"status": "bad_request", "error": f"Invalid JSON payload: {exc}"}
    if not isinstance(payload, dict):
        return 400, {"status": "bad_request", "error": "JSON payload must be an object"}

    valid, err, _ = manager.validate_payload(payload)
    if not valid:
        return 400, {"status": "rejected", "error": err}

    mode = (query.get("mode") or ["async"])[0].strip().lower()
    if mode == "sync" or job_store is None:
        return manager.handle_deploy(payload)

    accepted = job_store.submit(manager, payload)
    return 202, accepted


class ReusableThreadingHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def read_chunked_body(rfile: Any, max_bytes: int) -> bytes | None:
    """Decode an HTTP/1.1 Transfer-Encoding: chunked stream up to max_bytes.

    Returns None when the decoded payload would exceed max_bytes.
    """
    chunks: list[bytes] = []
    total = 0
    while True:
        size_line = rfile.readline(128)
        if not size_line:
            raise ValueError("Unexpected EOF reading chunk size")
        if not size_line.endswith(b"\n"):
            raise ValueError("Chunk size line too long")
        size_token = size_line.split(b";", 1)[0].strip()
        try:
            chunk_size = int(size_token, 16)
        except ValueError as exc:
            raise ValueError(f"Invalid chunk size: {size_token!r}") from exc
        if chunk_size < 0:
            raise ValueError("Negative chunk size")
        if chunk_size == 0:
            while True:
                trailer = rfile.readline(256)
                if trailer in {b"", b"\r\n", b"\n"}:
                    break
            break
        total += chunk_size
        if total > max_bytes:
            return None
        data = rfile.read(chunk_size)
        if len(data) != chunk_size:
            raise ValueError("Truncated chunk payload")
        chunks.append(data)
        crlf = rfile.read(2)
        if crlf != b"\r\n":
            raise ValueError("Missing CRLF after chunk payload")
    return b"".join(chunks)


def read_request_body(
    method: str, headers: dict[str, str], rfile: Any, max_bytes: int = MAX_BODY_BYTES
) -> tuple[int | None, str, bytes]:
    """Read an HTTP request body supporting both Content-Length and chunked transfer encoding.

    Returns (error_http_status_or_none, error_message, raw_body).
    """
    lower = {k.lower(): v for k, v in headers.items()}
    transfer_enc = (lower.get("transfer-encoding") or "").strip().lower()
    length_raw = lower.get("content-length")

    if transfer_enc and length_raw is not None:
        return 400, "Ambiguous request with both Transfer-Encoding and Content-Length", b""

    if transfer_enc:
        if transfer_enc != "chunked":
            return 415, f"Unsupported Transfer-Encoding: {transfer_enc}", b""
        try:
            raw_body = read_chunked_body(rfile, max_bytes)
        except ValueError as exc:
            return 400, f"Invalid chunked body: {exc}", b""
        if raw_body is None:
            return 413, "Request body exceeds limit", b""
        return None, "", raw_body

    if method == "POST" and length_raw is None:
        return 411, "Content-Length header is required", b""

    try:
        content_length = int(length_raw.strip()) if length_raw else 0
    except ValueError:
        return 400, "Invalid Content-Length", b""
    if content_length < 0 or content_length > max_bytes:
        return 413, "Request body exceeds limit", b""
    raw_body = rfile.read(content_length) if content_length > 0 else b""
    return None, "", raw_body


def make_handler(
    config: DeployConfig,
    replay_guard: ReplayGuard,
    manager: DeployManager,
    job_store: JobStore,
) -> type[BaseHTTPRequestHandler]:
    class WebhookHandler(BaseHTTPRequestHandler):
        server_version = "NAL-AIGateway-Deploy/1.0"
        timeout = 15.0

        def _respond(self, status_code: int, payload: dict[str, Any]) -> None:
            encoded = (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")
            self.send_response(status_code)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(encoded)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(encoded)

        def _handle(self, method: str) -> None:
            err_code, err_msg, raw_body = read_request_body(
                method, dict(self.headers.items()), self.rfile, MAX_BODY_BYTES
            )
            if err_code is not None:
                self._respond(err_code, {"status": "bad_request", "error": err_msg})
                return
            code, body = dispatch_http_request(
                method=method,
                path=self.path,
                headers=dict(self.headers.items()),
                raw_body=raw_body,
                config=config,
                replay_guard=replay_guard,
                manager=manager,
                job_store=job_store,
            )
            self._respond(code, body)

        def do_GET(self) -> None:  # noqa: N802
            self._handle("GET")

        def do_POST(self) -> None:  # noqa: N802
            self._handle("POST")

        def log_message(self, format: str, *args: object) -> None:  # noqa: A002
            LOGGER.info("%s - %s", self.client_address[0], format % args)

    return WebhookHandler


def main() -> int:
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s [%(levelname)s] %(name)s: %(message)s",
    )
    try:
        config = DeployConfig.from_env()
    except ValueError as exc:
        LOGGER.error("Configuration error: %s", exc)
        return 2

    replay_guard = ReplayGuard(window_seconds=config.replay_window_seconds)
    manager = DeployManager(config)
    job_store = JobStore()
    handler_cls = make_handler(config, replay_guard, manager, job_store)
    server = ReusableThreadingHTTPServer((config.listen_host, config.listen_port), handler_cls)

    def _shutdown(signum: int, _frame: Any) -> None:
        LOGGER.info("Received signal %d; shutting down...", signum)
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, _shutdown)
    signal.signal(signal.SIGINT, _shutdown)

    LOGGER.info(
        "Listening on http://%s:%d (repo=%s branch=%s config=%s omlx_check=%s omlx_via_docker=%s)",
        config.listen_host,
        config.listen_port,
        config.github_repo,
        config.github_branch,
        config.active_config_path,
        bool(config.omlx_api_base),
        config.omlx_check_via_docker,
    )
    try:
        server.serve_forever()
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
