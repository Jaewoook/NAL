"""Unit tests for services/aigateway/scripts/validate-config.py."""

from __future__ import annotations

import importlib.machinery
import importlib.util
import io
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

SCRIPT_PATH = Path(__file__).resolve().parent / "validate-config.py"
REPO_CONFIG_PATH = Path(__file__).resolve().parents[1] / "config.yaml"


def load_validator_module():
    module_name = "validate_config"
    loader = importlib.machinery.SourceFileLoader(module_name, str(SCRIPT_PATH))
    spec = importlib.util.spec_from_loader(module_name, loader)
    assert spec is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[module_name] = module
    try:
        loader.exec_module(module)
    except BaseException:
        sys.modules.pop(module_name, None)
        raise
    return module


validator = load_validator_module()

VALID_CONFIG_YAML = """\
general_settings:
  master_key: "os.environ/LITELLM_MASTER_KEY"
  database_url: "os.environ/DATABASE_URL"
  disable_env_credential_login: true
  disable_password_login_when_sso_enabled: true
  auto_redirect_ui_login_to_sso: true

litellm_settings:
  public_model_groups:
    - "Qwen 4 35B A3B (4Bit)"

model_list:
  - model_name: "Qwen 4 35B A3B (4Bit)"
    litellm_params:
      model: "openai/Qwen4-35B-A3B-oQ4e-mtp"
      api_base: "os.environ/ATLAS_OPEN_API_BASE"
      api_key: "omlx-local"
      temperature: 0.6
      top_p: 0.95
      input_cost_per_token: 0.00000075
      output_cost_per_token: 0.00000375
    model_info:
      mode: "chat"
      max_input_tokens: 131072
      max_output_tokens: 16384
      supports_reasoning: true
      supports_function_calling: true
      supports_vision: true
      reasoning_effort_levels: ["none", "low", "high", "xhigh"]
"""


