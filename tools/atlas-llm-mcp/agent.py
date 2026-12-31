"""Reusable async tool-calling agent engine for Atlas LLM MCP.

Provides a lightweight ReAct / OpenAI function-calling loop over httpx so the
local stdio MCP server (`local_server.py`) can offload multi-step workspace
tasks to local LLMs on Atlas via NAL AI Gateway (LiteLLM).
"""

from __future__ import annotations

import asyncio
import base64
import difflib
import fnmatch
import ipaddress
import json
import os
import re
import socket
from html.parser import HTMLParser
from pathlib import Path
from typing import Any, get_args
from urllib.parse import unquote, urljoin, urlparse

import httpx

from marker_client import MarkerClient, Mode

MAX_TOOL_OUTPUT_CHARS = 16_000
MAX_FILE_READ_LINES = 400
MAX_FETCH_BYTES = 512_000
MAX_IMAGE_BYTES = 10 * 1024 * 1024
MAX_FETCH_REDIRECTS = 5
SUPPORTED_IMAGE_MIMES = {"image/png", "image/jpeg", "image/webp", "image/gif"}
DEFAULT_SKIP_DIRS = {
    ".git",
    ".hg",
    ".svn",
    "node_modules",
    "__pycache__",
    ".venv",
    "venv",
    ".mypy_cache",
    ".pytest_cache",
    ".ruff_cache",
    "dist",
    "build",
}

_TOOL_CALL_TAG_RE = re.compile(r"<tool_call>\s*(\{.*?\})\s*</tool_call>", re.DOTALL)

ATLAS_SKILL_MD = """---
name: atlas-llm
description: >-
  Offload a coding, refactoring, test-writing, review, or research task to a
  local LLM hosted on Atlas via the `atlas-llm` MCP server. Use when the user
  invokes `/atlas-llm` or asks to delegate work to Atlas LLM / Qwen.
---

# Offload Task to Atlas LLM (`/atlas-llm`)

Delegate the user's requested task to a local model on Atlas via the connected `atlas-llm` MCP server, then review and report the result.

## Procedure

1. **Determine the task & model**:
   - Use the user's request following `/atlas-llm` as the task prompt. If no task was specified, ask the user what they want to offload.
   - If you don't know which models are authorized for the user's key in this session, call `list_models` on the `atlas-llm` MCP server first.
   - If the user did not specify a model, use the returned `default_model` if it is in `models`, otherwise pick the first model listed in `models` (e.g., `Qwen 3.8 Flash Next (4Bit)`).

2. **Choose the right `atlas-llm` MCP tool**:
   - **Workspace edits or PDF tasks**: Call `run_agent_task` with:
     - `task`: clear, self-contained instructions including relevant file paths and acceptance criteria.
     - `workspace`: the absolute path to the current workspace root.
     - `model`: selected Atlas model.
     - `images`: optional list of local image paths, `data:` URIs, or HTTP(S) image URLs for visual context (the agent can also call `view_image` for workspace images).
     - `allow_shell`: `false` by default; set to `true` only if the user explicitly asked Atlas LLM to run commands/tests.
     - For PDF tasks, include the PDF path relative to `workspace` and ask Atlas to use `convert_pdf`.
   - **Remote stateless edits (when only `agent_task` is available)**:
     - Read only the specific files relevant to the task and pass them in `files={relative_path: content}` to `agent_task`.
     - Inspect the returned `diffs` / `updated_files` and apply approved changes to the workspace.
   - **Pure Q&A, review, summarization, or brainstorming (no file edits needed)**:
     - Call `chat_completion` (passing optional `images=[...]` for screenshots/diagrams) or `multi_turn_chat` (supports OpenAI multimodal `content` arrays with `image_url`, including local file paths).

3. **Verify and summarize**:
   - After Atlas LLM finishes, review any modified files (or diffs) for correctness.
   - If code was modified and tests exist, run a quick verification or report what needs verification.
   - Present a concise summary to the user including:
     - Which Atlas model ran the task
     - Files created/modified (if any)
     - Key results and token usage reported by `atlas-llm`
"""


def format_completion(data: dict[str, Any]) -> str:
    """Format an OpenAI-compatible chat completion response with optional reasoning and usage."""
    choices = data.get("choices") or []
    if not choices:
        return json.dumps(data, ensure_ascii=False, indent=2)

    message = choices[0].get("message") or {}
    content = message.get("content") or ""
    reasoning = message.get("reasoning_content") or ""
    usage = data.get("usage") or {}
    model = data.get("model") or ""

    parts: list[str] = []
    if reasoning and "<think>" not in content:
        parts.append(f"<think>\n{reasoning}\n</think>")
    if content:
        parts.append(content)

    footer_items: list[str] = []
    if model:
        footer_items.append(f"model={model}")
    if usage:
        prompt_tokens = usage.get("prompt_tokens")
        completion_tokens = usage.get("completion_tokens")
        if prompt_tokens is not None and completion_tokens is not None:
            footer_items.append(f"tokens={prompt_tokens}in/{completion_tokens}out")

    body = "\n\n".join(parts).strip()
    if footer_items:
        return f"{body}\n\n---\n[{', '.join(footer_items)}]"
    return body


