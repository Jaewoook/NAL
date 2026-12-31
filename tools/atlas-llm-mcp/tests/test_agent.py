"""Unit tests for the shared Atlas LLM agent engine and MCP tools."""

from __future__ import annotations

import asyncio
import copy
import json
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any, get_args
from unittest.mock import AsyncMock, patch

import httpx

SERVICE_DIR = Path(__file__).resolve().parent.parent
if str(SERVICE_DIR) not in sys.path:
    sys.path.insert(0, str(SERVICE_DIR))

import agent  # noqa: E402
import local_server  # noqa: E402


class _FakeResponse:
    def __init__(self, payload: dict[str, Any], status_code: int = 200) -> None:
        self._payload = payload
        self.status_code = status_code

    def raise_for_status(self) -> None:
        if self.status_code >= 400:
            raise httpx.HTTPStatusError("error", request=None, response=None)  # type: ignore[arg-type]

    def json(self) -> dict[str, Any]:
        return self._payload


class _FakeAsyncClient:
    def __init__(self, responses: list[dict[str, Any]]) -> None:
        self._responses = list(responses)
        self.requests: list[dict[str, Any]] = []

    async def __aenter__(self) -> _FakeAsyncClient:
        return self

    async def __aexit__(self, *_args: Any) -> None:
        return None

    async def post(self, url: str, headers: dict[str, str], json: dict[str, Any]) -> _FakeResponse:
        self.requests.append({"url": url, "headers": headers, "json": copy.deepcopy(json)})
        return _FakeResponse(self._responses.pop(0))


