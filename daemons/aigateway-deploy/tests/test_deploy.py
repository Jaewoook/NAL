"""Unit tests for daemons/aigateway-deploy/server.py."""

from __future__ import annotations

import hashlib
import importlib.machinery
import importlib.util
import io
import json
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from typing import Any
from unittest import mock

REPO_ROOT = Path(__file__).resolve().parents[3]
SERVER_PATH = Path(__file__).resolve().parents[1] / "server.py"
VALIDATOR_PATH = REPO_ROOT / "services" / "aigateway" / "scripts" / "validate-config.py"


def load_module(name: str, path: Path) -> Any:
    loader = importlib.machinery.SourceFileLoader(name, str(path))
    spec = importlib.util.spec_from_loader(name, loader)
    assert spec is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    try:
        loader.exec_module(module)
    except BaseException:
        sys.modules.pop(name, None)
        raise
    return module


deploy_server = load_module("aigateway_deploy_server", SERVER_PATH)
validator = load_module("aigateway_validator_for_deploy_tests", VALIDATOR_PATH)

TEST_SECRET = "test-only-hmac-webhook-key-" + ("a" * 24)
SHA_OLD = "a" * 40
SHA_NEW = "b" * 40

CONFIG_V1 = """\
general_settings:
  master_key: "os.environ/LITELLM_MASTER_KEY"
  database_url: "os.environ/DATABASE_URL"
  disable_env_credential_login: true
  disable_password_login_when_sso_enabled: true
  auto_redirect_ui_login_to_sso: true

litellm_settings:
  public_model_groups:
    - "Model Alpha"

model_list:
  - model_name: "Model Alpha"
    litellm_params:
      model: "openai/model-alpha"
      api_base: "os.environ/ATLAS_OPEN_API_BASE"
      api_key: "omlx-local"
    model_info:
      mode: "chat"
"""

CONFIG_V2 = """\
general_settings:
  master_key: "os.environ/LITELLM_MASTER_KEY"
  database_url: "os.environ/DATABASE_URL"
  disable_env_credential_login: true
  disable_password_login_when_sso_enabled: true
  auto_redirect_ui_login_to_sso: true

litellm_settings:
  public_model_groups:
    - "Model Alpha"
    - "Model Beta"

model_list:
  - model_name: "Model Alpha"
    litellm_params:
      model: "openai/model-alpha"
      api_base: "os.environ/ATLAS_OPEN_API_BASE"
      api_key: "omlx-local"
    model_info:
      mode: "chat"

  - model_name: "Model Beta"
    litellm_params:
      model: "openai/model-beta"
      api_base: "os.environ/ATLAS_OPEN_API_BASE"
      api_key: "omlx-local"
    model_info:
      mode: "chat"
"""


class FakeClock:
    def __init__(self) -> None:
        self.now = 0.0

    def monotonic(self) -> float:
        return self.now

    def sleep(self, seconds: float) -> None:
        self.now += seconds


class FakeFetcher:
    def __init__(self, resolved_sha: str, config_bytes: bytes, *, forbid: bool = False) -> None:
        self.resolved_sha = resolved_sha
        self.config_bytes = config_bytes
        self.forbid = forbid

    def resolve_verified_branch_sha(self, requested_sha: str) -> str:
        if self.forbid:
            raise PermissionError(f"Commit {requested_sha} not on main")
        return self.resolved_sha

    def fetch_config_at_sha(self, sha: str) -> bytes:
        assert sha == self.resolved_sha
        return self.config_bytes


class FakeNotifier:
    def __init__(self) -> None:
        self.messages: list[str] = []

    def send(self, text: str) -> bool:
        self.messages.append(text)
        return True