class _HTMLTextExtractor(HTMLParser):
    """Minimal HTML-to-text converter for web fetch results."""

    _SKIP_TAGS = {"script", "style", "noscript", "svg"}

    def __init__(self) -> None:
        super().__init__()
        self._skip_depth = 0
        self._chunks: list[str] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag.lower() in self._SKIP_TAGS:
            self._skip_depth += 1

    def handle_endtag(self, tag: str) -> None:
        if tag.lower() in self._SKIP_TAGS and self._skip_depth > 0:
            self._skip_depth -= 1

    def handle_data(self, data: str) -> None:
        if self._skip_depth == 0:
            text = data.strip()
            if text:
                self._chunks.append(text)

    def get_text(self) -> str:
        return "\n".join(self._chunks)


def safe_workspace_path(workspace: Path, rel_path: str) -> Path:
    """Resolve `rel_path` inside `workspace`, rejecting path traversal escapes."""
    root = workspace.resolve()
    candidate = (root / rel_path).resolve()
    if not candidate.is_relative_to(root):
        raise ValueError(f"Path '{rel_path}' escapes workspace root.")
    return candidate


def _truncate(text: str, limit: int = MAX_TOOL_OUTPUT_CHARS) -> str:
    if len(text) <= limit:
        return text
    omitted = len(text) - limit
    return f"{text[:limit]}\n... [truncated {omitted} chars]"


def _detect_image_mime(raw: bytes) -> str | None:
    """Detect supported image MIME type from magic bytes."""
    if raw.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if raw.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if raw.startswith((b"GIF87a", b"GIF89a")):
        return "image/gif"
    if len(raw) >= 12 and raw[:4] == b"RIFF" and raw[8:12] == b"WEBP":
        return "image/webp"
    return None


def _encode_image_bytes(raw: bytes, source_label: str) -> tuple[str, str]:
    """Validate image bytes and return (mime_type, data_url)."""
    if len(raw) > MAX_IMAGE_BYTES:
        raise ValueError(
            f"Image '{source_label}' exceeds maximum size of {MAX_IMAGE_BYTES} bytes."
        )
    mime = _detect_image_mime(raw)
    if not mime:
        raise ValueError(
            f"Unsupported or unrecognized image format for '{source_label}' "
            "(supported: PNG, JPEG, WebP, GIF)."
        )
    b64 = base64.b64encode(raw).decode("ascii")
    return mime, f"data:{mime};base64,{b64}"


def _encode_local_image(
    image_ref: str,
    *,
    workspace: Path | None = None,
    allow_outside_workspace: bool = True,
) -> tuple[str, str, int, Path]:
    """Read and base64-encode a local image file, returning (mime, data_url, size, resolved_path)."""
    raw_path = image_ref
    if raw_path.startswith("file://"):
        parsed = urlparse(raw_path)
        if parsed.netloc not in ("", "localhost"):
            raise ValueError(f"Unsupported file URI host '{parsed.netloc}' in '{image_ref}'.")
        raw_path = unquote(parsed.path)

    if workspace is not None and not allow_outside_workspace:
        resolved = safe_workspace_path(workspace, raw_path)
    elif workspace is not None:
        expanded = Path(raw_path).expanduser()
        resolved = expanded.resolve() if expanded.is_absolute() else (workspace.resolve() / expanded).resolve()
    else:
        resolved = Path(raw_path).expanduser().resolve()

    if not resolved.exists():
        raise ValueError(f"Image file does not exist: '{image_ref}'.")
    if not resolved.is_file():
        raise ValueError(f"Image path is not a file: '{image_ref}'.")

    size = resolved.stat().st_size
    if size > MAX_IMAGE_BYTES:
        raise ValueError(
            f"Image '{image_ref}' is {size} bytes, exceeding maximum of {MAX_IMAGE_BYTES} bytes."
        )
    raw = resolved.read_bytes()
    mime, data_url = _encode_image_bytes(raw, image_ref)
    return mime, data_url, len(raw), resolved


async def _fetch_remote_image(url: str, *, allow_private_urls: bool = False) -> tuple[str, str]:
    """Fetch an HTTP/HTTPS image with SSRF protection and size cap, returning (mime, data_url)."""
    current_url = url.strip()
    async with httpx.AsyncClient(timeout=20.0, follow_redirects=False) as client:
        for _hop in range(MAX_FETCH_REDIRECTS + 1):
            await _validate_fetch_url_async(current_url, allow_private_urls=allow_private_urls)
            async with client.stream(
                "GET",
                current_url,
                headers={"User-Agent": "atlas-llm-mcp/1.0"},
            ) as resp:
                if resp.is_redirect and resp.headers.get("location"):
                    if _hop >= MAX_FETCH_REDIRECTS:
                        raise ValueError(f"Too many redirects (>{MAX_FETCH_REDIRECTS}).")
                    current_url = urljoin(current_url, resp.headers["location"])
                    continue

                resp.raise_for_status()
                chunks: list[bytes] = []
                total_bytes = 0
                async for chunk in resp.aiter_bytes():
                    total_bytes += len(chunk)
                    if total_bytes > MAX_IMAGE_BYTES:
                        raise ValueError(
                            f"Remote image '{url}' exceeds maximum size of {MAX_IMAGE_BYTES} bytes."
                        )
                    chunks.append(chunk)
                raw = b"".join(chunks)
                break
        else:
            raise ValueError(f"Too many redirects (>{MAX_FETCH_REDIRECTS}).")

    return _encode_image_bytes(raw, url)