class ValidateConfigTest(unittest.TestCase):
    def write_temp_config(self, content: str) -> Path:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        path = Path(tmp.name) / "config.yaml"
        path.write_text(content, encoding="utf-8")
        return path

    def test_real_repo_config_passes(self) -> None:
        repo_root = Path(__file__).resolve().parents[3]
        result = validator.validate_config_file(
            REPO_CONFIG_PATH, check_dependents_repo_root=repo_root
        )
        self.assertTrue(result["ok"], result["errors"])
        self.assertGreaterEqual(len(result["models"]), 1)

    def test_accepts_yaml_date_scalars_and_cloud_models_without_api_base(self) -> None:
        extended = VALID_CONFIG_YAML.replace(
            '    - "Qwen 4 35B A3B (4Bit)"',
            '    - "Qwen 4 35B A3B (4Bit)"\n    - "Cloud Claude"',
        ) + (
            '\n  - model_name: "Cloud Claude"\n'
            '    litellm_params:\n'
            '      model: "anthropic/claude-sonnet-4"\n'
            '      api_key: "os.environ/ANTHROPIC_API_KEY"\n'
            '    model_info:\n'
            '      mode: "chat"\n'
            '      released_on: 2026-12-30\n'
        )
        path = self.write_temp_config(extended)
        res = validator.validate_config_file(path)
        self.assertTrue(res["ok"], res["errors"])
        self.assertEqual(len(res["models"]), 2)

    def test_rejects_hardcoded_atlas_ip_with_omlx_key(self) -> None:
        bad = VALID_CONFIG_YAML.replace(
            '"os.environ/ATLAS_OPEN_API_BASE"',
            '"http://192.168.0.4:8000/v1"',
        )
        res = validator.validate_config_file(self.write_temp_config(bad))
        self.assertFalse(res["ok"])
        self.assertTrue(
            any("hardcoded host URL" in err for err in res["errors"]),
            res["errors"],
        )

    def test_dependent_service_check_catches_removed_model(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        guest = root / "services" / "llm" / "guest-config.yaml"
        guest.parent.mkdir(parents=True)
        guest.write_text('main_models:\n  - id: "Missing Guest Model"\n', encoding="utf-8")
        herald = root / "services" / "threat-herald" / "threat-herald.yaml"
        herald.parent.mkdir(parents=True)
        herald.write_text('llm:\n  model: "Missing Herald Model"\n', encoding="utf-8")

        cfg = root / "config.yaml"
        cfg.write_text(VALID_CONFIG_YAML, encoding="utf-8")
        res = validator.validate_config_file(cfg, check_dependents_repo_root=root)
        self.assertFalse(res["ok"])
        self.assertTrue(any("guest-config.yaml" in err for err in res["errors"]), res["errors"])
        self.assertTrue(any("threat-herald.yaml" in err for err in res["errors"]), res["errors"])

    def test_valid_config_passes_with_available_parsers(self) -> None:
        path = self.write_temp_config(VALID_CONFIG_YAML)
        parsers = []
        try:
            import yaml  # noqa: F401

            parsers.append("pyyaml")
        except ModuleNotFoundError:
            pass
        if shutil.which("ruby"):
            parsers.append("ruby")
        self.assertTrue(parsers, "Expected at least PyYAML or Ruby to be available")

        for backend in parsers:
            with self.subTest(backend=backend):
                res = validator.validate_config_file(path, parser=backend)
                self.assertTrue(res["ok"], res["errors"])
                self.assertEqual(len(res["models"]), 1)
                self.assertEqual(res["models"][0]["omlx_model_id"], "Qwen4-35B-A3B-oQ4e-mtp")

    def test_rejects_duplicate_yaml_keys(self) -> None:
        dup_yaml = VALID_CONFIG_YAML + "\nlitellm_settings:\n  public_model_groups: []\n"
        path = self.write_temp_config(dup_yaml)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(any("duplicate key" in err for err in res["errors"]), res["errors"])

    def test_rejects_disallowed_yaml_tags(self) -> None:
        tagged = "evil: !ruby/object:Object {}\n"
        path = self.write_temp_config(tagged)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(res["errors"])

    def test_rejects_missing_public_model_groups_entry(self) -> None:
        bad = VALID_CONFIG_YAML.replace(
            '  - model_name: "Qwen 4 35B A3B (4Bit)"',
            '  - model_name: "Extra Model"\n'
            '    litellm_params:\n'
            '      model: "openai/Extra-Model"\n'
            '      api_base: "os.environ/ATLAS_OPEN_API_BASE"\n'
            '      api_key: "omlx-local"\n'
            '  - model_name: "Qwen 4 35B A3B (4Bit)"',
        )
        path = self.write_temp_config(bad)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(
            any("missing from litellm_settings.public_model_groups" in err for err in res["errors"]),
            res["errors"],
        )

    def test_rejects_unknown_public_model_groups_entry(self) -> None:
        bad = VALID_CONFIG_YAML.replace(
            '    - "Qwen 4 35B A3B (4Bit)"',
            '    - "Qwen 4 35B A3B (4Bit)"\n    - "Typo Model"',
        )
        path = self.write_temp_config(bad)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(
            any("not defined in model_list" in err for err in res["errors"]),
            res["errors"],
        )

    def test_rejects_duplicate_model_name(self) -> None:
        bad = VALID_CONFIG_YAML + (
            '\n  - model_name: "Qwen 4 35B A3B (4Bit)"\n'
            '    litellm_params:\n'
            '      model: "openai/Qwen4-35B-A3B-oQ4e-mtp"\n'
            '      api_base: "os.environ/ATLAS_OPEN_API_BASE"\n'
            '      api_key: "omlx-local"\n'
        )
        path = self.write_temp_config(bad)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(any("Duplicate model_name" in err for err in res["errors"]), res["errors"])

    def test_rejects_atlas_model_without_openai_prefix(self) -> None:
        bad = VALID_CONFIG_YAML.replace(
            '"openai/Qwen4-35B-A3B-oQ4e-mtp"',
            '"mlx-community/Qwen4-35B-A3B-oQ4e-mtp"',
        )
        path = self.write_temp_config(bad)
        res = validator.validate_config_file(path)
        self.assertFalse(res["ok"])
        self.assertTrue(any("must start with 'openai/'" in err for err in res["errors"]), res["errors"])

    def test_warns_on_org_prefixed_atlas_model_and_hints_in_omlx_check(self) -> None:
        org_prefixed = VALID_CONFIG_YAML.replace(
            '"openai/Qwen4-35B-A3B-oQ4e-mtp"',
            '"openai/mlx-community/Qwen4-35B-A3B-oQ4e-mtp"',
        )
        path = self.write_temp_config(org_prefixed)
        res = validator.validate_config_file(path)
        self.assertTrue(res["ok"], res["errors"])
        self.assertTrue(any("contains '/'" in w for w in res["warnings"]), res["warnings"])

        omlx_errors = validator.validate_omlx_models(
            res["models"], ["Qwen4-35B-A3B-oQ4e-mtp"]
        )
        self.assertEqual(len(omlx_errors), 1)
        self.assertIn("did you mean 'openai/Qwen4-35B-A3B-oQ4e-mtp'", omlx_errors[0])

    def test_rejects_literal_secret_in_api_key_or_master_key(self) -> None:
        bad_api_key = VALID_CONFIG_YAML.replace('"omlx-local"', '"literal-non-env-value"')
        res1 = validator.validate_config_file(self.write_temp_config(bad_api_key))
        self.assertFalse(res1["ok"])
        self.assertTrue(any("api_key" in err for err in res1["errors"]), res1["errors"])

        bad_master = VALID_CONFIG_YAML.replace(
            '"os.environ/LITELLM_MASTER_KEY"', '"hardcoded-master"'
        )
        res2 = validator.validate_config_file(self.write_temp_config(bad_master))
        self.assertFalse(res2["ok"])
        self.assertTrue(any("master_key" in err for err in res2["errors"]), res2["errors"])

    def test_rejects_disabled_sso_flags(self) -> None:
        bad = VALID_CONFIG_YAML.replace(
            "auto_redirect_ui_login_to_sso: true",
            "auto_redirect_ui_login_to_sso: false",
        )
        res = validator.validate_config_file(self.write_temp_config(bad))
        self.assertFalse(res["ok"])
        self.assertTrue(any("auto_redirect_ui_login_to_sso" in err for err in res["errors"]))

    def test_live_omlx_http_check(self) -> None:
        captured_requests: list[tuple[str, str]] = []

        class FakeResponse:
            status = 200

            def __init__(self, payload: dict) -> None:
                self._raw = json.dumps(payload).encode("utf-8")

            def read(self) -> bytes:
                return self._raw

            def __enter__(self) -> "FakeResponse":
                return self

            def __exit__(self, *args: object) -> None:
                pass

        def fake_urlopen(request: object, timeout: float = 10.0) -> FakeResponse:
            url = getattr(request, "full_url", "")
            auth = request.get_header("Authorization", "") if hasattr(request, "get_header") else ""
            captured_requests.append((url, auth))
            return FakeResponse({"object": "list", "data": [{"id": "Qwen4-35B-A3B-oQ4e-mtp"}]})

        url = "http://192.168.0.4:8000/v1"
        path = self.write_temp_config(VALID_CONFIG_YAML)
        with mock.patch.object(validator.urllib.request, "urlopen", side_effect=fake_urlopen):
            res = validator.validate_config_file(path, omlx_url=url, omlx_api_key="omlx-local")
            self.assertTrue(res["ok"], res["errors"])
            self.assertTrue(res["omlx_checked"])
            self.assertEqual(res["omlx_available_models"], ["Qwen4-35B-A3B-oQ4e-mtp"])
            self.assertEqual(
                captured_requests,
                [("http://192.168.0.4:8000/v1/models", "Bearer omlx-local")],
            )

            missing_yaml = VALID_CONFIG_YAML.replace(
                "openai/Qwen4-35B-A3B-oQ4e-mtp", "openai/Not-Downloaded-Yet"
            )
            res_missing = validator.validate_config_file(
                self.write_temp_config(missing_yaml), omlx_url=url
            )
            self.assertFalse(res_missing["ok"])
            self.assertTrue(
                any("Not-Downloaded-Yet" in err for err in res_missing["errors"]),
                res_missing["errors"],
            )

    def test_markdown_summary_renders_table(self) -> None:
        path = self.write_temp_config(VALID_CONFIG_YAML)
        res = validator.validate_config_file(path)
        md = validator.format_markdown_summary(res)
        self.assertIn("`PASSED`", md)
        self.assertIn("`Qwen 4 35B A3B (4Bit)`", md)
        self.assertIn("`openai/Qwen4-35B-A3B-oQ4e-mtp`", md)


if __name__ == "__main__":
    unittest.main()
