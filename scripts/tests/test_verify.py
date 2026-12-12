import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


VERIFIER = Path(__file__).resolve().parents[1] / "verify"
GIT = shutil.which("git")


class VerifierTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.git("init", "--quiet")
        self.git("config", "user.name", "Verifier Test")
        self.git("config", "user.email", "verify@example.invalid")
        self.git("config", "core.hooksPath", os.devnull)
        self.git("config", "commit.gpgsign", "false")

    def git(self, *args):
        return subprocess.check_output([GIT, *args], cwd=self.root, text=True)

    def write(self, name, contents="key: value\n"):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(contents, encoding="utf-8")
        return path

    def commit(self):
        self.git("add", "-A")
        self.git("commit", "--quiet", "--allow-empty", "-m", "test(repo): fixture")

    def verify(self, *args, python_flags=(), env=None):
        return subprocess.run(
            [sys.executable, *python_flags, VERIFIER, *args],
            cwd=self.root,
            env=env,
            text=True,
            capture_output=True,
        )

    def assert_succeeded(self, result):
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        return result.stdout

    def test_affected_unions_branch_staged_unstaged_and_untracked_changes(self):
        self.write(".gitignore", "ignored/\n")
        self.write("web/staged.yml")
        self.write("daemons/monitor/unstaged.yml")
        self.write("services/other/untouched.yml")
        self.commit()
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")

        self.write("services/new/committed.yml")
        self.commit()
        self.write("web/staged.yml", "stage: this\n")
        self.git("add", "web/staged.yml")
        self.write("web/staged.yml")  # Working tree matches HEAD again.
        self.write("daemons/monitor/unstaged.yml", "worktree: change\n")
        self.write("tools/local/untracked.yml")
        self.write("ignored/file.yml")

        output = self.assert_succeeded(self.verify("--list"))
        for selected in (
            "services/new/committed.yml",
            "web/staged.yml",
            "daemons/monitor/unstaged.yml",
            "tools/local/untracked.yml",
        ):
            self.assertIn(selected, output)
        self.assertNotIn("services/other/untouched.yml", output)
        self.assertNotIn("ignored/file.yml", output)

    def test_rename_and_deletion_select_old_components_and_dependents(self):
        self.write("services/websearch/move.yml")
        self.write("services/websearch/settings.yml")
        self.write("services/llm/docker-compose.yml")
        self.write("nodes/lib/delete.sh", "#!/bin/sh\ntrue\n")
        self.write("nodes/axis/axis.yml")
        self.write("nodes/aegis/aegis.yml")
        self.commit()
        destination = self.root / "tools/destination"
        destination.mkdir(parents=True)
        self.git("mv", "services/websearch/move.yml", "tools/destination/move.yml")
        self.git("rm", "--quiet", "nodes/lib/delete.sh")

        output = self.assert_succeeded(self.verify("--list"))
        for selected in (
            "services/websearch/settings.yml",
            "services/llm/docker-compose.yml",
            "tools/destination/move.yml",
            "nodes/axis/axis.yml",
            "nodes/aegis/aegis.yml",
        ):
            self.assertIn(selected, output)
        self.assertNotIn("nodes/lib/delete.sh", output)
        self.assertNotIn("services/websearch/move.yml", output)

    def test_scope_for_shared_verifier_changes_includes_all_components(self):
        self.write("services/a/compose.yml")
        self.write("tools/b/check.sh", "#!/bin/sh\ntrue\n")
        self.commit()
        self.write("scripts/verify", "#!/usr/bin/env python3\n")

        output = self.assert_succeeded(self.verify("--list"))
        self.assertIn("services/a/compose.yml", output)
        self.assertIn("tools/b/check.sh", output)

    def test_database_change_selects_transitive_dependents(self):
        self.write("services/db/compose.yml")
        self.write("services/aigateway/compose.yml")
        self.write("services/llm/docker-compose.yml")
        self.write("services/websearch/compose.yml")
        self.commit()
        self.write("services/db/compose.yml", "fixture: changed\n")

        output = self.assert_succeeded(self.verify("--list"))
        self.assertIn("services/aigateway/compose.yml", output)
        self.assertIn("services/llm/docker-compose.yml", output)
        self.assertNotIn("services/websearch/compose.yml", output)

    def test_list_does_not_read_secrets_or_follow_symlinks(self):
        self.write("services/a/.env", "EXAMPLE=fixture\n")
        self.write("services/a/.env.yaml", "fixture: value\n")
        self.write("services/a/secrets/app.yml", "fixture: value\n")
        self.write("services/a/credentials.yaml", "fixture: value\n")
        alias = self.root / "services/a/aliased.yml"
        alias.symlink_to(".env.yaml")
        self.write("services/a/visible.yml")
        self.write(".husky/commit-msg", "true\n")
        self.commit()

        output = self.assert_succeeded(self.verify("--all", "--list", python_flags=("-S",)))
        self.assertIn("services/a/visible.yml", output)
        self.assertIn(".husky/commit-msg", output)
        for excluded in (".env", "secrets/app", "credentials.yaml", "aliased.yml"):
            self.assertNotIn(excluded, output)

    def test_duplicate_yaml_keys_fail_and_valid_merge_keys_pass(self):
        self.write(
            "valid.yml",
            "base: &base {foo: bar}\nother: {<<: *base, foo: override}\n",
        )
        self.write("duplicate.yml", "key: a\nkey: b\n")
        self.write("malformed.yaml", "list: [one\n")
        self.commit()

        result = self.verify("--all", "--check", "yaml")
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("PASSED yaml 'valid.yml'", result.stdout)
        self.assertIn("FAILED yaml 'duplicate.yml'", result.stdout)
        self.assertIn("duplicate key", result.stdout)
        self.assertIn("FAILED yaml 'malformed.yaml'", result.stdout)

    def test_reports_missing_yaml_dependency(self):
        self.write("valid.yml")
        self.commit()
        result = self.verify("--all", "--check", "yaml", python_flags=("-S",))
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("BLOCKED yaml", result.stdout)
        self.assertIn("PyYAML", result.stdout)

    def test_shell_syntax_does_not_execute_the_script(self):
        self.write("run.sh", "#!/bin/bash\ntouch should-not-exist\n")
        self.write("broken.sh", "#!/bin/bash\nif true; then\n")
        self.commit()

        result = self.verify("--all", "--check", "shell")
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("FAILED shell 'broken.sh'", result.stdout)
        self.assertFalse((self.root / "should-not-exist").exists())

    def test_reports_missing_shellcheck_without_skipping_syntax(self):
        self.write("valid.sh", "#!/bin/sh\ntrue\n")
        self.commit()
        tools = self.root / "bin"
        tools.mkdir()
        (tools / "git").symlink_to(GIT)
        (tools / "sh").symlink_to(shutil.which("sh"))

        result = self.verify("--all", "--check", "shell", env={**os.environ, "PATH": str(tools)})
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("PASSED shell 'valid.sh': syntax check", result.stdout)
        self.assertIn("BLOCKED shell: ShellCheck is required", result.stdout)


if __name__ == "__main__":
    unittest.main()