class AgentToolsTest(unittest.TestCase):
    def test_workspace_path_jail_blocks_traversal(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ws = Path(tmp)
            inside = agent.safe_workspace_path(ws, "sub/file.txt")
            self.assertTrue(inside.is_relative_to(ws.resolve()))
            with self.assertRaises(ValueError):
                agent.safe_workspace_path(ws, "../outside.txt")
            with self.assertRaises(ValueError):
                agent.safe_workspace_path(ws, "/etc/passwd")

    def test_file_tools_end_to_end(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ws = Path(tmp)
            changed: set[str] = set()

            res = asyncio.run(
                agent.execute_tool(
                    "write_file",
                    {"path": "src/hello.py", "content": "def greet():\n    return 'hi'\n"},
                    ws,
                    changed,
                )
            )
            self.assertIn("Wrote 'src/hello.py'", res)
            self.assertIn("src/hello.py", changed)

            listed = asyncio.run(agent.execute_tool("list_files", {"path": "."}, ws, changed))
            self.assertIn("src/hello.py", listed)

            read = asyncio.run(agent.execute_tool("read_file", {"path": "src/hello.py"}, ws, changed))
            self.assertIn("1: def greet():", read)

            grep = asyncio.run(agent.execute_tool("grep_files", {"pattern": "return 'hi'"}, ws, changed))
            self.assertIn("src/hello.py:2:", grep)

            edited = asyncio.run(
                agent.execute_tool(
                    "edit_file",
                    {"path": "src/hello.py", "target": "'hi'", "replacement": "'hello atlas'"},
                    ws,
                    changed,
                )
            )
            self.assertIn("Edited 'src/hello.py'", edited)
            self.assertIn("hello atlas", (ws / "src/hello.py").read_text(encoding="utf-8"))

    def test_marker_tool_requires_configuration_and_workspace_pdf(self) -> None:
        names = {tool["function"]["name"] for tool in agent.build_tool_schemas()}
        self.assertNotIn("convert_pdf", names)
        names = {tool["function"]["name"] for tool in agent.build_tool_schemas(allow_marker=True)}
        self.assertIn("convert_pdf", names)

        marker = agent.MarkerClient("http://127.0.0.1:8766/mcp", "test-token")
        result = {"status": "ready", "markdown": "# Hello", "next_offset": None}
        with tempfile.TemporaryDirectory() as tmp, patch.object(
            agent.MarkerClient, "convert_pdf", new_callable=AsyncMock, return_value=result
        ) as convert:
            workspace = Path(tmp).resolve()
            rejected = asyncio.run(
                agent.execute_tool("convert_pdf", {"path": "../private.pdf"}, workspace, set(), marker=marker)
            )
            self.assertIn("escapes workspace root", rejected)
            convert.assert_not_awaited()

            converted = asyncio.run(
                agent.execute_tool("convert_pdf", {"path": "report.pdf"}, workspace, set(), marker=marker)
            )
            self.assertEqual(json.loads(converted), result)
            convert.assert_awaited_once_with(pdf_path=workspace / "report.pdf", document_id="", offset=0, mode=None)

    def test_shell_tool_gating(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ws = Path(tmp)
            changed: set[str] = set()

            blocked = asyncio.run(
                agent.execute_tool("run_command", {"command": "echo hi"}, ws, changed, allow_shell=False)
            )
            self.assertIn("disabled", blocked)

            allowed = asyncio.run(
                agent.execute_tool("run_command", {"command": "echo atlas_ok"}, ws, changed, allow_shell=True)
            )
            self.assertIn("exit_code=0", allowed)
            self.assertIn("atlas_ok", allowed)

    def test_fetch_url_ssrf_guard(self) -> None:
        for bad_url in (
            "http://127.0.0.1:8000/health",
            "http://localhost/admin",
            "http://169.254.169.254/latest/meta-data/",
            "http://10.0.0.1/internal",
            "file:///etc/passwd",
        ):
            with self.assertRaises(ValueError, msg=f"Should block {bad_url}"):
                agent._validate_fetch_url(bad_url)

    def test_agent_loop_with_structured_and_fallback_tool_calls(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ws = Path(tmp)
            (ws / "note.txt").write_text("old value\n", encoding="utf-8")

            fake_responses = [
                # Step 1: structured tool call to read file
                {
                    "model": "Qwen 3.8 Flash Next (4Bit)",
                    "usage": {"prompt_tokens": 50, "completion_tokens": 20},
                    "choices": [
                        {
                            "message": {
                                "role": "assistant",
                                "content": "",
                                "tool_calls": [
                                    {
                                        "id": "call_1",
                                        "type": "function",
                                        "function": {
                                            "name": "read_file",
                                            "arguments": json.dumps({"path": "note.txt"}),
                                        },
                                    }
                                ],
                            }
                        }
                    ],
                },
                # Step 2: Qwen <tool_call> fallback to edit file
                {
                    "model": "Qwen 3.8 Flash Next (4Bit)",
                    "usage": {"prompt_tokens": 80, "completion_tokens": 30},
                    "choices": [
                        {
                            "message": {
                                "role": "assistant",
                                "content": (
                                    '<tool_call>{"name": "edit_file", "arguments": '
                                    '{"path": "note.txt", "target": "old value", "replacement": "new value"}}</tool_call>'
                                ),
                            }
                        }
                    ],
                },
                # Step 3: final answer
                {
                    "model": "Qwen 3.8 Flash Next (4Bit)",
                    "usage": {"prompt_tokens": 100, "completion_tokens": 15},
                    "choices": [
                        {
                            "message": {
                                "role": "assistant",
                                "content": "Updated note.txt successfully.",
                            }
                        }
                    ],
                },
            ]

            fake_client = _FakeAsyncClient(fake_responses)
            with patch.object(agent.httpx, "AsyncClient", return_value=fake_client):
                result = asyncio.run(
                    agent.run_agent_loop(
                        task="Update note.txt to say new value.",
                        workspace=ws,
                        gateway_base_url="http://mock-gateway/v1",
                        api_key="sk-test",
                        model="Qwen 3.8 Flash Next (4Bit)",
                        max_steps=5,
                    )
                )

            self.assertEqual(result["status"], "done")
            self.assertEqual(result["steps"], 3)
            self.assertEqual(result["changed_files"], ["note.txt"])
            self.assertEqual((ws / "note.txt").read_text(encoding="utf-8"), "new value\n")
            self.assertEqual(result["usage"], {"prompt_tokens": 230, "completion_tokens": 65})

            diffs = agent.compute_unified_diffs({"note.txt": "old value\n"}, ws, result["changed_files"])
            self.assertIn("-old value", diffs["note.txt"])
            self.assertIn("+new value", diffs["note.txt"])

    def test_symlink_outside_workspace_ignored_by_list_and_grep(self) -> None:
        with tempfile.TemporaryDirectory() as outer, tempfile.TemporaryDirectory() as ws_dir:
            secret = Path(outer) / "secret.txt"
            secret.write_text("TOP_SECRET_TOKEN\n", encoding="utf-8")

            ws = Path(ws_dir)
            (ws / "safe.txt").write_text("hello world\n", encoding="utf-8")
            (ws / "escape_link.txt").symlink_to(secret)
            changed: set[str] = set()

            listed = asyncio.run(agent.execute_tool("list_files", {"path": "."}, ws, changed))
            self.assertIn("safe.txt", listed)
            self.assertNotIn("escape_link.txt", listed)

            grep_res = asyncio.run(agent.execute_tool("grep_files", {"pattern": "TOP_SECRET_TOKEN"}, ws, changed))
            self.assertIn("No matches found", grep_res)

    def test_fetch_url_blocks_redirect_to_private_ip_before_request(self) -> None:
        requested_urls: list[str] = []

        class _FakeStreamResp:
            is_redirect = True
            headers = {"location": "http://169.254.169.254/latest/meta-data/"}
            encoding = "utf-8"

            async def __aenter__(self) -> _FakeStreamResp:
                return self

            async def __aexit__(self, *_args: Any) -> None:
                return None

        class _FakeStreamClient:
            async def __aenter__(self) -> _FakeStreamClient:
                return self

            async def __aexit__(self, *_args: Any) -> None:
                return None

            def stream(self, _method: str, url: str, **_kwargs: Any) -> _FakeStreamResp:
                requested_urls.append(url)
                return _FakeStreamResp()

        with (
            patch.object(agent, "_validate_fetch_url", side_effect=lambda u, allow_private_urls=False: (
                (_ for _ in ()).throw(ValueError("blocked")) if "169.254.169.254" in u else None
            )),
            patch.object(agent.httpx, "AsyncClient", return_value=_FakeStreamClient()),
        ):
            with self.assertRaises(ValueError):
                asyncio.run(agent._tool_fetch_url({"url": "https://example.com/redir"}))

        self.assertEqual(requested_urls, ["https://example.com/redir"])

    def test_fallback_tool_call_ids_are_unique_across_steps(self) -> None:
        step1_calls = agent._extract_fallback_tool_calls(
            '<tool_call>{"name": "list_files", "arguments": {}}</tool_call>',
            step=1,
        )
        step2_calls = agent._extract_fallback_tool_calls(
            '<tool_call>{"name": "list_files", "arguments": {}}</tool_call>',
            step=2,
        )
        self.assertNotEqual(step1_calls[0]["id"], step2_calls[0]["id"])

    def test_local_mcp_tools_prompt_and_skill_installer(self) -> None:
        tools = set(local_server.mcp._tool_manager._tools.keys())
        self.assertEqual(tools, {"list_models", "chat_completion", "multi_turn_chat", "run_agent_task", "convert_pdf"})
        self.assertIn("atlas-llm", local_server.mcp._prompt_manager._prompts)
        self.assertIn("atlas-convert-pdf", local_server.mcp._prompt_manager._prompts)

        with tempfile.TemporaryDirectory() as tmp:
            fake_home = Path(tmp)
            (fake_home / ".claude").mkdir()
            (fake_home / ".codex").mkdir()

            installed = local_server.install_slash_command(home=fake_home)
            rel_paths = sorted(p.relative_to(fake_home.resolve()).as_posix() for p in installed)
            self.assertEqual(
                rel_paths,
                [
                    ".agents/skills/atlas-llm/SKILL.md",
                    ".claude/commands/atlas-llm.md",
                    ".claude/skills/atlas-llm/SKILL.md",
                    ".codex/prompts/atlas-llm.md",
                    ".gemini/config/skills/atlas-llm/SKILL.md",
                ],
            )
            for p in installed:
                self.assertIn("name: atlas-llm", p.read_text(encoding="utf-8"))
            pdf_skills = local_server.install_pdf_skill(fake_home, "global", None)
            self.assertEqual(len(pdf_skills), 3)
            for p in pdf_skills:
                installed_pdf = p.read_text(encoding="utf-8")
                self.assertIn("name: atlas-convert-pdf", installed_pdf)
                self.assertIn("--help", installed_pdf)
                self.assertIn(local_server.atlas_convert_pdf_prompt().split("## Usage", 1)[1], installed_pdf)

            # Local workspace scope
            project = Path(tmp) / "my-project"
            project.mkdir()
            local_installed = local_server.install_slash_command(
                home=fake_home,
                scope="local",
                workspace=project,
            )
            local_rel = sorted(p.relative_to(project.resolve()).as_posix() for p in local_installed)
            self.assertEqual(
                local_rel,
                [
                    ".agents/skills/atlas-llm/SKILL.md",
                    ".claude/commands/atlas-llm.md",
                    ".claude/skills/atlas-llm/SKILL.md",
                ],
            )
            for p in local_installed:
                self.assertIn("name: atlas-llm", p.read_text(encoding="utf-8"))

            with self.assertRaises(ValueError):
                local_server.install_slash_command(home=fake_home, scope="invalid")

    def test_pdf_prompt_help_is_local_and_contains_no_conversion_request(self) -> None:
        with patch.object(local_server.MarkerClient, "from_environment") as client:
            help_text = local_server.atlas_convert_pdf_prompt()
            for args in ({"pdf_path": "  "}, {"pdf_path": "--help"}, {"pdf_path": "report.pdf", "mode": "--help"}):
                self.assertEqual(local_server.atlas_convert_pdf_prompt(**args), help_text)
            client.assert_not_called()
        self.assertIn("/atlas-convert-pdf <pdf-path> [mode] [output-path]", help_text)
        for mode in get_args(local_server.Mode):
            self.assertIn(f"`{mode}`", help_text)
        for detail in ("100 MiB", "500 pages", "24 hours", "ZIP", "2.1.0"):
            self.assertIn(detail, help_text)
        self.assertNotIn("document_id", help_text)

    def test_pdf_prompt_preserves_request_and_validates_mode(self) -> None:
        request = {"pdf_path": "papers/연구 paper.pdf", "mode": "balanced", "output_path": "notes/new folder"}
        prompt = local_server.atlas_convert_pdf_prompt(**request)
        self.assertEqual(local_server.atlas_convert_pdf_prompt(request["pdf_path"], "balanced",
                                                              request["output_path"]), prompt)
        self.assertEqual(json.loads(prompt.splitlines()[-1]), request)
        self.assertIn("Before uploading", prompt)
        self.assertIn("ask before", prompt)
        default_request = local_server.atlas_convert_pdf_prompt("report.pdf")
        self.assertEqual(json.loads(default_request.splitlines()[-1]), {"pdf_path": "report.pdf"})
        invalid = local_server.atlas_convert_pdf_prompt("report.pdf", mode="typo")
        self.assertIn("Unknown mode", invalid)
        self.assertNotIn("document_id", invalid)

    def test_convert_pdf_resumes_and_saves_bundle_inside_workspace(self) -> None:
        document_id = "a" * 32
        folder = "2026-12-31-03-30-scan"
        client = AsyncMock()
        client.convert_pdf.side_effect = [
            {"status": "queued", "document_id": document_id, "folder": folder, "filename": "scan.md"},
            {"status": "ready", "document_id": document_id, "folder": folder, "filename": "scan.md", "markdown": "#"},
        ]

        def write_bundle(_doc: str, archive: Path) -> None:
            from zipfile import ZipFile

            with ZipFile(archive, "w") as out:
                out.writestr(f"{folder}/scan.md", "# Complete Markdown\n")
                out.writestr(f"{folder}/metadata.json", "{}")

        client.download_bundle.side_effect = write_bundle
        with tempfile.TemporaryDirectory() as tmp, patch.object(
            local_server.MarkerClient, "from_environment", return_value=client
        ):
            workspace = Path(tmp).resolve()
            with self.assertRaisesRegex(ValueError, "escapes workspace"):
                asyncio.run(local_server.convert_pdf("scan.pdf", "../outside.md", str(workspace)))
            client.convert_pdf.assert_not_called()

            queued = asyncio.run(local_server.convert_pdf("scan.pdf", workspace=str(workspace)))
            self.assertEqual(queued["status"], "queued")
            self.assertEqual(queued["output_path"], str(workspace / folder))
            self.assertFalse((workspace / folder).exists())
            saved = asyncio.run(local_server.convert_pdf(
                output_path=queued["output_path"], workspace=str(workspace), document_id=document_id
            ))
            self.assertEqual(saved["status"], "ready")
            self.assertEqual((workspace / folder / "scan.md").read_text(), "# Complete Markdown\n")
            with self.assertRaisesRegex(ValueError, "Output already exists"):
                asyncio.run(local_server.convert_pdf("scan.pdf", folder, workspace=str(workspace)))

    def test_marker_client_reuses_aigateway_key_and_url(self) -> None:
        import marker_client

        self.assertEqual(
            marker_client.derive_marker_mcp_url("https://aigateway.jaewook.dev/v1"),
            "https://aigateway.jaewook.dev/marker/mcp",
        )
        self.assertEqual(
            marker_client.derive_marker_mcp_url("https://aigateway.jaewook.dev/v1/"),
            "https://aigateway.jaewook.dev/marker/mcp",
        )
        self.assertEqual(
            marker_client.derive_marker_mcp_url("http://127.0.0.1:4000/v1"),
            "http://127.0.0.1:4000/marker/mcp",
        )
        self.assertEqual(
            marker_client.derive_marker_mcp_url("https://aigateway.jaewook.dev/mcp"),
            "https://aigateway.jaewook.dev/mcp",
        )

        with tempfile.TemporaryDirectory() as fake_home, patch.object(Path, "home", return_value=Path(fake_home)):
            with patch.dict("os.environ", {}, clear=True):
                self.assertIsNone(marker_client.MarkerClient.from_environment())

            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-user-virtual", "ATLAS_GATEWAY_URL": "https://aigateway.jaewook.dev/v1"},
                clear=True,
            ):
                client = marker_client.MarkerClient.from_environment()
                self.assertIsNotNone(client)
                assert client is not None
                self.assertEqual(client.url, "https://aigateway.jaewook.dev/marker/mcp")
                self.assertEqual(client.token, "sk-user-virtual")

            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-user-virtual", "MARKER_MCP_URL": "https://aigateway.jaewook.dev/mcp"},
                clear=True,
            ):
                client = marker_client.MarkerClient.from_environment()
                assert client is not None
                self.assertEqual(client.url, "https://aigateway.jaewook.dev/mcp")
                self.assertEqual(client.token, "sk-user-virtual")

            with patch.dict(
                "os.environ",
                {"MARKER_MCP_TOKEN": "direct-internal-token"},
                clear=True,
            ):
                client = marker_client.MarkerClient.from_environment()
                assert client is not None
                self.assertEqual(client.url, "http://127.0.0.1:8766/mcp")
                self.assertEqual(client.token, "direct-internal-token")

            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-user-virtual", "MARKER_MCP_DISABLED": "true"},
                clear=True,
            ):
                self.assertIsNone(marker_client.MarkerClient.from_environment())

            # H2: Stale legacy token file must NOT hijack ATLAS_API_KEY.
            token_file = Path(fake_home) / ".config" / "marker-mcp" / "token"
            token_file.parent.mkdir(parents=True, exist_ok=True)
            token_file.write_text("stale-legacy-token\n", encoding="utf-8")
            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-user-virtual", "ATLAS_GATEWAY_URL": "https://aigateway.jaewook.dev/v1"},
                clear=True,
            ):
                client = marker_client.MarkerClient.from_environment()
                assert client is not None
                self.assertEqual(client.url, "https://aigateway.jaewook.dev/marker/mcp")
                self.assertEqual(client.token, "sk-user-virtual")

            # Legacy token file still works as lowest-precedence fallback when no env credentials exist.
            with patch.dict("os.environ", {}, clear=True):
                client = marker_client.MarkerClient.from_environment()
                assert client is not None
                self.assertEqual(client.url, "http://127.0.0.1:8766/mcp")
                self.assertEqual(client.token, "stale-legacy-token")

            # H2: Bare OPENAI_API_KEY without an explicit gateway/Marker URL must not leak to default NAL gateway.
            token_file.unlink()
            with patch.dict("os.environ", {"OPENAI_API_KEY": "sk-openai-personal"}, clear=True):
                self.assertIsNone(marker_client.MarkerClient.from_environment())

            with patch.dict(
                "os.environ",
                {"OPENAI_API_KEY": "sk-gateway-key", "ATLAS_GATEWAY_URL": "https://aigateway.jaewook.dev/v1"},
                clear=True,
            ):
                client = marker_client.MarkerClient.from_environment()
                assert client is not None
                self.assertEqual(client.url, "https://aigateway.jaewook.dev/marker/mcp")
                self.assertEqual(client.token, "sk-gateway-key")

            # H2: LAN HTTP ATLAS_GATEWAY_URL fails in strict mode (convert_pdf) but degrades to None in agent loop.
            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-lan", "ATLAS_GATEWAY_URL": "http://192.168.0.2:4000/v1"},
                clear=True,
            ):
                with self.assertRaises(ValueError):
                    marker_client.MarkerClient.from_environment(strict=True)
                self.assertIsNone(marker_client.MarkerClient.from_environment(strict=False))

            # Explicit invalid MARKER_MCP_URL still raises even when strict=False.
            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-lan", "MARKER_MCP_URL": "http://192.168.0.2:8766/mcp"},
                clear=True,
            ):
                with self.assertRaises(ValueError):
                    marker_client.MarkerClient.from_environment(strict=False)

    def test_skill_markdown_matches_embedded_constant(self) -> None:
        disk_skill = (SERVICE_DIR / "skill" / "SKILL.md").read_text(encoding="utf-8").strip()
        self.assertEqual(disk_skill, agent.ATLAS_SKILL_MD.strip())

    def test_agent_loop_tolerates_lan_http_gateway_url(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ws = Path(tmp)
            fake_client = _FakeAsyncClient(
                [
                    {
                        "model": "Qwen",
                        "usage": {"prompt_tokens": 10, "completion_tokens": 5},
                        "choices": [{"message": {"role": "assistant", "content": "Done."}}],
                    }
                ]
            )
            with patch.dict(
                "os.environ",
                {"ATLAS_API_KEY": "sk-lan", "ATLAS_GATEWAY_URL": "http://192.168.0.2:4000/v1"},
                clear=True,
            ), patch.object(agent.httpx, "AsyncClient", return_value=fake_client):
                res = asyncio.run(
                    agent.run_agent_loop(
                        task="Say done.",
                        workspace=ws,
                        gateway_base_url="http://192.168.0.2:4000/v1",
                        api_key="sk-lan",
                        model="Qwen",
                        max_steps=2,
                    )
                )
            self.assertEqual(res["status"], "done")
            tool_names = {t["function"]["name"] for t in fake_client.requests[0]["json"]["tools"]}
            self.assertNotIn("convert_pdf", tool_names)

    def test_resume_surfaces_mcp_and_tool_errors_and_discovers_paginated_tools(self) -> None:
        import marker_client
        from mcp import McpError
        from mcp.types import ErrorData
        from types import SimpleNamespace

        client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-test")

        class _FakeTransport:
            async def __aenter__(self):
                return (None, None, None)

            async def __aexit__(self, *_a):
                return None

        # M1: LiteLLM JSON-RPC McpError access denial must raise on resume instead of returning interrupted.
        class _DeniedSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                raise McpError(
                    ErrorData(code=-32603, message="The key is not allowed to access the requested MCP servers: marker")
                )

        with patch("marker_client.streamable_http_client", return_value=_FakeTransport()), patch(
            "marker_client.ClientSession", return_value=_DeniedSession()
        ):
            with self.assertRaisesRegex(ValueError, r"not allowed to access.*marker"):
                asyncio.run(client.convert_pdf(document_id="a" * 32))

        # M1: Non-transient isError=True on resume must raise rather than returning status='interrupted'.
        class _ToolErrorSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                return SimpleNamespace(tools=[SimpleNamespace(name="marker-convert_pdf")], nextCursor=None)

            async def call_tool(self, _name: str, _args: dict[str, Any]):
                return SimpleNamespace(
                    isError=True,
                    structuredContent=None,
                    content=[SimpleNamespace(text="Upstream Marker auth misconfigured")],
                )

        with patch("marker_client.streamable_http_client", return_value=_FakeTransport()), patch(
            "marker_client.ClientSession", return_value=_ToolErrorSession()
        ):
            with self.assertRaisesRegex(ValueError, "Upstream Marker auth misconfigured"):
                asyncio.run(client.convert_pdf(document_id="a" * 32))

        # M5: Paginated tools/list follows nextCursor until required tools are found.
        cursors_seen: list[str | None] = []

        class _PaginatedReadySession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self, cursor: str | None = None):
                cursors_seen.append(cursor)
                if cursor is None:
                    return SimpleNamespace(tools=[SimpleNamespace(name="other-tool")], nextCursor="page-2")
                if cursor == "page-2":
                    return SimpleNamespace(tools=[SimpleNamespace(name="marker-convert_pdf")], nextCursor=None)
                raise AssertionError(f"Unexpected cursor {cursor}")

            async def call_tool(self, _name: str, _args: dict[str, Any]):
                return SimpleNamespace(
                    isError=False,
                    structuredContent={"status": "ready", "document_id": "a" * 32, "markdown": "# Ok"},
                    content=[],
                )

        with patch("marker_client.streamable_http_client", return_value=_FakeTransport()), patch(
            "marker_client.ClientSession", return_value=_PaginatedReadySession()
        ):
            res = asyncio.run(client.convert_pdf(document_id="a" * 32))
        self.assertEqual(res["status"], "ready")
        self.assertEqual(cursors_seen, [None, "page-2"])

    def test_native_mode_preflight_prefixed_tools_and_proxy_errors(self) -> None:
        import marker_client
        from types import SimpleNamespace

        # Prefixed tool name resolution (LiteLLM aggregated /mcp vs direct /mcp)
        prefixed = [
            "marker-get_capabilities",
            "marker-begin_pdf_upload",
            "marker-upload_pdf_chunk",
            "marker-convert_pdf",
            "marker-download_bundle_chunk",
        ]
        self.assertEqual(marker_client._resolve_tool_name(prefixed, "convert_pdf"), "marker-convert_pdf")
        self.assertEqual(marker_client._resolve_tool_name(["convert_pdf"], "convert_pdf"), "convert_pdf")
        with self.assertRaisesRegex(ValueError, "marker.*MCP access"):
            marker_client._resolve_tool_name([], "convert_pdf")

        # Non-JSON proxy HTML errors (413 / 403) inside ExceptionGroup unwrap cleanly
        req = httpx.Request("POST", "https://aigateway.jaewook.dev/marker/mcp")
        html_413 = httpx.HTTPStatusError(
            "413", request=req, response=httpx.Response(413, text="<html>Request too large</html>", request=req)
        )
        err = marker_client._unwrap_exception(ExceptionGroup("tg", [html_413]))
        self.assertIsNotNone(err)
        self.assertRegex(str(err), r"413.*upload limit")

        html_403 = httpx.HTTPStatusError(
            "403", request=req, response=httpx.Response(403, text="<html>Forbidden</html>", request=req)
        )
        err403 = marker_client._unwrap_exception(ExceptionGroup("tg", [html_403]))
        self.assertRegex(str(err403), r"403.*marker")

        # TextContent JSON fallback when gateway omits structuredContent
        text_only = SimpleNamespace(
            isError=False,
            structuredContent=None,
            content=[SimpleNamespace(text='{"status": "ok", "version": "2.2.1"}')],
        )
        self.assertEqual(marker_client._extract_payload(text_only), {"status": "ok", "version": "2.2.1"})

        # Mode preflight rejects unsupported mode before begin_pdf_upload is called
        client = agent.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-fixture")
        caps = {
            "status": "ok",
            "version": "2.1.0",
            "modes": ["balanced", "fast"],
            "default_mode": "vllm",
            "max_bytes": 1024,
            "chunk_bytes": 512,
        }
        called: list[str] = []

        class _FakeSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                return SimpleNamespace(tools=[SimpleNamespace(name=n) for n in prefixed])

            async def call_tool(self, name: str, _args: dict[str, Any]):
                called.append(name)
                if name == "marker-get_capabilities":
                    return SimpleNamespace(isError=False, structuredContent=caps, content=[])
                raise AssertionError(f"Unexpected tool call: {name}")

        class _FakeTransport:
            async def __aenter__(self):
                return (None, None, None)

            async def __aexit__(self, *_a):
                return None

        with tempfile.TemporaryDirectory() as tmp, patch(
            "marker_client.streamable_http_client", return_value=_FakeTransport()
        ), patch("marker_client.ClientSession", return_value=_FakeSession()):
            path = Path(tmp) / "scan.pdf"
            path.write_bytes(b"%PDF-fixture")
            with self.assertRaisesRegex(ValueError, "balanced, fast"):
                asyncio.run(client.convert_pdf(pdf_path=path))
            self.assertEqual(called, ["marker-get_capabilities"])

    def test_interrupted_submission_keeps_receipt(self) -> None:
        client = agent.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-fixture")
        with tempfile.TemporaryDirectory() as tmp, patch.object(
            agent.MarkerClient,
            "_upload_pdf",
            new_callable=AsyncMock,
            return_value=({"document_id": "a" * 32, "folder": "timestamp-scan"}, "balanced"),
        ) as upload_mock, patch(
            "marker_client.streamable_http_client", side_effect=ConnectionError("socket reset")
        ), patch.object(agent.MarkerClient, "from_environment", return_value=client):
            root = Path(tmp).resolve()
            (root / "scan.pdf").write_bytes(b"%PDF-fixture")
            for target in ("", "dest.md"):
                result = asyncio.run(local_server.convert_pdf("scan.pdf", target, str(root), mode="balanced"))
                self.assertEqual(upload_mock.await_args.args[1], "balanced")
                self.assertEqual(result["status"], "interrupted")
                self.assertIn("socket reset", result["error"])
                self.assertEqual(result["output_path"], str(root / (target or "timestamp-scan")))
                self.assertEqual(result["mode"], "balanced")
                self.assertEqual(result["workspace"], str(root))
                self.assertEqual(result["document_id"], "a" * 32)

    def test_image_encoding_validation_and_build_user_content(self) -> None:
        tiny_png = (
            b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01"
            b"\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\x0cIDATx\x9cc\xf8\xcf\xc0"
            b"\x00\x00\x03\x01\x01\x00\x18\xdd\x8d\xb0\x00\x00\x00\x00IEND\xaeB`\x82"
        )
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            img_path = root / "sample.png"
            img_path.write_bytes(tiny_png)
            text_path = root / "not_an_image.png"
            text_path.write_text("definitely not a png", encoding="utf-8")

            # No images -> plain string for backward compatibility
            plain = asyncio.run(agent.build_user_content("hello", images=None))
            self.assertEqual(plain, "hello")

            # Local path + file:// URI + data:image/jpg normalization
            parts = asyncio.run(
                agent.build_user_content(
                    "describe these",
                    images=[
                        str(img_path),
                        img_path.as_uri(),
                        "data:image/jpg;base64,/9j/4AAQ",
                    ],
                )
            )
            self.assertIsInstance(parts, list)
            self.assertEqual(parts[0], {"type": "text", "text": "describe these"})
            self.assertTrue(parts[1]["image_url"]["url"].startswith("data:image/png;base64,"))
            self.assertEqual(parts[1]["image_url"]["url"], parts[2]["image_url"]["url"])
            self.assertEqual(parts[3]["image_url"]["url"], "data:image/jpeg;base64,/9j/4AAQ")

            # Invalid magic bytes rejected
            with self.assertRaises(ValueError):
                asyncio.run(agent.resolve_image_url(str(text_path)))

            # Missing file rejected
            with self.assertRaises(ValueError):
                asyncio.run(agent.resolve_image_url(str(root / "missing.png")))

            # Unsupported data URI MIME rejected
            with self.assertRaises(ValueError):
                asyncio.run(agent.resolve_image_url("data:text/plain;base64,aGVsbG8="))

            # Oversized image rejected
            with patch.object(agent, "MAX_IMAGE_BYTES", 10):
                with self.assertRaises(ValueError):
                    asyncio.run(agent.resolve_image_url(str(img_path)))

            # Private IP remote image URL blocked by SSRF guard
            with self.assertRaises(ValueError):
                asyncio.run(agent.resolve_image_url("http://127.0.0.1/secret.png"))

    def test_chat_completion_and_multi_turn_chat_multimodal(self) -> None:
        tiny_png = b"\x89PNG\r\n\x1a\n" + b"\x00" * 16
        with tempfile.TemporaryDirectory() as tmp:
            img_path = Path(tmp) / "shot.png"
            img_path.write_bytes(tiny_png)

            fake_resp = {
                "model": "Qwen 3.8 Flash Next (4Bit)",
                "usage": {"prompt_tokens": 120, "completion_tokens": 12},
                "choices": [{"message": {"role": "assistant", "content": "Looks like a PNG."}}],
            }
            fake_client = _FakeAsyncClient([fake_resp, fake_resp])

            with (
                patch.object(local_server, "_get_api_key", return_value="sk-test"),
                patch.object(local_server.httpx, "AsyncClient", return_value=fake_client),
            ):
                out1 = asyncio.run(
                    local_server.chat_completion(
                        prompt="What is this?",
                        images=[str(img_path)],
                    )
                )
                self.assertIn("Looks like a PNG.", out1)

                out2 = asyncio.run(
                    local_server.multi_turn_chat(
                        messages=[
                            {
                                "role": "user",
                                "content": [
                                    {"type": "text", "text": "Inspect"},
                                    {"type": "image_url", "image_url": {"url": str(img_path), "detail": "high"}},
                                ],
                            }
                        ]
                    )
                )
                self.assertIn("Looks like a PNG.", out2)

            req1_msg = fake_client.requests[0]["json"]["messages"][-1]
            self.assertEqual(req1_msg["content"][0], {"type": "text", "text": "What is this?"})
            self.assertTrue(req1_msg["content"][1]["image_url"]["url"].startswith("data:image/png;base64,"))

            req2_part = fake_client.requests[1]["json"]["messages"][0]["content"][1]
            self.assertEqual(req2_part["image_url"]["detail"], "high")
            self.assertTrue(req2_part["image_url"]["url"].startswith("data:image/png;base64,"))

    def test_agent_loop_with_initial_images_and_view_image_tool(self) -> None:
        tiny_png = b"\x89PNG\r\n\x1a\n" + b"\x00" * 16
        with tempfile.TemporaryDirectory() as outer, tempfile.TemporaryDirectory() as ws_dir:
            ext_img = Path(outer) / "external.png"
            ext_img.write_bytes(tiny_png)

            ws = Path(ws_dir)
            ws_img = ws / "assets" / "ui.png"
            ws_img.parent.mkdir(parents=True, exist_ok=True)
            ws_img.write_bytes(tiny_png)

            # Workspace jail blocks view_image outside workspace
            changed: set[str] = set()
            blocked = asyncio.run(
                agent.execute_tool("view_image", {"path": "../external.png"}, ws, changed)
            )
            self.assertIn("escapes workspace root", blocked)

            fake_responses = [
                # Step 1: agent requests workspace image via view_image
                {
                    "model": "Qwen 3.8 Flash Next (4Bit)",
                    "usage": {"prompt_tokens": 100, "completion_tokens": 20},
                    "choices": [
                        {
                            "message": {
                                "role": "assistant",
                                "content": "",
                                "tool_calls": [
                                    {
                                        "id": "call_img_1",
                                        "type": "function",
                                        "function": {
                                            "name": "view_image",
                                            "arguments": json.dumps({"path": "assets/ui.png"}),
                                        },
                                    }
                                ],
                            }
                        }
                    ],
                },
                # Step 2: final answer after seeing attached image
                {
                    "model": "Qwen 3.8 Flash Next (4Bit)",
                    "usage": {"prompt_tokens": 200, "completion_tokens": 25},
                    "choices": [
                        {
                            "message": {
                                "role": "assistant",
                                "content": "Compared external.png and assets/ui.png.",
                            }
                        }
                    ],
                },
            ]

            fake_client = _FakeAsyncClient(fake_responses)
            with patch.object(agent.httpx, "AsyncClient", return_value=fake_client):
                result = asyncio.run(
                    agent.run_agent_loop(
                        task="Compare the attached screenshot with assets/ui.png.",
                        workspace=ws,
                        gateway_base_url="http://mock-gateway/v1",
                        api_key="sk-test",
                        model="Qwen 3.8 Flash Next (4Bit)",
                        images=[str(ext_img)],
                        max_steps=4,
                    )
                )

            self.assertEqual(result["status"], "done")
            self.assertEqual(result["steps"], 2)
            self.assertEqual(result["tool_trace"], [{"step": 1, "tool": "view_image", "ok": True}])

            # Verify initial request attached external.png
            step1_user = fake_client.requests[0]["json"]["messages"][1]
            self.assertEqual(step1_user["role"], "user")
            self.assertTrue(step1_user["content"][1]["image_url"]["url"].startswith("data:image/png;base64,"))

            # Verify step 2 contains tool confirmation followed by user message with workspace image
            step2_msgs = fake_client.requests[1]["json"]["messages"]
            self.assertEqual(step2_msgs[-2]["role"], "tool")
            self.assertIn("Loaded image 'assets/ui.png'", step2_msgs[-2]["content"])
            self.assertEqual(step2_msgs[-1]["role"], "user")
            self.assertEqual(step2_msgs[-1]["content"][1]["type"], "image_url")
            self.assertTrue(
                step2_msgs[-1]["content"][1]["image_url"]["url"].startswith("data:image/png;base64,")
            )

    def test_mcp_tool_schemas_support_multimodal_inputs(self) -> None:
        tools = local_server.mcp._tool_manager._tools
        self.assertIn("images", tools["chat_completion"].parameters["properties"])
        self.assertIn("images", tools["run_agent_task"].parameters["properties"])
        # multi_turn_chat messages must allow non-string values (e.g. content arrays)
        msg_item_schema = tools["multi_turn_chat"].parameters["properties"]["messages"]["items"]
        self.assertNotEqual(msg_item_schema.get("additionalProperties"), {"type": "string"})


if __name__ == "__main__":
    unittest.main()