async def resolve_image_url(
    image_ref: str,
    *,
    workspace: Path | None = None,
    allow_outside_workspace: bool = True,
    allow_private_urls: bool = False,
) -> str:
    """Resolve a local path, file:// URI, data: URI, or HTTP(S) URL into a data: URI."""
    ref = image_ref.strip()
    if not ref:
        raise ValueError("Image reference must be non-empty.")

    if ref.lower().startswith("data:"):
        header, sep, b64_payload = ref.partition(",")
        if not sep or ";base64" not in header.lower():
            raise ValueError("Data URI must be base64-encoded (e.g. 'data:image/png;base64,...').")
        mime = header[5:].split(";", 1)[0].strip().lower()
        if mime == "image/jpg":
            mime = "image/jpeg"
            ref = f"data:image/jpeg;base64,{b64_payload}"
        if mime not in SUPPORTED_IMAGE_MIMES:
            raise ValueError(
                f"Unsupported data URI MIME type '{mime}' (supported: {', '.join(sorted(SUPPORTED_IMAGE_MIMES))})."
            )
        estimated_bytes = (len(b64_payload.strip()) * 3) // 4
        if estimated_bytes > MAX_IMAGE_BYTES:
            raise ValueError(f"Data URI image exceeds maximum size of {MAX_IMAGE_BYTES} bytes.")
        return ref

    parsed = urlparse(ref)
    if parsed.scheme in ("http", "https"):
        _, data_url = await _fetch_remote_image(ref, allow_private_urls=allow_private_urls)
        return data_url

    _, data_url, _, _ = _encode_local_image(
        ref,
        workspace=workspace,
        allow_outside_workspace=allow_outside_workspace,
    )
    return data_url


async def build_user_content(
    text: str,
    images: list[str] | None = None,
    *,
    workspace: Path | None = None,
    allow_outside_workspace: bool = True,
    allow_private_urls: bool = False,
) -> str | list[dict[str, Any]]:
    """Build OpenAI user message content (plain str if no images, multimodal parts list otherwise)."""
    if not images:
        return text
    parts: list[dict[str, Any]] = [{"type": "text", "text": text}]
    for image_ref in images:
        data_url = await resolve_image_url(
            image_ref,
            workspace=workspace,
            allow_outside_workspace=allow_outside_workspace,
            allow_private_urls=allow_private_urls,
        )
        parts.append({"type": "image_url", "image_url": {"url": data_url}})
    return parts


async def normalize_messages_for_multimodal(
    messages: list[dict[str, Any]],
    *,
    allow_private_urls: bool = False,
) -> list[dict[str, Any]]:
    """Normalize OpenAI-format messages, auto-encoding local/remote image_url references to data: URIs."""
    normalized: list[dict[str, Any]] = []
    for raw_msg in messages:
        msg = dict(raw_msg)
        content = msg.get("content")
        if isinstance(content, list):
            new_parts: list[Any] = []
            for part in content:
                if isinstance(part, dict) and part.get("type") == "image_url":
                    img_field = part.get("image_url")
                    if isinstance(img_field, str):
                        resolved_url = await resolve_image_url(
                            img_field,
                            allow_outside_workspace=True,
                            allow_private_urls=allow_private_urls,
                        )
                        new_parts.append({"type": "image_url", "image_url": {"url": resolved_url}})
                    elif isinstance(img_field, dict) and isinstance(img_field.get("url"), str):
                        img_copy = dict(img_field)
                        img_copy["url"] = await resolve_image_url(
                            img_field["url"],
                            allow_outside_workspace=True,
                            allow_private_urls=allow_private_urls,
                        )
                        part_copy = dict(part)
                        part_copy["image_url"] = img_copy
                        new_parts.append(part_copy)
                    else:
                        new_parts.append(part)
                else:
                    new_parts.append(part)
            msg["content"] = new_parts
        normalized.append(msg)
    return normalized


def _is_blocked_ip(ip_str: str) -> bool:
    try:
        ip = ipaddress.ip_address(ip_str)
    except ValueError:
        return True
    return (
        ip.is_private
        or ip.is_loopback
        or ip.is_link_local
        or ip.is_multicast
        or ip.is_reserved
        or ip.is_unspecified
    )


