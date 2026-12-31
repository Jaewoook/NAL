import json
import shlex
import shutil
import subprocess
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
GUARD = ROOT / "agent-guard"
CODEX_ADAPTER = ROOT / "agent-hooks" / "codex-pretooluse"
ANTIGRAVITY_ADAPTER = ROOT / "agent-hooks" / "antigravity-pretooluse"

# Synthetic paths only. No authentication commands are executed.
T3_DIR = Path.home() / ".t3" / "userdata" / "secrets" / "files"
PASSWORD = T3_DIR / ("a" * 32)
LOGIN = T3_DIR / ("b" * 32)
SERVICE = ["--", "./manage-daemon.sh", "status", "server-monitor"]
SUDO = shlex.join(["sudo", "-S", "-p", "", *SERVICE])
REMOTE = shlex.join(["ssh", "-T", "nal-arca", "cd /volume2/docker/NAL && " + SUDO.replace("''", '""')])


def run(program, payload, text_input=None):
    if program.suffix == ".py" or program.name.endswith(".py"):
        argv = [sys.executable, str(program)]
    else:
        argv = [str(program)]
    if payload is not None:
        argv.append(json.dumps(payload))
    return subprocess.run(
        argv,
        input=text_input if text_input is not None else "",
        text=True,
        capture_output=True,
    )


def guard(payload):
    result = run(GUARD, None, text_input=json.dumps(payload))
    assert result.returncode == 0, result.stderr
    return json.loads(result.stdout)


class AgentGuardPolicyTest(unittest.TestCase):
    def test_t3_authentication_requires_approval(self):
        for command in (
            f"{SUDO} < {PASSWORD}",
            f'{REMOTE} < "{PASSWORD}"',
        ):
            with self.subTest(command=command):
                verdict = guard({"tool": "command", "text": command})
                self.assertEqual(verdict["decision"], "ask")
                self.assertNotIn(str(PASSWORD), verdict["reason"])

    def test_t3_files_stay_private(self):
        for tool in ("read", "write"):
            self.assertEqual(guard({"tool": tool, "text": str(PASSWORD)})["decision"], "deny")
        for command in (
            f"cat {PASSWORD}", f"cp {PASSWORD} /tmp/copy", f"echo $(cat {PASSWORD})",
            f"echo {PASSWORD} && {SUDO} < {PASSWORD}",
            SUDO.replace(shlex.join(SERVICE), "cat") + f" < {PASSWORD}",
            f"ssh nal-arca cat < {PASSWORD}",
            f"sshpass -f {LOGIN} ssh -T nal-arca true",
            f"sshpass -f {LOGIN} {REMOTE} < {PASSWORD}",
            f"sshpass -f {LOGIN} ssh other-host true",
            f"{SUDO} < {PASSWORD} > /tmp/out", f"{SUDO} < {PASSWORD}; cat {LOGIN}",
            f"{SUDO} < {PASSWORD}\nid", f"{SUDO} < {T3_DIR}/../{PASSWORD.name}",
            f"{SUDO} < {PASSWORD}.bak", f"{SUDO} < /tmp{PASSWORD}",
            f"{SUDO} < {T3_DIR}/.env.test", f"{SUDO} < {T3_DIR}/sub/{PASSWORD.name}",
        ):
            with self.subTest(command=command):
                self.assertEqual(guard({"tool": "command", "text": command})["decision"], "deny")

    def test_secret_files_are_denied_for_read_and_write(self):
        for tool in ("read", "write"):
            for path in (
                "services/llm/.env",
                "/repo/.env",
                ".env.production",
                "services/db/secrets/app.yaml",
                "nodes/atlas/credentials.json",
                "id_rsa",
                "certs/server.pem",
                "certs/server.key",
                "~/.netrc",
            ):
                with self.subTest(tool=tool, path=path):
                    verdict = guard({"tool": tool, "text": path})
                    self.assertEqual(verdict["decision"], "deny")
                    self.assertIn("secret", verdict["reason"])

    def test_env_test_fixture_is_allowed(self):
        for tool in ("read", "write"):
            for path in (
                "services/llm/.env.test",
                "sub/env.test",
                "services/threat-herald/.env.example",
                "sub/env.example",
            ):
                with self.subTest(tool=tool, path=path):
                    self.assertEqual(guard({"tool": tool, "text": path})["decision"], "allow")

    def test_benign_paths_are_allowed(self):
        for path in ("services/llm/docker-compose.yml", "web/index.ts", "README.md"):
            with self.subTest(path=path):
                self.assertEqual(guard({"tool": "read", "text": path})["decision"], "allow")

    def test_live_infrastructure_commands_ask(self):
        commands = [
            "manage-service deploy websearch",
            "bash nodes/atlas/deploy.sh",
            "./scripts/deploy axis",
            "gh release create v1.2.3",
            "kubectl apply -f services/websearch/websearch-deployment.yaml",
            "helm upgrade gateway ./chart",
            "ansible-playbook nodes/lib/site.yml",
            "aws s3 ls",
            "terraform apply",
            "git push --force origin main",
            "git push -f",
            "git reset --hard HEAD~1",
            "sudo systemctl restart nginx",
            "rm -rf services/db/backup",
        ]
        for command in commands:
            with self.subTest(command=command):
                verdict = guard({"tool": "command", "text": command})
                self.assertEqual(verdict["decision"], "ask", command)
                self.assertTrue(verdict["reason"])

    def test_secret_file_in_command_is_denied(self):
        for command in (
            "cat services/llm/.env",
            "cp .env /tmp/env.bak",
            "source .env.local && start.sh",
        ):
            with self.subTest(command=command):
                self.assertEqual(guard({"tool": "command", "text": command})["decision"], "deny")

    def test_env_test_in_command_is_allowed(self):
        for command in (
            "bash test-websearch-env.sh services/llm/.env.test",
            "git add services/threat-herald/.env.example",
        ):
            with self.subTest(command=command):
                self.assertEqual(guard({"tool": "command", "text": command})["decision"], "allow")

    def test_benign_commands_are_allowed(self):
        for command in (
            "yarn test",
            "git push origin chore/branch",
            "git status",
            "rm build/output.js",
            "python3 -m unittest discover -s scripts/tests",
            "grep -rn TODO web/src",
        ):
            with self.subTest(command=command):
                self.assertEqual(guard({"tool": "command", "text": command})["decision"], "allow")

    def test_malformed_input_fails_closed(self):
        result = run(GUARD, None, text_input="not json")
        self.assertEqual(result.returncode, 0)
        self.assertEqual(json.loads(result.stdout)["decision"], "deny")

    def test_unknown_tools_are_allowed(self):
        self.assertEqual(guard({"tool": "other", "text": "anything"})["decision"], "allow")


