#!/usr/bin/env python3
"""Validate services/aigateway/config.yaml statically and against Atlas oMLX.

Supports PyYAML when available and falls back to Ruby's stdlib Psych parser
(available by default on macOS) so Axis can run validations without extra
Python packages. Both parsers reject duplicate YAML keys and disallowed tags.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

ALLOWED_MODES = {
    "chat",
    "completion",
    "embedding",
    "image_generation",
    "audio_transcription",
    "audio_speech",
    "rerank",
    "moderation",
    "responses",
}

ATLAS_API_BASE_VALUES = {
    "os.environ/ATLAS_OPEN_API_BASE",
    "os.environ/ATLAS_API_BASE",
}

ALLOWED_LITERAL_API_KEYS = {"omlx-local"}

ENV_REF_RE = re.compile(r"^os\.environ/[A-Z][A-Z0-9_]*$")
MODEL_REF_RE = re.compile(r"^[a-z0-9_-]+/[^\s]+$")

RUBY_YAML_PARSER = r"""
require 'date'
require 'time'
require 'psych'
require 'json'

ALLOWED_TAGS = {
  'tag:yaml.org,2002:null' => true,
  'tag:yaml.org,2002:bool' => true,
  'tag:yaml.org,2002:int' => true,
  'tag:yaml.org,2002:float' => true,
  'tag:yaml.org,2002:str' => true,
  'tag:yaml.org,2002:seq' => true,
  'tag:yaml.org,2002:map' => true,
  'tag:yaml.org,2002:merge' => true,
  'tag:yaml.org,2002:timestamp' => true,
}.freeze

def validate_node(node)
  if node.respond_to?(:tag) && node.tag && !ALLOWED_TAGS.key?(node.tag)
    line = (node.respond_to?(:start_line) ? node.start_line : 0).to_i + 1
    abort("disallowed YAML tag #{node.tag.inspect} at line #{line}")
  end

  case node
  when Psych::Nodes::Stream, Psych::Nodes::Document, Psych::Nodes::Sequence
    (node.children || []).each { |child| validate_node(child) }
  when Psych::Nodes::Mapping
    seen = {}
    children = node.children || []
    idx = 0
    while idx < children.length
      key_node = children[idx]
      val_node = children[idx + 1]
      validate_node(key_node)
      validate_node(val_node) if val_node

      if key_node.is_a?(Psych::Nodes::Scalar)
        unless key_node.tag == 'tag:yaml.org,2002:merge' || (key_node.tag.nil? && key_node.value == '<<' && key_node.plain)
          key_val = key_node.value
          if seen.key?(key_val)
            line = (key_node.start_line || 0) + 1
            col = (key_node.start_column || 0) + 1
            abort("duplicate key #{key_val.inspect} at line #{line}, column #{col}")
          end
          seen[key_val] = true
        end
      end
      idx += 2
    end
  end
end

def json_safe(obj)
  case obj
  when Hash
    obj.each_with_object({}) { |(k, v), out| out[k.to_s] = json_safe(v) }
  when Array
    obj.map { |v| json_safe(v) }
  when Date, Time
    obj.iso8601
  else
    obj
  end
end

begin
  raw = STDIN.read
  stream = Psych.parse_stream(raw)
  validate_node(stream)
  class_loader = Psych::ClassLoader::Restricted.new(['Date', 'Time'], [])
  scanner = Psych::ScalarScanner.new(class_loader)
  visitor = Psych::Visitors::ToRuby.new(scanner, class_loader)
  docs = (stream.children || []).map { |doc| json_safe(visitor.accept(doc)) }
  puts JSON.generate(docs)
rescue Psych::SyntaxError => e
  abort("YAML syntax error: #{e.message}")
rescue Psych::DisallowedClass => e
  abort("disallowed YAML class: #{e.message}")