def _validate_fetch_url(url: str, allow_private_urls: bool = False) -> None:
    parsed = urlparse(url)
    if parsed.scheme not in ("http", "https"):
        raise ValueError("Only http:// and https:// URLs are supported.")
    hostname = parsed.hostname
    if not hostname:
        raise ValueError("URL must include a valid hostname.")

    if allow_private_urls:
        return

    lower_host = hostname.lower()
    if lower_host in ("localhost", "localhost.localdomain") or lower_host.endswith(".local"):
        raise ValueError(f"Fetching local/private host '{hostname}' is not allowed.")

    # Direct IP literal check
    try:
        ipaddress.ip_address(hostname)
        if _is_blocked_ip(hostname):
            raise ValueError(f"Fetching private/loopback IP '{hostname}' is not allowed.")
        return
    except ValueError as exc:
        if "not allowed" in str(exc):
            raise

    # Resolve DNS and ensure no private/loopback addresses
    try:
        infos = socket.getaddrinfo(hostname, parsed.port or (443 if parsed.scheme == "https" else 80))
    except socket.gaierror as exc:
        raise ValueError(f"Failed to resolve host '{hostname}': {exc}") from exc

    for info in infos:
        sockaddr = info[4]
        if sockaddr and _is_blocked_ip(sockaddr[0]):
            raise ValueError(f"Host '{hostname}' resolved to blocked private/loopback IP '{sockaddr[0]}'.")


def build_tool_schemas(
    allow_shell: bool = False, allow_web_fetch: bool = True, allow_marker: bool = False
) -> list[dict[str, Any]]:
    """Build OpenAI-format tool definitions for the agent loop."""
    tools: list[dict[str, Any]] = [
        {
            "type": "function",
            "function": {
                "name": "list_files",
                "description": "List files and directories inside the workspace.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {
                            "type": "string",
                            "description": "Relative directory path inside workspace (default '.').",
                        },
                        "max_depth": {
                            "type": "integer",
                            "description": "Maximum directory traversal depth (1-5, default 3).",
                        },
                    },
                },
            },
        },
        {
            "type": "function",
            "function": {
                "name": "read_file",
                "description": "Read numbered lines from a text file in the workspace.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "Relative path to the file."},
                        "start_line": {
                            "type": "integer",
                            "description": "1-based starting line number (default 1).",
                        },
                        "end_line": {
                            "type": "integer",
                            "description": "1-based ending line number inclusive (default 250).",
                        },
                    },
                    "required": ["path"],
                },
            },
        },
        {
            "type": "function",
            "function": {
                "name": "edit_file",
                "description": "Replace an exact contiguous text block in an existing file.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "Relative path to the file."},
                        "target": {"type": "string", "description": "Exact existing text to replace."},
                        "replacement": {"type": "string", "description": "Replacement text."},
                        "replace_all": {
                            "type": "boolean",
                            "description": "Replace all occurrences instead of requiring a unique match (default false).",
                        },
                    },
                    "required": ["path", "target", "replacement"],
                },
            },
        },
        {
            "type": "function",
            "function": {
                "name": "write_file",
                "description": "Create a new file or overwrite an existing file with full content.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "Relative path to the file."},
                        "content": {"type": "string", "description": "Full text content to write."},
                    },
                    "required": ["path", "content"],
                },
            },
        },
        {
            "type": "function",
            "function": {
                "name": "grep_files",
                "description": "Search for a regex or plain text pattern across workspace files.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "pattern": {"type": "string", "description": "Regex pattern to search for."},
                        "path": {
                            "type": "string",
                            "description": "Relative directory or file to search (default '.').",
                        },
                        "file_glob": {
                            "type": "string",
                            "description": "Filename glob filter, e.g. '*.py' (default '*').",
                        },
                        "max_results": {
                            "type": "integer",
                            "description": "Maximum matching lines to return (default 50).",
                        },
                    },
                    "required": ["pattern"],
                },
            },
        },
        {
            "type": "function",
            "function": {
                "name": "view_image",
                "description": "Load a workspace image file (PNG, JPEG, WebP, GIF) so you can visually inspect it.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {
                            "type": "string",
                            "description": "Relative path to the image file inside the workspace.",
                        },
                    },
                    "required": ["path"],
                },
            },
        },
    ]

    if allow_marker:
        tools.append(
            {
                "type": "function",
                "function": {
                    "name": "convert_pdf",
                    "description": (
                        "Convert a workspace PDF to Markdown through Marker MCP on Axis. Give path on the first call. "
                        "If queued, running or interrupted, call again with document_id and the original mode. To read more, use next_offset as offset."
                    ),
                    "parameters": {
                        "type": "object",
                        "properties": {
                            "path": {"type": "string", "description": "Path to a .pdf within the workspace."},
                            "mode": {"type": "string", "enum": list(get_args(Mode)),
                                     "description": (
                                         "Native Marker modes include vllm/surya/accurate for quality, balanced "
                                         "for adaptive OCR, fast/indra for speed, no_ocr for text only "
                                         "and auto for device defaults."
                                     )},
                            "document_id": {"type": "string", "description": "ID from a previous conversion call."},
                            "offset": {"type": "integer", "minimum": 0},
                        },
                    },
                },
            }
        )

    if allow_web_fetch:
        tools.append(
            {
                "type": "function",
                "function": {
                    "name": "fetch_url",
                    "description": "Fetch an HTTP/HTTPS URL and return its readable text content.",
                    "parameters": {
                        "type": "object",
                        "properties": {
                            "url": {"type": "string", "description": "HTTP or HTTPS URL to fetch."},
                            "max_chars": {
                                "type": "integer",
                                "description": "Maximum characters to return (default 12000).",
                            },
                        },
                        "required": ["url"],
                    },
                },
            }
        )

    if allow_shell:
        tools.append(
            {
                "type": "function",
                "function": {
                    "name": "run_command",
                    "description": "Execute a shell command inside the workspace directory.",
                    "parameters": {
                        "type": "object",
                        "properties": {
                            "command": {"type": "string", "description": "Shell command to run."},
                            "timeout_seconds": {
                                "type": "integer",
                                "description": "Timeout in seconds (1-120, default 30).",
                            },
                        },
                        "required": ["command"],
                    },
                },
            }
        )

    return tools