@unittest.skipIf(shutil.which("python3") is None, "python3 is required for the adapters")
class CodexAdapterTest(unittest.TestCase):
    def test_t3_auth_keeps_codex_approval_boundary(self):
        event = {"tool_name": "Bash", "tool_input": {"command": f"{SUDO} < {PASSWORD}"}}
        result = run(CODEX_ADAPTER, None, text_input=json.dumps(event))
        output = json.loads(result.stdout)["hookSpecificOutput"]
        self.assertEqual(output["permissionDecision"], "deny")
        self.assertIn("approval", output["permissionDecisionReason"])

    def test_deny_passes_through_as_codex_deny(self):
        event = {
            "tool_name": "Bash",
            "tool_input": {"command": "cat services/llm/.env"},
        }
        result = run(CODEX_ADAPTER, None, text_input=json.dumps(event))
        self.assertEqual(result.returncode, 0, result.stderr)
        output = json.loads(result.stdout)
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertIn("secret", output["hookSpecificOutput"]["permissionDecisionReason"])

    def test_ask_becomes_deny_with_approval_guidance(self):
        event = {
            "tool_name": "Bash",
            "tool_input": {"command": "manage-service deploy websearch"},
        }
        result = run(CODEX_ADAPTER, None, text_input=json.dumps(event))
        output = json.loads(result.stdout)
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertIn("approval", output["hookSpecificOutput"]["permissionDecisionReason"])

    def test_allow_prints_nothing(self):
        event = {"tool_name": "Bash", "tool_input": {"command": "yarn test"}}
        result = run(CODEX_ADAPTER, None, text_input=json.dumps(event))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.strip(), "")

    def test_apply_patch_paths_are_checked(self):
        # Codex apply_patch feeds the raw patch text as tool_input.command;
        # the file header names the secret path.
        event = {
            "tool_name": "apply_patch",
            "tool_input": {"command": "*** Begin Patch\n*** Update File: services/llm/.env\n-old\n+new\n*** End Patch"},
        }
        result = run(CODEX_ADAPTER, None, text_input=json.dumps(event))
        output = json.loads(result.stdout)
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], "deny")

    def test_malformed_event_fails_open_to_codex(self):
        result = run(CODEX_ADAPTER, None, text_input="not json")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.strip(), "")


@unittest.skipIf(shutil.which("python3") is None, "python3 is required for the adapters")
class AntigravityAdapterTest(unittest.TestCase):
    def test_t3_auth_forces_prompt(self):
        event = {"toolCall": {"name": "run_command", "args": {"CommandLine": f"{REMOTE} < {PASSWORD}"}}}
        result = run(ANTIGRAVITY_ADAPTER, None, text_input=json.dumps(event))
        self.assertEqual(json.loads(result.stdout)["decision"], "force_ask")

    def test_deny_maps_to_deny(self):
        event = {
            "toolCall": {"name": "read_file", "args": {"Path": "services/llm/.env"}},
            "hookEventName": "PreToolUse",
        }
        result = run(ANTIGRAVITY_ADAPTER, None, text_input=json.dumps(event))
        self.assertEqual(result.returncode, 0, result.stderr)
        output = json.loads(result.stdout)
        self.assertEqual(output["decision"], "deny")

    def test_ask_maps_to_force_ask(self):
        event = {
            "toolCall": {
                "name": "run_command",
                "args": {"CommandLine": "kubectl apply -f app.yaml"},
            },
            "hookEventName": "PreToolUse",
        }
        result = run(ANTIGRAVITY_ADAPTER, None, text_input=json.dumps(event))
        output = json.loads(result.stdout)
        self.assertEqual(output["decision"], "force_ask")
        self.assertIn("kubectl", output["reason"])

    def test_allow_maps_to_empty_object(self):
        event = {
            "toolCall": {"name": "write_file", "args": {"Path": "web/index.ts"}},
            "hookEventName": "PreToolUse",
        }
        result = run(ANTIGRAVITY_ADAPTER, None, text_input=json.dumps(event))
        self.assertEqual(json.loads(result.stdout), {})

    def test_malformed_event_fails_open(self):
        result = run(ANTIGRAVITY_ADAPTER, None, text_input="not json")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {})


if __name__ == "__main__":
    unittest.main()