class FakeDeployManager(deploy_server.DeployManager):
    def __init__(
        self,
        *args: Any,
        omlx_models: list[str],
        health_results: list[tuple[bool, str]],
        mounted_source: str | None = None,
        recreate_results: list[tuple[bool, str]] | None = None,
        **kwargs: Any,
    ) -> None:
        super().__init__(*args, **kwargs)
        self.omlx_models = omlx_models
        self.health_results = list(health_results)
        self.mounted_source = mounted_source
        self.recreate_results = list(recreate_results or [])
        self.recreate_calls = 0

    def fetch_omlx_models(self, omlx_url: str) -> list[str]:
        return list(self.omlx_models)

    def recreate_gateway(self) -> tuple[bool, str]:
        self.recreate_calls += 1
        if self.recreate_results:
            return self.recreate_results.pop(0)
        self.mounted_source = str(self.config.active_config_path)
        return True, "recreated"

    def get_mounted_config_source(self) -> str:
        if self.mounted_source is not None:
            return self.mounted_source
        return str(self.config.active_config_path)

    def get_container_state(self) -> tuple[str, int]:
        return "running", 0

    def get_container_logs_tail(self, lines: int = 30) -> str:
        return "simulated gateway startup failure"

    def check_gateway_once(self, expected_models: list[str] | None = None) -> tuple[bool, str]:
        if self.health_results:
            return self.health_results.pop(0)
        return True, "healthy"