def _tool_list_files(workspace: Path, args: dict[str, Any]) -> str:
    rel = str(args.get("path") or ".")
    max_depth = max(1, min(int(args.get("max_depth") or 3), 5))
    base = safe_workspace_path(workspace, rel)
    if not base.exists():
        return f"Error: path '{rel}' does not exist."
    if not base.is_dir():
        return f"Error: path '{rel}' is not a directory."

    entries: list[str] = []
    root = workspace.resolve()

    def _walk(current: Path, depth: int) -> None:
        if depth > max_depth or len(entries) >= 500:
            return
        try:
            children = sorted(current.iterdir(), key=lambda p: (not p.is_dir(), p.name.lower()))
        except PermissionError:
            return
        for child in children:
            if child.name in DEFAULT_SKIP_DIRS:
                continue
            try:
                resolved_child = child.resolve()
            except OSError:
                continue
            if not resolved_child.is_relative_to(root):
                continue
            rel_str = child.relative_to(root).as_posix()
            if child.is_dir() and not child.is_symlink():
                entries.append(f"{rel_str}/")
                _walk(child, depth + 1)
            elif child.is_dir():
                entries.append(f"{rel_str}/")
            else:
                entries.append(rel_str)
            if len(entries) >= 500:
                entries.append("... [entry limit reached]")
                return

    _walk(base, 1)
    return "\n".join(entries) if entries else "(empty directory)"


def _tool_read_file(workspace: Path, args: dict[str, Any]) -> str:
    rel = str(args["path"])
    path = safe_workspace_path(workspace, rel)
    if not path.exists():
        return f"Error: file '{rel}' does not exist."
    if not path.is_file():
        return f"Error: '{rel}' is not a file."

    start_line = max(1, int(args.get("start_line") or 1))
    end_line = int(args.get("end_line") or (start_line + 249))
    if end_line < start_line:
        end_line = start_line
    if end_line - start_line + 1 > MAX_FILE_READ_LINES:
        end_line = start_line + MAX_FILE_READ_LINES - 1

    text = path.read_text(encoding="utf-8", errors="replace")
    lines = text.splitlines()
    total = len(lines)
    slice_lines = lines[start_line - 1 : end_line]
    numbered = [f"{i}: {line}" for i, line in enumerate(slice_lines, start=start_line)]
    header = f"# {rel} (lines {start_line}-{min(end_line, total)} of {total})"
    return _truncate(header + "\n" + "\n".join(numbered))


def _tool_edit_file(workspace: Path, args: dict[str, Any], changed: set[str]) -> str:
    rel = str(args["path"])
    target = str(args["target"])
    replacement = str(args["replacement"])
    replace_all = bool(args.get("replace_all", False))

    path = safe_workspace_path(workspace, rel)
    if not path.exists() or not path.is_file():
        return f"Error: file '{rel}' does not exist."
    if not target:
        return "Error: 'target' must be non-empty."

    text = path.read_text(encoding="utf-8")
    count = text.count(target)
    if count == 0:
        return f"Error: target text not found in '{rel}'. Read the file again and provide an exact match."
    if count > 1 and not replace_all:
        return (
            f"Error: target text appeared {count} times in '{rel}'. "
            "Provide more surrounding context or set replace_all=true."
        )

    updated = text.replace(target, replacement) if replace_all else text.replace(target, replacement, 1)
    path.write_text(updated, encoding="utf-8")
    rel_norm = path.relative_to(workspace.resolve()).as_posix()
    changed.add(rel_norm)
    return f"Edited '{rel_norm}' ({count if replace_all else 1} replacement(s))."


def _tool_write_file(workspace: Path, args: dict[str, Any], changed: set[str]) -> str:
    rel = str(args["path"])
    content = str(args["content"])
    path = safe_workspace_path(workspace, rel)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8")
    rel_norm = path.relative_to(workspace.resolve()).as_posix()
    changed.add(rel_norm)
    return f"Wrote '{rel_norm}' ({len(content)} chars)."