end
"""


class ConfigLoadError(ValueError):
    """Raised when a YAML configuration file cannot be loaded safely."""


def _load_yaml_with_pyyaml(raw_text: str) -> list[Any]:
    import yaml  # type: ignore[import-not-found]

    merge_key = object()

    class UniqueKeysLoader(yaml.SafeLoader):
        def __init__(self, stream: Any) -> None:
            super().__init__(stream)
            self._checked_nodes: set[Any] = set()

        def flatten_mapping(self, node: Any) -> None:
            if node not in self._checked_nodes:
                self._checked_nodes.add(node)
                seen_keys: set[Any] = set()
                for key_node, _ in node.value:
                    if key_node.tag == "tag:yaml.org,2002:merge":
                        key = merge_key
                    else:
                        key = self.construct_object(key_node)
                    try:
                        if key in seen_keys:
                            raise yaml.constructor.ConstructorError(
                                problem=f"duplicate key {key!r}",
                                problem_mark=key_node.start_mark,
                            )
                        seen_keys.add(key)
                    except TypeError as exc:
                        raise yaml.constructor.ConstructorError(
                            problem="unhashable key",
                            problem_mark=key_node.start_mark,
                        ) from exc
            super().flatten_mapping(node)

    try:
        return list(yaml.load_all(raw_text, Loader=UniqueKeysLoader))
    except yaml.YAMLError as exc:
        mark = getattr(exc, "problem_mark", None)
        location = f" (line {mark.line + 1}, col {mark.column + 1})" if mark else ""
        problem = getattr(exc, "problem", None) or str(exc)
        raise ConfigLoadError(f"Invalid YAML{location}: {problem}") from exc


def _load_yaml_with_ruby(raw_text: str) -> list[Any]:
    ruby = shutil.which("ruby")
    if not ruby:
        raise ConfigLoadError(
            "PyYAML is not installed and 'ruby' is unavailable for fallback parsing. "
            "Install PyYAML (`pip install pyyaml`)."
        )
    try:
        proc = subprocess.run(
            [ruby, "-e", RUBY_YAML_PARSER],
            input=raw_text,
            text=True,
            capture_output=True,
            timeout=10,
            check=False,
        )
    except subprocess.TimeoutExpired as exc:
        raise ConfigLoadError("YAML parser timed out after 10 seconds") from exc
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip() or "unknown Ruby YAML error"
        raise ConfigLoadError(f"Invalid YAML: {detail}")
    try:
        docs = json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise ConfigLoadError(f"YAML parser produced invalid JSON: {exc}") from exc
    if not isinstance(docs, list):
        raise ConfigLoadError("YAML parser did not return a document list")
    return docs


def load_yaml_strict(raw_text: str, *, parser: str = "auto") -> dict[str, Any]:
    """Parse a single YAML mapping document while rejecting duplicate keys."""
    if parser == "pyyaml":
        docs = _load_yaml_with_pyyaml(raw_text)
    elif parser == "ruby":
        docs = _load_yaml_with_ruby(raw_text)
    elif parser == "auto":
        try:
            docs = _load_yaml_with_pyyaml(raw_text)
        except ModuleNotFoundError:
            docs = _load_yaml_with_ruby(raw_text)
    else:
        raise ConfigLoadError(f"Unsupported YAML parser mode: {parser!r}")

    if not docs or docs[0] is None:
        raise ConfigLoadError("YAML configuration is empty")
    if len(docs) > 1:
        raise ConfigLoadError(f"Expected a single YAML document, found {len(docs)}")
    if not isinstance(docs[0], dict):
        raise ConfigLoadError("Top-level YAML value must be a mapping")
    return docs[0]


def _is_number(value: Any) -> bool:
    return isinstance(value, (int, float)) and not isinstance(value, bool)


def _is_positive_int(value: Any) -> bool:
    return isinstance(value, int) and not isinstance(value, bool) and value > 0


def validate_config_data(data: dict[str, Any]) -> tuple[list[str], list[str], list[dict[str, Any]]]:
    """Validate parsed LiteLLM config data.

    Returns (errors, warnings, models_summary).
    """
    errors: list[str] = []
    warnings: list[str] = []
    models_summary: list[dict[str, Any]] = []

    # 1. general_settings
    general = data.get("general_settings")
    if not isinstance(general, dict):
        errors.append("general_settings must be a mapping")
    else:
        for env_field in ("master_key", "database_url"):
            val = general.get(env_field)
            if not isinstance(val, str) or not ENV_REF_RE.match(val):
                errors.append(
                    f"general_settings.{env_field} must reference an environment variable "
                    f"(e.g. 'os.environ/...') instead of a literal value"
                )
        for sso_flag in (
            "disable_env_credential_login",
            "disable_password_login_when_sso_enabled",
            "auto_redirect_ui_login_to_sso",
        ):
            if general.get(sso_flag) is not True:
                errors.append(f"general_settings.{sso_flag} must be true to enforce Authentik SSO")

    # 2. litellm_settings & public_model_groups
    litellm_settings = data.get("litellm_settings")
    public_groups: list[str] = []
    if not isinstance(litellm_settings, dict):
        errors.append("litellm_settings must be a mapping")
    else:
        raw_groups = litellm_settings.get("public_model_groups")
        if not isinstance(raw_groups, list) or not raw_groups:
            errors.append("litellm_settings.public_model_groups must be a non-empty list")
        else:
            seen_groups: set[str] = set()
            for idx, group in enumerate(raw_groups):
                if not isinstance(group, str) or not group.strip():
                    errors.append(
                        f"litellm_settings.public_model_groups[{idx}] must be a non-empty string"
                    )
                    continue
                if group != group.strip():
                    errors.append(
                        f"litellm_settings.public_model_groups[{idx}] ({group!r}) has leading or trailing whitespace"
                    )
                if group in seen_groups:
                    errors.append(
                        f"litellm_settings.public_model_groups contains duplicate entry {group!r}"
                    )
                else:
                    seen_groups.add(group)
                    public_groups.append(group)

    # 3. model_list
    model_list = data.get("model_list")
    seen_model_names: set[str] = set()
    if not isinstance(model_list, list) or not model_list:
        errors.append("model_list must be a non-empty list")
    else:
        for idx, entry in enumerate(model_list):
            prefix = f"model_list[{idx}]"
            if not isinstance(entry, dict):
                errors.append(f"{prefix} must be a mapping")
                continue

            model_name = entry.get("model_name")
            if not isinstance(model_name, str) or not model_name.strip():
                errors.append(f"{prefix}.model_name must be a non-empty string")
                model_name_label = prefix
            else:
                model_name_label = f"{prefix} ({model_name!r})"
                if model_name != model_name.strip():
                    errors.append(
                        f"{model_name_label}.model_name has leading or trailing whitespace"
                    )
                if model_name in seen_model_names:
                    errors.append(f"Duplicate model_name {model_name!r} in model_list")
                else:
                    seen_model_names.add(model_name)

            params = entry.get("litellm_params")
            upstream_model = ""
            api_base = ""
            is_atlas = False
            omlx_model_id = ""
            if not isinstance(params, dict):
                errors.append(f"{model_name_label}.litellm_params must be a mapping")
            else:
                raw_model = params.get("model")
                raw_api_base = params.get("api_base")
                raw_api_key = params.get("api_key")

                if not isinstance(raw_api_key, str) or not raw_api_key.strip():
                    errors.append(
                        f"{model_name_label}.litellm_params.api_key must be a non-empty string"
                    )
                elif raw_api_key not in ALLOWED_LITERAL_API_KEYS and not ENV_REF_RE.match(
                    raw_api_key
                ):
                    errors.append(
                        f"{model_name_label}.litellm_params.api_key must be 'omlx-local' or an "
                        f"'os.environ/...' reference (do not commit literal API keys)"
                    )

                uses_omlx_key = raw_api_key == "omlx-local"
                if raw_api_base is None:
                    if uses_omlx_key:
                        errors.append(
                            f"{model_name_label}.litellm_params.api_base is required for Atlas oMLX "
                            f"models (use 'os.environ/ATLAS_OPEN_API_BASE')"
                        )
                elif not isinstance(raw_api_base, str) or not raw_api_base.strip():
                    errors.append(
                        f"{model_name_label}.litellm_params.api_base must be a non-empty string"
                    )
                else:
                    api_base = raw_api_base.strip()
                    is_atlas = api_base in ATLAS_API_BASE_VALUES or uses_omlx_key
                    if uses_omlx_key and api_base not in ATLAS_API_BASE_VALUES:
                        errors.append(
                            f"{model_name_label}.litellm_params.api_base ({api_base!r}) must use "
                            f"'os.environ/ATLAS_OPEN_API_BASE' (or 'os.environ/ATLAS_API_BASE') "
                            f"instead of a hardcoded host URL"
                        )

                if not isinstance(raw_model, str) or not MODEL_REF_RE.match(raw_model):
                    errors.append(
                        f"{model_name_label}.litellm_params.model must use '<provider>/<model-id>' "
                        f"format without spaces (e.g. 'openai/Qwen4-35B-A3B-oQ4e-mtp')"
                    )
                else:
                    upstream_model = raw_model
                    if is_atlas:
                        if not raw_model.startswith("openai/"):
                            errors.append(
                                f"{model_name_label}.litellm_params.model ({raw_model!r}) routes to "
                                f"Atlas ({api_base or 'omlx-local'}) and must start with 'openai/'"
                            )
                        else:
                            omlx_model_id = raw_model[len("openai/") :]
                            if "/" in omlx_model_id:
                                warnings.append(
                                    f"{model_name_label}: upstream model ID {omlx_model_id!r} contains '/'; "
                                    f"verify this exact ID appears in Atlas oMLX /v1/models "
                                    f"(oMLX often serves the local folder name without the HuggingFace org prefix)."
                                )

                if "temperature" in params:
                    temp = params["temperature"]
                    if not _is_number(temp) or not (0.0 <= float(temp) <= 2.0):
                        errors.append(
                            f"{model_name_label}.litellm_params.temperature must be between 0 and 2"
                        )
                if "top_p" in params:
                    top_p = params["top_p"]
                    if not _is_number(top_p) or not (0.0 < float(top_p) <= 1.0):
                        errors.append(
                            f"{model_name_label}.litellm_params.top_p must be in (0, 1]"
                        )
                for cost_field in ("input_cost_per_token", "output_cost_per_token"):
                    if cost_field in params:
                        cost = params[cost_field]
                        if not _is_number(cost) or float(cost) < 0.0:
                            errors.append(
                                f"{model_name_label}.litellm_params.{cost_field} must be a non-negative number"
                            )

            model_info = entry.get("model_info")
            mode = ""
            if model_info is not None:
                if not isinstance(model_info, dict):
                    errors.append(f"{model_name_label}.model_info must be a mapping")
                else:
                    if "mode" in model_info:
                        raw_mode = model_info["mode"]
                        if not isinstance(raw_mode, str) or raw_mode not in ALLOWED_MODES:
                            errors.append(
                                f"{model_name_label}.model_info.mode ({raw_mode!r}) must be one of "
                                f"{sorted(ALLOWED_MODES)}"
                            )
                        else:
                            mode = raw_mode
                    for token_field in ("max_input_tokens", "max_output_tokens", "max_tokens"):
                        if token_field in model_info and not _is_positive_int(
                            model_info[token_field]
                        ):
                            errors.append(
                                f"{model_name_label}.model_info.{token_field} must be a positive integer"
                            )
                    for bool_field in (
                        "supports_reasoning",
                        "supports_function_calling",
                        "supports_vision",
                        "supports_web_search",
                    ):
                        if bool_field in model_info and not isinstance(
                            model_info[bool_field], bool
                        ):
                            errors.append(
                                f"{model_name_label}.model_info.{bool_field} must be a boolean"
                            )
                    if "reasoning_effort_levels" in model_info:
                        levels = model_info["reasoning_effort_levels"]
                        if (
                            not isinstance(levels, list)
                            or not levels
                            or not all(isinstance(lvl, str) and lvl.strip() for lvl in levels)
                        ):
                            errors.append(
                                f"{model_name_label}.model_info.reasoning_effort_levels must be a "
                                f"non-empty list of strings"
                            )

            if isinstance(model_name, str) and model_name.strip():
                models_summary.append(
                    {
                        "model_name": model_name,
                        "upstream_model": upstream_model,
                        "api_base": api_base,
                        "is_atlas": is_atlas,
                        "omlx_model_id": omlx_model_id,
                        "mode": mode or "unspecified",
                    }
                )

    # 4. Cross-check public_model_groups <-> model_list
    if seen_model_names and public_groups:
        group_set = set(public_groups)
        missing_in_public = sorted(seen_model_names - group_set)
        unknown_in_public = sorted(group_set - seen_model_names)
        if missing_in_public:
            errors.append(
                "Models in model_list missing from litellm_settings.public_model_groups: "
                + ", ".join(repr(name) for name in missing_in_public)
            )
        if unknown_in_public:
            errors.append(
                "Entries in litellm_settings.public_model_groups not defined in model_list: "
                + ", ".join(repr(name) for name in unknown_in_public)
            )

    return errors, warnings, models_summary


def check_dependent_services(
    models_summary: list[dict[str, Any]],
    repo_root: Path,
    *,
    parser: str = "auto",
) -> list[str]:
    """Ensure models required by sibling NAL services still exist in model_list."""
    defined = {m["model_name"] for m in models_summary if m.get("model_name")}
    errors: list[str] = []

    guest_path = repo_root / "services" / "llm" / "guest-config.yaml"
    if guest_path.is_file():
        try:
            guest = load_yaml_strict(guest_path.read_text(encoding="utf-8"), parser=parser)
        except (OSError, ConfigLoadError) as exc:
            errors.append(f"Failed to parse dependent config {guest_path}: {exc}")
        else:
            referenced: list[tuple[str, str]] = []
            for idx, item in enumerate(guest.get("main_models") or []):
                if isinstance(item, dict) and isinstance(item.get("id"), str) and item["id"].strip():
                    referenced.append((f"main_models[{idx}].id", item["id"].strip()))
            fb = guest.get("fallback_model")
            if isinstance(fb, dict) and isinstance(fb.get("id"), str) and fb["id"].strip():
                referenced.append(("fallback_model.id", fb["id"].strip()))
            ig = guest.get("image_gen")
            if (
                isinstance(ig, dict)
                and ig.get("enabled") is True
                and isinstance(ig.get("model"), str)
                and ig["model"].strip()
            ):
                referenced.append(("image_gen.model", ig["model"].strip()))
            for field, model_id in referenced:
                if model_id not in defined:
                    errors.append(
                        f"Dependent service services/llm/guest-config.yaml ({field}) references "
                        f"model {model_id!r}, which is missing from services/aigateway/config.yaml"
                    )

    herald_path = repo_root / "services" / "threat-herald" / "threat-herald.yaml"
    if herald_path.is_file():
        try:
            herald = load_yaml_strict(herald_path.read_text(encoding="utf-8"), parser=parser)
        except (OSError, ConfigLoadError) as exc:
            errors.append(f"Failed to parse dependent config {herald_path}: {exc}")
        else:
            llm_cfg = herald.get("llm")
            if isinstance(llm_cfg, dict):
                herald_model = llm_cfg.get("model")
                if isinstance(herald_model, str) and herald_model.strip() and herald_model.strip() not in defined:
                    errors.append(
                        f"Dependent service services/threat-herald/threat-herald.yaml (llm.model) "
                        f"references model {herald_model.strip()!r}, which is missing from "
                        f"services/aigateway/config.yaml"
                    )

    return errors


def normalize_omlx_models_url(base_url: str) -> str:
    """Normalize an oMLX base URL into its /v1/models endpoint URL."""
    url = base_url.strip().rstrip("/")
    if url.endswith("/v1/models"):
        return url
    if url.endswith("/v1"):
        return f"{url}/models"
    return f"{url}/v1/models"


def fetch_omlx_models(
    omlx_url: str,
    *,
    api_key: str = "omlx-local",
    timeout: float = 10.0,
) -> list[str]:
    """Fetch available model IDs from Atlas oMLX GET /v1/models."""
    endpoint = normalize_omlx_models_url(omlx_url)
    headers = {"Accept": "application/json"}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    request = urllib.request.Request(endpoint, headers=headers, method="GET")
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            status = getattr(response, "status", 200)
            body = response.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as exc:
        raise RuntimeError(
            f"oMLX endpoint {endpoint} returned HTTP {exc.code}: {exc.reason}"
        ) from exc
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        raise RuntimeError(f"Failed to reach oMLX endpoint {endpoint}: {exc}") from exc

    if status != 200:
        raise RuntimeError(f"oMLX endpoint {endpoint} returned unexpected HTTP {status}")

    try:
        payload = json.loads(body)
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"oMLX endpoint {endpoint} returned invalid JSON: {exc}") from exc

    entries = payload.get("data") if isinstance(payload, dict) else None
    if not isinstance(entries, list):
        raise RuntimeError(f"oMLX response from {endpoint} missing 'data' model list")

    ids: list[str] = []
    for item in entries:
        if isinstance(item, dict) and isinstance(item.get("id"), str) and item["id"].strip():
            ids.append(item["id"].strip())
    return sorted(set(ids))


def validate_omlx_models(
    models_summary: list[dict[str, Any]],
    available_models: list[str],
) -> list[str]:
    """Verify every Atlas-routed model in config.yaml exists in oMLX /v1/models."""
    available_set = set(available_models)
    errors: list[str] = []
    for entry in models_summary:
        if not entry.get("is_atlas"):
            continue
        omlx_id = entry.get("omlx_model_id", "")
        if not omlx_id:
            continue
        if omlx_id not in available_set:
            hint = ""
            if "/" in omlx_id:
                tail = omlx_id.rsplit("/", 1)[-1]
                if tail in available_set:
                    hint = f" (did you mean 'openai/{tail}'?)"
            errors.append(
                f"Atlas model {entry['model_name']!r} references oMLX model ID {omlx_id!r}, "
                f"which is not present in Atlas oMLX /v1/models{hint}. "
                f"Available oMLX models: {available_models}"
            )
    return errors


def validate_config_file(
    config_path: Path,
    *,
    parser: str = "auto",
    omlx_url: str | None = None,
    omlx_api_key: str = "omlx-local",
    omlx_timeout: float = 10.0,
    check_dependents_repo_root: Path | None = None,
) -> dict[str, Any]:
    """Run full static validation, optional dependent checks, and optional live oMLX checks."""
    errors: list[str] = []
    warnings: list[str] = []
    models_summary: list[dict[str, Any]] = []
    omlx_available: list[str] = []
    omlx_checked = False

    try:
        raw_text = config_path.read_text(encoding="utf-8")
    except OSError as exc:
        return {
            "ok": False,
            "config_path": str(config_path),
            "errors": [f"Unable to read {config_path}: {exc}"],
            "warnings": [],
            "models": [],
            "omlx_checked": False,
            "omlx_available_models": [],
        }

    try:
        data = load_yaml_strict(raw_text, parser=parser)
    except ConfigLoadError as exc:
        return {
            "ok": False,
            "config_path": str(config_path),
            "errors": [str(exc)],
            "warnings": [],
            "models": [],
            "omlx_checked": False,
            "omlx_available_models": [],
        }

    errors, warnings, models_summary = validate_config_data(data)

    if check_dependents_repo_root is not None and not errors:
        errors.extend(
            check_dependent_services(models_summary, check_dependents_repo_root, parser=parser)
        )

    if omlx_url and not errors:
        omlx_checked = True
        try:
            omlx_available = fetch_omlx_models(
                omlx_url, api_key=omlx_api_key, timeout=omlx_timeout
            )
        except RuntimeError as exc:
            errors.append(str(exc))
        else:
            errors.extend(validate_omlx_models(models_summary, omlx_available))

    return {
        "ok": len(errors) == 0,
        "config_path": str(config_path),
        "errors": errors,
        "warnings": warnings,
        "models": models_summary,
        "omlx_checked": omlx_checked,
        "omlx_available_models": omlx_available,
    }


def _escape_md_code(value: str) -> str:
    return value.replace("|", "\\|").replace("`", "'")


def format_markdown_summary(result: dict[str, Any]) -> str:
    """Format validation results as Markdown for GitHub Step Summary."""
    lines = ["### AI Gateway `config.yaml` Validation", ""]
    status = "PASSED" if result["ok"] else "FAILED"
    lines.append(f"- **Status**: `{status}`")
    lines.append(f"- **Models configured**: `{len(result['models'])}`")
    if result["omlx_checked"]:
        lines.append(
            f"- **Atlas oMLX check**: Checked against `{len(result['omlx_available_models'])}` available model(s)"
        )
    lines.append("")

    if result["models"]:
        lines.extend(
            [
                "| Model Name (`aigateway.jaewook.dev`) | Upstream Model | Mode |",
                "| --- | --- | --- |",
            ]
        )
        for model in result["models"]:
            lines.append(
                f"| `{_escape_md_code(model['model_name'])}` | "
                f"`{_escape_md_code(model['upstream_model'])}` | "
                f"`{_escape_md_code(model['mode'])}` |"
            )
        lines.append("")

    if result["warnings"]:
        lines.append("#### Warnings")
        for warn in result["warnings"]:
            lines.append(f"- {warn}")
        lines.append("")

    if result["errors"]:
        lines.append("#### Errors")
        for err in result["errors"]:
            lines.append(f"- {err}")
        lines.append("")

    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    repo_root = Path(__file__).resolve().parents[3]
    default_config = Path(__file__).resolve().parents[1] / "config.yaml"
    parser = argparse.ArgumentParser(
        description="Validate services/aigateway/config.yaml statically and optionally against Atlas oMLX."
    )
    parser.add_argument(
        "config",
        nargs="?",
        default=str(default_config),
        help=f"Path to LiteLLM config.yaml (default: {default_config})",
    )
    parser.add_argument(
        "--parser",
        choices=("auto", "pyyaml", "ruby"),
        default="auto",
        help="YAML parser backend (default: auto)",
    )
    parser.add_argument(
        "--check-dependents",
        action="store_true",
        help="Verify models referenced by services/llm/guest-config.yaml and services/threat-herald/threat-herald.yaml exist",
    )
    parser.add_argument(
        "--check-omlx-url",
        default=os.environ.get("OMLX_API_BASE", ""),
        help="Atlas oMLX base URL (e.g. http://192.168.0.4:8000/v1) to verify models exist",
    )
    parser.add_argument(
        "--omlx-api-key",
        default=os.environ.get("OMLX_API_KEY", "omlx-local"),
        help="Bearer API key for Atlas oMLX /v1/models (default: omlx-local)",
    )
    parser.add_argument(
        "--omlx-timeout",
        type=float,
        default=10.0,
        help="Timeout in seconds for oMLX /v1/models request (default: 10)",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="Output machine-readable JSON",
    )
    parser.add_argument(
        "--summary-markdown",
        default="",
        help="Write a Markdown summary to this file path (e.g. $GITHUB_STEP_SUMMARY)",
    )
    args = parser.parse_args(argv)

    result = validate_config_file(
        Path(args.config),
        parser=args.parser,
        omlx_url=args.check_omlx_url or None,
        omlx_api_key=args.omlx_api_key,
        omlx_timeout=args.omlx_timeout,
        check_dependents_repo_root=repo_root if args.check_dependents else None,
    )

    if args.summary_markdown:
        summary_path = Path(args.summary_markdown)
        with summary_path.open("a", encoding="utf-8") as fh:
            fh.write(format_markdown_summary(result) + "\n")

    if args.json:
        print(json.dumps(result, indent=2, ensure_ascii=False))
    else:
        status = "PASS" if result["ok"] else "FAIL"
        print(f"[{status}] {result['config_path']} ({len(result['models'])} model(s))")
        for model in result["models"]:
            print(f"  - {model['model_name']} -> {model['upstream_model']} ({model['mode']})")
        for warn in result["warnings"]:
            print(f"  [WARN] {warn}", file=sys.stderr)
        for err in result["errors"]:
            print(f"  [ERROR] {err}", file=sys.stderr)

    return 0 if result["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