class DeployServerTest(unittest.TestCase):
    def make_config(self) -> Any:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        service_dir = root / "services" / "aigateway"
        service_dir.mkdir(parents=True)
        (service_dir / "config.yaml").write_text(CONFIG_V1, encoding="utf-8")
        state_dir = root / "state"
        return deploy_server.DeployConfig.from_env(
            {
                "AIGATEWAY_DEPLOY_PORT": "18420",
                "DEPLOY_WEBHOOK_SECRET": TEST_SECRET,
                "GITHUB_REPO": "Jaewoook/NAL",
                "GITHUB_BRANCH": "main",
                "NAL_REPO_DIR": str(root),
                "AIGATEWAY_SERVICE_DIR": str(service_dir),
                "AIGATEWAY_VALIDATOR_SCRIPT": str(VALIDATOR_PATH),
                "AIGATEWAY_STATE_DIR": str(state_dir),
                "OMLX_API_BASE": "http://192.168.0.4:8000/v1",
                "REQUIRE_OMLX_CHECK": "true",
                "HEALTH_TIMEOUT_SECONDS": "6",
                "HEALTH_POLL_INTERVAL_SECONDS": "2",
            }
        )

    def signed_headers(
        self,
        method: str,
        path: str,
        raw_body: bytes,
        *,
        nonce: str = "nonce-12345678",
        ts: int | None = None,
    ) -> dict[str, str]:
        timestamp = str(int(time.time()) if ts is None else ts)
        sig = deploy_server.compute_signature(TEST_SECRET, method, path, timestamp, nonce, raw_body)
        return {
            "Content-Type": "application/json",
            "X-Deploy-Timestamp": timestamp,
            "X-Deploy-Nonce": nonce,
            "X-Deploy-Signature": sig,
        }

    def test_hmac_auth_method_path_binding_and_replay_protection(self) -> None:
        cfg = self.make_config()
        guard = deploy_server.ReplayGuard(window_seconds=300)
        notifier = FakeNotifier()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=notifier,
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[(True, "healthy")],
        )
        body = json.dumps(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "tester",
            }
        ).encode("utf-8")

        # Missing signature -> 401
        code, resp = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy?mode=sync",
            headers={},
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 401, resp)

        # Signature computed for wrong path -> 401
        wrong_path_headers = self.signed_headers("POST", "/other", body, nonce="wrong-path-1")
        code, resp = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy?mode=sync",
            headers=wrong_path_headers,
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 401, resp)

        # Stale timestamp -> 401
        stale_headers = self.signed_headers(
            "POST", "/deploy", body, nonce="stale-nonce-1", ts=int(time.time()) - 999
        )
        code, resp = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy?mode=sync",
            headers=stale_headers,
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 401, resp)

        # Valid signed request -> 200 deployed
        valid_headers = self.signed_headers("POST", "/deploy", body, nonce="fresh-nonce-1")
        code, resp = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy?mode=sync",
            headers=valid_headers,
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 200, resp)
        self.assertEqual(resp["status"], "deployed")
        self.assertEqual(resp["diff"]["added"], ["Model Beta"])
        self.assertEqual(manager.recreate_calls, 1)
        self.assertEqual(len(notifier.messages), 1)
        self.assertIn("Model Beta", notifier.messages[0])

        # Exact replay with same nonce -> 401
        code, resp = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy?mode=sync",
            headers=valid_headers,
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 401, resp)
        self.assertIn("replay", resp["error"].lower())

    def test_async_job_submit_and_signed_poll(self) -> None:
        cfg = self.make_config()
        guard = deploy_server.ReplayGuard(window_seconds=300)
        jobs = deploy_server.JobStore()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=FakeNotifier(),
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[(True, "healthy")],
        )
        body = json.dumps(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "tester",
            }
        ).encode("utf-8")

        post_headers = self.signed_headers("POST", "/deploy", body, nonce="async-post-1")
        code, accepted = deploy_server.dispatch_http_request(
            method="POST",
            path="/deploy",
            headers=post_headers,
            raw_body=body,
            config=cfg,
            replay_guard=guard,
            manager=manager,
            job_store=jobs,
        )
        self.assertEqual(code, 202, accepted)
        job_id = accepted["job_id"]

        # Unsigned poll must be rejected.
        poll_path = f"/deploy/{job_id}"
        unauth_code, _ = deploy_server.dispatch_http_request(
            method="GET",
            path=poll_path,
            headers={},
            raw_body=b"",
            config=cfg,
            replay_guard=guard,
            manager=manager,
            job_store=jobs,
        )
        self.assertEqual(unauth_code, 401)

        # Signed poll converges to done=True with HTTP 200 result.
        final_record = None
        for attempt in range(50):
            poll_headers = self.signed_headers(
                "GET", poll_path, b"", nonce=f"async-poll-{attempt}"
            )
            poll_code, rec = deploy_server.dispatch_http_request(
                method="GET",
                path=poll_path,
                headers=poll_headers,
                raw_body=b"",
                config=cfg,
                replay_guard=guard,
                manager=manager,
                job_store=jobs,
            )
            self.assertEqual(poll_code, 200, rec)
            if rec.get("done"):
                final_record = rec
                break
            time.sleep(0.05)

        self.assertIsNotNone(final_record, "Async job did not complete in time")
        assert final_record is not None
        self.assertEqual(final_record["http_status"], 200)
        self.assertEqual(final_record["result"]["status"], "deployed")
        self.assertEqual(final_record["result"]["diff"]["added"], ["Model Beta"])

    def test_blocks_deploy_when_model_missing_from_omlx(self) -> None:
        cfg = self.make_config()
        notifier = FakeNotifier()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=notifier,
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha"],
            health_results=[(True, "healthy")],
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "contributor",
            }
        )
        self.assertEqual(code, 422, resp)
        self.assertEqual(resp["status"], "validation_failed")
        self.assertEqual(manager.recreate_calls, 0)
        self.assertEqual(cfg.active_config_path.read_text(encoding="utf-8"), CONFIG_V1)
        self.assertTrue(any("model-beta" in e for e in resp["errors"]))
        self.assertEqual(len(notifier.messages), 1)
        self.assertIn("배포 차단", notifier.messages[0])

    def test_rolls_back_automatically_on_healthcheck_failure(self) -> None:
        cfg = self.make_config()
        notifier = FakeNotifier()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=notifier,
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[
                (False, "HTTP 503"),
                (False, "HTTP 503"),
                (False, "HTTP 503"),
                (True, "healthy"),
            ],
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "contributor",
            }
        )
        self.assertEqual(code, 500, resp)
        self.assertEqual(resp["status"], "rolled_back")
        self.assertTrue(resp["rollback_ok"])
        self.assertEqual(manager.recreate_calls, 2)
        self.assertEqual(cfg.active_config_path.read_text(encoding="utf-8"), CONFIG_V1)
        self.assertEqual(len(notifier.messages), 1)
        self.assertIn("자동 롤백 완료", notifier.messages[0])

    def test_first_deploy_does_not_falsely_noop_when_container_not_yet_migrated(self) -> None:
        cfg = self.make_config()
        # Even if repo config.yaml already matches candidate, without state.json
        # (or while container still mounts repo config.yaml), deploy must recreate.
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_OLD, CONFIG_V1.encode("utf-8")),
            notifier=FakeNotifier(),
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha"],
            health_results=[(True, "healthy")],
            mounted_source=str(cfg.service_dir / "config.yaml"),
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_OLD,
                "actor": "contributor",
            }
        )
        self.assertEqual(code, 200, resp)
        self.assertEqual(resp["status"], "deployed")
        self.assertEqual(manager.recreate_calls, 1)

        # Second identical deploy after state.json + mount match -> noop!
        code2, resp2 = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_OLD,
                "actor": "contributor",
            }
        )
        self.assertEqual(code2, 200, resp2)
        self.assertEqual(resp2["status"], "noop")
        self.assertEqual(manager.recreate_calls, 1)

    def test_docker_timeout_is_caught_and_triggers_rollback(self) -> None:
        cfg = self.make_config()
        notifier = FakeNotifier()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=notifier,
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[(True, "healthy")],
            recreate_results=[
                (False, "docker compose recreate failed (exit 124): docker command timed out"),
                (True, "recreated"),
            ],
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "contributor",
            }
        )
        self.assertEqual(code, 500, resp)
        self.assertEqual(resp["status"], "rolled_back")
        self.assertTrue(resp["rollback_ok"])
        self.assertEqual(cfg.active_config_path.read_text(encoding="utf-8"), CONFIG_V1)

        # Also verify _run_docker catches TimeoutExpired cleanly.
        real_mgr = deploy_server.DeployManager(cfg, validator_module=validator)
        with mock.patch.object(
            deploy_server.subprocess,
            "run",
            side_effect=subprocess.TimeoutExpired(cmd=["docker"], timeout=10),
        ):
            proc = real_mgr._run_docker(["ps"], timeout=10)
            self.assertEqual(proc.returncode, 124)
            self.assertIn("timed out", proc.stderr)

    def test_rejects_unmerged_commit_not_on_main(self) -> None:
        cfg = self.make_config()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8"), forbid=True),
            notifier=FakeNotifier(),
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[(True, "healthy")],
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "attacker",
            }
        )
        self.assertEqual(code, 403, resp)
        self.assertEqual(manager.recreate_calls, 0)

    def test_health_endpoint_does_not_require_auth(self) -> None:
        cfg = self.make_config()
        guard = deploy_server.ReplayGuard()
        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_OLD, CONFIG_V1.encode("utf-8")),
            notifier=FakeNotifier(),
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha"],
            health_results=[(True, "healthy")],
        )
        code, resp = deploy_server.dispatch_http_request(
            method="GET",
            path="/health",
            headers={},
            raw_body=b"",
            config=cfg,
            replay_guard=guard,
            manager=manager,
        )
        self.assertEqual(code, 200)
        self.assertEqual(resp, {"status": "ok"})

    def test_config_rejects_short_secret_and_missing_omlx_url(self) -> None:
        with self.assertRaises(ValueError):
            deploy_server.DeployConfig.from_env(
                {
                    "DEPLOY_WEBHOOK_SECRET": "too-short",
                    "OMLX_API_BASE": "http://192.168.0.4:8000/v1",
                }
            )
        with self.assertRaises(ValueError):
            deploy_server.DeployConfig.from_env(
                {
                    "DEPLOY_WEBHOOK_SECRET": TEST_SECRET,
                    "REQUIRE_OMLX_CHECK": "true",
                }
            )

    def test_redact_text_and_slack_escape(self) -> None:
        sample = "Authorization: Bearer exampletoken123 postgres://user:pass@db:5432/litellm"
        redacted = deploy_server.redact_text(sample)
        self.assertNotIn("exampletoken123", redacted)
        self.assertNotIn("user:pass", redacted)
        self.assertIn("<redacted>", redacted)

        escaped = deploy_server.slack_escape("<!channel> & <test>")
        self.assertEqual(escaped, "&lt;!channel&gt; &amp; &lt;test&gt;")

    def test_previous_good_backup_not_clobbered_by_consecutive_failed_deploy(self) -> None:
        cfg = self.make_config()
        # Seed known-good state + backup for CONFIG_V1
        cfg.state_dir.mkdir(parents=True, exist_ok=True)
        cfg.active_config_path.write_text(CONFIG_V1, encoding="utf-8")
        (cfg.state_dir / "previous-config.yaml").write_text(CONFIG_V1, encoding="utf-8")
        v1_hash = hashlib.sha256(CONFIG_V1.encode("utf-8")).hexdigest()
        (cfg.state_dir / "state.json").write_text(
            json.dumps({"config_sha256": v1_hash}), encoding="utf-8"
        )
        # Simulate an earlier failed rollback leaving broken bytes in active_config_path
        cfg.active_config_path.write_text("# corrupted previous attempt\n", encoding="utf-8")

        manager = FakeDeployManager(
            cfg,
            fetcher=FakeFetcher(SHA_NEW, CONFIG_V2.encode("utf-8")),
            notifier=FakeNotifier(),
            validator_module=validator,
            clock=FakeClock(),
            omlx_models=["model-alpha", "model-beta"],
            health_results=[(False, "503"), (False, "503"), (False, "503"), (True, "healthy")],
        )
        code, resp = manager.handle_deploy(
            {
                "repository": "Jaewoook/NAL",
                "ref": "refs/heads/main",
                "sha": SHA_NEW,
                "actor": "contributor",
            }
        )
        self.assertEqual(code, 500, resp)
        self.assertEqual(resp["status"], "rolled_back")
        # Must restore known-good CONFIG_V1, NOT the corrupted active file!
        self.assertEqual(cfg.active_config_path.read_text(encoding="utf-8"), CONFIG_V1)

    def test_read_request_body_supports_chunked_and_blocks_smuggling(self) -> None:
        chunked_stream = io.BytesIO(b"5\r\nhello\r\n6\r\n world\r\n0\r\n\r\n")
        err_code, _, body = deploy_server.read_request_body(
            "POST", {"Transfer-Encoding": "chunked"}, chunked_stream, max_bytes=64
        )
        self.assertIsNone(err_code)
        self.assertEqual(body, b"hello world")

        # Exceeds max_bytes -> 413
        oversized = io.BytesIO(b"a\r\n0123456789\r\n0\r\n\r\n")
        err_code, _, _ = deploy_server.read_request_body(
            "POST", {"Transfer-Encoding": "chunked"}, oversized, max_bytes=5
        )
        self.assertEqual(err_code, 413)

        # Dual Transfer-Encoding + Content-Length -> 400 (anti-smuggling)
        err_code, _, _ = deploy_server.read_request_body(
            "POST",
            {"Transfer-Encoding": "chunked", "Content-Length": "5"},
            io.BytesIO(b"0\r\n\r\n"),
        )
        self.assertEqual(err_code, 400)

    def test_local_network_errno_matches_whole_number(self) -> None:
        for code in (1, 51, 65, 13, 110, 111):
            with self.subTest(code=code):
                self.assertEqual(
                    deploy_server.is_local_network_block_error(f"[Errno {code}]"),
                    code in (1, 51, 65),
                )

    def test_omlx_docker_fallback_on_macos_errno_65(self) -> None:
        cfg = self.make_config()
        mgr = deploy_server.DeployManager(cfg, validator_module=validator)
        errno65_err = RuntimeError(
            "Failed to reach oMLX endpoint http://192.168.0.4:8000/v1/models: "
            "<urlopen error [Errno 65] No route to host>"
        )
        docker_ok = subprocess.CompletedProcess(
            args=["docker"],
            returncode=0,
            stdout='["GLM-5.3-Flash-oQ2e-mtp", "Muse-Glimmer-1.5-30B-oQ4e"]\n',
            stderr="",
        )

        # mode=auto falls back to docker exec on Errno 65, passing credentials over stdin (not argv)
        with (
            mock.patch.object(validator, "fetch_omlx_models", side_effect=errno65_err),
            mock.patch.object(mgr, "_run_docker", return_value=docker_ok) as docker_mock,
        ):
            models = mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            self.assertEqual(models, ["GLM-5.3-Flash-oQ2e-mtp", "Muse-Glimmer-1.5-30B-oQ4e"])
            docker_mock.assert_called_once()
            argv_passed = docker_mock.call_args.args[0]
            self.assertNotIn("omlx-local", " ".join(argv_passed))
            stdin_data = json.loads(docker_mock.call_args.kwargs["stdin_text"])
            self.assertEqual(stdin_data["url"], "http://192.168.0.4:8000/v1/models")
            self.assertEqual(stdin_data["api_key"], "omlx-local")

        # When aigateway container is stopped, falls back to ephemeral docker compose run --rm --no-deps -T
        stopped_err = subprocess.CompletedProcess(
            args=["docker"],
            returncode=1,
            stdout="",
            stderr="Error response from daemon: container aigateway is not running",
        )
        with (
            mock.patch.object(validator, "fetch_omlx_models", side_effect=errno65_err),
            mock.patch.object(mgr, "_run_docker", side_effect=[stopped_err, docker_ok]) as docker_mock,
        ):
            models = mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            self.assertEqual(models, ["GLM-5.3-Flash-oQ2e-mtp", "Muse-Glimmer-1.5-30B-oQ4e"])
            self.assertEqual(docker_mock.call_count, 2)
            second_argv = docker_mock.call_args_list[1].args[0]
            self.assertIn("compose", second_argv)
            self.assertIn("--no-deps", second_argv)
            self.assertIn("-T", second_argv)

        # HTTP 404 inside docker exec must NOT trigger ephemeral compose fallback
        http_404_err = subprocess.CompletedProcess(
            args=["docker"],
            returncode=1,
            stdout="",
            stderr="urllib.error.HTTPError: HTTP Error 404: Not Found",
        )
        with (
            mock.patch.object(validator, "fetch_omlx_models", side_effect=errno65_err),
            mock.patch.object(mgr, "_run_docker", return_value=http_404_err) as docker_mock,
        ):
            with self.assertRaises(RuntimeError):
                mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            docker_mock.assert_called_once()

        # Whitespace-only OMLX_CHECK_VIA_DOCKER defaults to auto; invalid mode raises ValueError
        ws_cfg = deploy_server.DeployConfig.from_env(
            {
                "DEPLOY_WEBHOOK_SECRET": TEST_SECRET,
                "OMLX_API_BASE": "http://192.168.0.4:8000/v1",
                "OMLX_CHECK_VIA_DOCKER": "   ",
            }
        )
        self.assertEqual(ws_cfg.omlx_check_via_docker, "auto")
        with self.assertRaises(ValueError):
            deploy_server.DeployConfig.from_env(
                {
                    "DEPLOY_WEBHOOK_SECRET": TEST_SECRET,
                    "OMLX_API_BASE": "http://192.168.0.4:8000/v1",
                    "OMLX_CHECK_VIA_DOCKER": "bogus",
                }
            )

        # Non-local-network error (e.g. HTTP 401) must NOT retry via docker
        auth_err = RuntimeError("oMLX endpoint http://192.168.0.4:8000/v1/models returned HTTP 401")
        with (
            mock.patch.object(validator, "fetch_omlx_models", side_effect=auth_err),
            mock.patch.object(mgr, "_run_docker") as docker_mock,
        ):
            with self.assertRaises(RuntimeError):
                mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            docker_mock.assert_not_called()

        # mode=never disables fallback even on Errno 65
        never_cfg = deploy_server.DeployConfig(
            **{**deploy_server.dataclasses.asdict(cfg), "omlx_check_via_docker": "never"}
        )
        never_mgr = deploy_server.DeployManager(never_cfg, validator_module=validator)
        with (
            mock.patch.object(validator, "fetch_omlx_models", side_effect=errno65_err),
            mock.patch.object(never_mgr, "_run_docker") as docker_mock,
        ):
            with self.assertRaises(RuntimeError):
                never_mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            docker_mock.assert_not_called()

        # mode=always uses docker directly without calling direct HTTP
        always_cfg = deploy_server.DeployConfig(
            **{**deploy_server.dataclasses.asdict(cfg), "omlx_check_via_docker": "always"}
        )
        always_mgr = deploy_server.DeployManager(always_cfg, validator_module=validator)
        with (
            mock.patch.object(validator, "fetch_omlx_models") as direct_mock,
            mock.patch.object(always_mgr, "_run_docker", return_value=docker_ok) as docker_mock,
        ):
            models = always_mgr.fetch_omlx_models("http://192.168.0.4:8000/v1")
            self.assertEqual(models, ["GLM-5.3-Flash-oQ2e-mtp", "Muse-Glimmer-1.5-30B-oQ4e"])
            direct_mock.assert_not_called()
            docker_mock.assert_called_once()


if __name__ == "__main__":
    unittest.main()