def _tool_grep_files(workspace: Path, args: dict[str, Any]) -> str:
    pattern_str = str(args["pattern"])
    rel = str(args.get("path") or ".")
    file_glob = str(args.get("file_glob") or "*")
    max_results = max(1, min(int(args.get("max_results") or 50), 200))

    try:
        regex = re.compile(pattern_str)
    except re.error as exc:
        return f"Error: invalid regex '{pattern_str}': {exc}"

    base = safe_workspace_path(workspace, rel)
    if not base.exists():
        return f"Error: path '{rel}' does not exist."

    root = workspace.resolve()
    matches: list[str] = []

    def _search_file(file_path: Path) -> None:
        if len(matches) >= max_results:
            return
        try:
            resolved = file_path.resolve()
            if not resolved.is_relative_to(root) or not resolved.is_file():
                return
            if resolved.stat().st_size > 1_000_000:
                return
            raw = resolved.read_bytes()
            if b"\x00" in raw[:4096]:
                return
            text = raw.decode("utf-8", errors="replace")
        except OSError:
            return

        rel_str = file_path.relative_to(root).as_posix()
        for idx, line in enumerate(text.splitlines(), start=1):
            if regex.search(line):
                matches.append(f"{rel_str}:{idx}: {line[:200]}")
                if len(matches) >= max_results:
                    return

    if base.is_file():
        _search_file(base)
    else:
        for dirpath, dirnames, filenames in os.walk(base):
            dirnames[:] = sorted(d for d in dirnames if d not in DEFAULT_SKIP_DIRS)
            for fname in sorted(filenames):
                if not fnmatch.fnmatch(fname, file_glob):
                    continue
                _search_file(Path(dirpath) / fname)
                if len(matches) >= max_results:
                    break
            if len(matches) >= max_results:
                break

    if not matches:
        return f"No matches found for pattern '{pattern_str}'."
    return _truncate("\n".join(matches))


def _tool_view_image(
    workspace: Path,
    args: dict[str, Any],
    pending_images: list[dict[str, str]] | None,
) -> str:
    rel = str(args["path"])
    mime, data_url, size, resolved = _encode_local_image(
        rel,
        workspace=workspace,
        allow_outside_workspace=False,
    )
    rel_norm = resolved.relative_to(workspace.resolve()).as_posix()
    if pending_images is not None:
        pending_images.append({"path": rel_norm, "mime": mime, "data_url": data_url})
    return (
        f"Loaded image '{rel_norm}' ({mime}, {size} bytes). "
        "It is attached in the following user message for visual inspection."
    )


async def _validate_fetch_url_async(url: str, allow_private_urls: bool = False) -> None:
    """Validate URL off the event loop so DNS resolution never blocks async handlers."""
    await asyncio.to_thread(_validate_fetch_url, url, allow_private_urls)


async def _tool_fetch_url(args: dict[str, Any], allow_private_urls: bool = False) -> str:
    current_url = str(args["url"]).strip()
    max_chars = max(500, min(int(args.get("max_chars") or 12_000), MAX_TOOL_OUTPUT_CHARS))

    async with httpx.AsyncClient(timeout=20.0, follow_redirects=False) as client:
        for _hop in range(MAX_FETCH_REDIRECTS + 1):
            await _validate_fetch_url_async(current_url, allow_private_urls=allow_private_urls)
            async with client.stream(
                "GET",
                current_url,
                headers={"User-Agent": "atlas-llm-mcp/1.0"},
            ) as resp:
                if resp.is_redirect and resp.headers.get("location"):
                    if _hop >= MAX_FETCH_REDIRECTS:
                        raise ValueError(f"Too many redirects (>{MAX_FETCH_REDIRECTS}).")
                    current_url = urljoin(current_url, resp.headers["location"])
                    continue

                resp.raise_for_status()
                content_type = resp.headers.get("content-type", "").lower()
                chunks: list[bytes] = []
                total_bytes = 0
                async for chunk in resp.aiter_bytes():
                    remaining = MAX_FETCH_BYTES - total_bytes
                    if remaining <= 0:
                        break
                    chunks.append(chunk[:remaining])
                    total_bytes += min(len(chunk), remaining)
                    if total_bytes >= MAX_FETCH_BYTES:
                        break
                body = b"".join(chunks).decode(resp.encoding or "utf-8", errors="replace")
                break
        else:
            raise ValueError(f"Too many redirects (>{MAX_FETCH_REDIRECTS}).")

    if "html" in content_type:
        parser = _HTMLTextExtractor()
        parser.feed(body)
        body = parser.get_text()

    return _truncate(body, limit=max_chars)


