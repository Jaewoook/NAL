"""Unit tests for the shared Atlas LLM agent engine and MCP tools."""

from __future__ import annotations

import asyncio
import json
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any
from unittest.mock import patch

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
        self.requests.append({"url": url, "headers": headers, "json": json})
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
        self.assertEqual(tools, {"list_models", "chat_completion", "multi_turn_chat", "run_agent_task"})
        self.assertIn("atlas-llm", local_server.mcp._prompt_manager._prompts)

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


if __name__ == "__main__":
    unittest.main()