async def _tool_run_command(workspace: Path, args: dict[str, Any]) -> str:
    command = str(args["command"]).strip()
    if not command:
        return "Error: command must be non-empty."
    timeout = max(1, min(int(args.get("timeout_seconds") or 30), 120))

    proc = await asyncio.create_subprocess_shell(
        command,
        cwd=str(workspace.resolve()),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    try:
        stdout_b, stderr_b = await asyncio.wait_for(proc.communicate(), timeout=timeout)
    except asyncio.TimeoutError:
        proc.kill()
        await proc.communicate()
        return f"Error: command timed out after {timeout}s."

    stdout = stdout_b.decode("utf-8", errors="replace")
    stderr = stderr_b.decode("utf-8", errors="replace")
    parts = [f"exit_code={proc.returncode}"]
    if stdout:
        parts.append(f"--- stdout ---\n{stdout}")
    if stderr:
        parts.append(f"--- stderr ---\n{stderr}")
    return _truncate("\n".join(parts))


def _extract_fallback_tool_calls(content: str, step: int = 1) -> list[dict[str, Any]]:
    """Fallback parser for local Qwen models that emit <tool_call>{...}</tool_call> in text."""
    calls: list[dict[str, Any]] = []
    for idx, match in enumerate(_TOOL_CALL_TAG_RE.finditer(content)):
        try:
            payload = json.loads(match.group(1))
        except json.JSONDecodeError:
            continue
        name = payload.get("name")
        arguments = payload.get("arguments", {})
        if not name:
            continue
        calls.append(
            {
                "id": f"fallback_call_{step}_{idx}",
                "type": "function",
                "function": {
                    "name": str(name),
                    "arguments": arguments if isinstance(arguments, str) else json.dumps(arguments),
                },
            }
        )
    return calls


async def execute_tool(
    name: str,
    args: dict[str, Any],
    workspace: Path,
    changed: set[str],
    allow_shell: bool = False,
    allow_web_fetch: bool = True,
    allow_private_urls: bool = False,
    pending_images: list[dict[str, str]] | None = None,
    marker: MarkerClient | None = None,
) -> str:
    """Execute a single agent tool safely and return a string result."""
    try:
        if name == "list_files":
            return _tool_list_files(workspace, args)
        if name == "read_file":
            return _tool_read_file(workspace, args)
        if name == "edit_file":
            return _tool_edit_file(workspace, args, changed)
        if name == "write_file":
            return _tool_write_file(workspace, args, changed)
        if name == "grep_files":
            return _tool_grep_files(workspace, args)
        if name == "view_image":
            return _tool_view_image(workspace, args, pending_images)
        if name == "convert_pdf" and marker is not None:
            path = safe_workspace_path(workspace, args["path"]) if args.get("path") else None
            result = await marker.convert_pdf(
                pdf_path=path, document_id=args.get("document_id", ""), offset=args.get("offset", 0),
                mode=args.get("mode"),
            )
            if result["status"] == "failed":
                return f"Error: {result['error']}"
            return json.dumps(result, ensure_ascii=False)
        if name == "fetch_url":
            if not allow_web_fetch:
                return "Error: fetch_url is disabled for this task."
            return await _tool_fetch_url(args, allow_private_urls=allow_private_urls)
        if name == "run_command":
            if not allow_shell:
                return "Error: run_command is disabled (allow_shell=false)."
            return await _tool_run_command(workspace, args)
        return f"Error: unknown tool '{name}'."
    except Exception as exc:
        return f"Tool error ({name}): {exc}"


def compute_unified_diffs(
    original_files: dict[str, str],
    workspace: Path,
    changed_files: list[str],
) -> dict[str, str]:
    """Compute unified diffs for modified/created files relative to `original_files`."""
    diffs: dict[str, str] = {}
    root = workspace.resolve()
    for rel in changed_files:
        path = safe_workspace_path(root, rel)
        before = original_files.get(rel, "").splitlines(keepends=True)
        after = path.read_text(encoding="utf-8", errors="replace").splitlines(keepends=True) if path.exists() else []
        diff = "".join(
            difflib.unified_diff(before, after, fromfile=f"a/{rel}", tofile=f"b/{rel}")
        )
        if diff:
            diffs[rel] = diff
    return diffs


async def run_agent_loop(
    *,
    task: str,
    workspace: Path,
    gateway_base_url: str,
    api_key: str,
    model: str,
    images: list[str] | None = None,
    system_prompt: str = "",
    max_steps: int = 12,
    temperature: float | None = None,
    max_tokens: int | None = None,
    reasoning_effort: str | None = None,
    allow_shell: bool = False,
    allow_web_fetch: bool = True,
    allow_private_urls: bool = False,
    request_timeout_seconds: float = 300.0,
) -> dict[str, Any]:
    """Run an autonomous OpenAI tool-calling loop in `workspace` against AI Gateway."""
    max_steps = max(1, min(max_steps, 30))
    marker = MarkerClient.from_environment(strict=False)
    tools = build_tool_schemas(
        allow_shell=allow_shell, allow_web_fetch=allow_web_fetch, allow_marker=marker is not None
    )
    changed: set[str] = set()
    tool_trace: list[dict[str, Any]] = []
    total_prompt_tokens = 0
    total_completion_tokens = 0

    default_system = (
        "You are an autonomous coding and research subagent operating inside a workspace. "
        "Inspect relevant files before making edits. Prefer small, surgical edits using edit_file. "
        "Use view_image when you need to visually inspect an image inside the workspace. "
        "When the task is complete, stop calling tools and provide a concise final summary."
    )
    full_system = f"{default_system}\n\n{system_prompt}".strip() if system_prompt else default_system

    user_content = await build_user_content(
        task,
        images=images,
        workspace=workspace,
        allow_outside_workspace=True,
        allow_private_urls=allow_private_urls,
    )

    messages: list[dict[str, Any]] = [
        {"role": "system", "content": full_system},
        {"role": "user", "content": user_content},
    ]

    headers = {
        "Authorization": f"Bearer {api_key}",
        "Content-Type": "application/json",
    }

    async with httpx.AsyncClient(timeout=request_timeout_seconds) as client:
        for step in range(1, max_steps + 1):
            body: dict[str, Any] = {
                "model": model,
                "messages": messages,
                "tools": tools,
                "tool_choice": "auto",
            }
            if temperature is not None:
                body["temperature"] = temperature
            if max_tokens is not None:
                body["max_tokens"] = max_tokens
            if reasoning_effort is not None:
                body["reasoning_effort"] = reasoning_effort

            resp = await client.post(
                f"{gateway_base_url.rstrip('/')}/chat/completions",
                headers=headers,
                json=body,
            )
            resp.raise_for_status()
            data = resp.json()

            usage = data.get("usage") or {}
            total_prompt_tokens += int(usage.get("prompt_tokens") or 0)
            total_completion_tokens += int(usage.get("completion_tokens") or 0)

            choices = data.get("choices") or []
            if not choices:
                return {
                    "status": "error",
                    "error": "No choices returned by AI Gateway.",
                    "steps": step,
                    "changed_files": sorted(changed),
                    "tool_trace": tool_trace,
                }

            message = choices[0].get("message") or {}
            content = message.get("content") or ""
            tool_calls = message.get("tool_calls") or []

            if not tool_calls and "<tool_call>" in content:
                tool_calls = _extract_fallback_tool_calls(content, step=step)

            assistant_msg: dict[str, Any] = {"role": "assistant", "content": content}
            if tool_calls:
                assistant_msg["tool_calls"] = tool_calls
            messages.append(assistant_msg)

            if not tool_calls:
                return {
                    "status": "done",
                    "model": data.get("model") or model,
                    "steps": step,
                    "changed_files": sorted(changed),
                    "summary": content.strip(),
                    "tool_trace": tool_trace,
                    "usage": {
                        "prompt_tokens": total_prompt_tokens,
                        "completion_tokens": total_completion_tokens,
                    },
                }

            pending_images: list[dict[str, str]] = []
            for idx, tc in enumerate(tool_calls):
                tc_id = str(tc.get("id") or f"call_{step}_{idx}")
                fn = tc.get("function") or {}
                fn_name = str(fn.get("name") or "")
                raw_args = fn.get("arguments")

                if isinstance(raw_args, dict):
                    parsed_args = raw_args
                    parse_error = ""
                else:
                    try:
                        parsed_args = json.loads(raw_args or "{}")
                        if not isinstance(parsed_args, dict):
                            raise ValueError("Tool arguments must be a JSON object.")
                        parse_error = ""
                    except (json.JSONDecodeError, ValueError) as exc:
                        parsed_args = {}
                        parse_error = f"Invalid JSON arguments for {fn_name}: {exc}"

                if parse_error:
                    result = parse_error
                else:
                    result = await execute_tool(
                        name=fn_name,
                        args=parsed_args,
                        workspace=workspace,
                        changed=changed,
                        allow_shell=allow_shell,
                        allow_web_fetch=allow_web_fetch,
                        allow_private_urls=allow_private_urls,
                        pending_images=pending_images,
                        marker=marker,
                    )

                tool_trace.append(
                    {
                        "step": step,
                        "tool": fn_name,
                        "ok": not result.startswith(("Error:", "Tool error", "Invalid JSON")),
                    }
                )
                messages.append(
                    {
                        "role": "tool",
                        "tool_call_id": tc_id,
                        "content": result,
                    }
                )

            if pending_images:
                names = ", ".join(item["path"] for item in pending_images)
                image_parts: list[dict[str, Any]] = [
                    {
                        "type": "text",
                        "text": f"Attached workspace image(s) requested via view_image: {names}",
                    }
                ]
                for item in pending_images:
                    image_parts.append(
                        {"type": "image_url", "image_url": {"url": item["data_url"]}}
                    )
                messages.append({"role": "user", "content": image_parts})

    return {
        "status": "max_steps_reached",
        "model": model,
        "steps": max_steps,
        "changed_files": sorted(changed),
        "summary": "Reached max_steps before the model produced a final response.",
        "tool_trace": tool_trace,
        "usage": {
            "prompt_tokens": total_prompt_tokens,
            "completion_tokens": total_completion_tokens,
        },
    }
