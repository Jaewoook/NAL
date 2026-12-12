import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


VERIFIER = Path(__file__).resolve().parents[1] / "verify"
GIT = shutil.which("git")

# A fixture package for the Python checker: it needs an import that no
# interpreter here provides, so the check must block.
FIXTURE_PYTHON_PACKAGE = '''    "tools/fixture-tool": {
        "kind": "python",
        "dir": "tools/fixture-tool",
        "modules": ["fixture_package_that_is_not_installed"],
        "steps": [{"label": "unittest", "argv": ["{python}", "-m", "unittest", "discover", "-s", "tests"]}],
    },
'''


class VerifierTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        # Resolve symlinks (macOS /var -> /private/var) so safe_file's
        # realpath comparison is stable.
        self.root = Path(temp.name).resolve()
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

    def install_verifier(self, extra_packages=""):
        """Copy the verifier into the fixture repo, extending PACKAGES if asked.

        The copy lives outside scripts/ so a scripts/verify change in a
        fixture does not trigger the broad-selection rule by path.
        """
        manifest = self.root / "verify-copy"
        manifest.write_text(
            VERIFIER.read_text(encoding="utf-8").replace(
                "\n}\n# Component manifests drive selection",
                "\n" + extra_packages + "}\n# Component manifests drive selection",
                1,
            ),
            encoding="utf-8",
        )
        return manifest

    def verify(self, *args, python_flags=(), env=None):
        verifier = self.root / "verify-copy"
        if not verifier.exists():
            verifier = VERIFIER
        return subprocess.run(
            [sys.executable, *python_flags, verifier, *args],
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

    def test_web_package_change_plans_its_component_checks(self):
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')
        self.write("web/yarn.lock", "# fixture\n")
        self.write("daemons/server-monitor/go.mod", "module fixture\n")
        self.write("daemons/server-monitor/cmd/server-monitor/main.go", "package main\nfunc main() {}\n")
        self.commit()
        # Touch both packages so selection includes both manifests.
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true", "build": "true"}}\n')
        self.write("daemons/server-monitor/go.mod", "module fixture\n\ngo 1.24\n")

        output = self.assert_succeeded(self.verify("--list"))
        for planned in (
            "planned yarn web: install",
            "planned yarn web 'lint'",
            "planned yarn web 'test'",
            "planned yarn web 'build'",
            "planned go daemons/server-monitor: prerequisites",
            "planned go daemons/server-monitor 'go build'",
        ):
            self.assertIn(planned, output)
        self.assertNotIn("go daemons/security-hub", output)

    def stub_node(self, version="v22.24.0", with_go=False):
        tools = self.root / "bin"
        tools.mkdir(exist_ok=True)
        (tools / "git").symlink_to(GIT)
        # Keep the stub PATH macOS-stable so /var and /private/var agree.
        for name in ("sh", "env", "cat", "rm", "mktemp", "sed", "head"):
            executable = shutil.which(name)
            if executable:
                (tools / name).symlink_to(executable)
        node = tools / "node"
        node.write_text(f"#!/bin/sh\necho {version}\n", encoding="utf-8")
        node.chmod(0o755)
        yarn = tools / "yarn"
        yarn.write_text(
            "#!/bin/sh\n"
            "if [ \"$1\" = run ]; then\n"
            "  command=$(sed -n \"s/.*\\\"$2\\\": \\\"\\([^\\\"]*\\)\\\".*/\\1/p\" package.json | head -1)\n"
            "  [ -n \"$command\" ] || { echo \"stub: missing script $2\" >&2; exit 1; }\n"
            "  sh -c \"$command\"\n"
            "  exit $?\n"
            "fi\n"
            "exit 0\n",
            encoding="utf-8",
        )
        yarn.chmod(0o755)
        if with_go and shutil.which("go"):
            (tools / "go").symlink_to(shutil.which("go"))
            (tools / "gofmt").symlink_to(shutil.which("gofmt"))
        return {**os.environ, "PATH": str(tools)}

    def test_frontend_failure_blocks_dependent_go_package(self):
        env = self.stub_node(with_go=True)
        self.write(".tool-versions", "nodejs 22.24.0\n")
        # The frontend's declared build script fails, so the owner's go build
        # must not run.
        self.write(
            "daemons/security-hub/frontend/package.json",
            '{"name": "fe", "scripts": {"lint": "true", "format:check": "true",'
            ' "typecheck": "true", "test": "true", "build": "true"}}\n',
        )
        self.write("daemons/security-hub/frontend/yarn.lock", "# fixture\n")
        self.write("daemons/security-hub/go.mod", "module fixture\n")
        self.write("daemons/security-hub/cmd/security-hub/main.go", "package main\n\nfunc main() {}\n")
        self.commit()
        # Touch both packages so selection includes the frontend and its owner.
        # The stub yarn runs the frontend's own "build" script, which fails.
        self.write("daemons/security-hub/go.mod", "module fixture\n\ngo 1.24\n")
        self.write(
            "daemons/security-hub/frontend/package.json",
            '{"name": "fe-changed", "scripts": {"lint": "true", "format:check": "true",'
            ' "typecheck": "true", "test": "true", "build": "exit 1"}}\n',
        )

        result = self.verify(env=env)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("FAILED yarn daemons/security-hub/frontend 'build'", result.stdout)
        self.assertNotIn("go daemons/security-hub 'go build'", result.stdout)

    def test_yarn_package_blocks_on_node_major_mismatch(self):
        env = self.stub_node()
        self.write(".tool-versions", "nodejs 99.0.0\n")
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')
        self.write("web/yarn.lock", "# fixture\n")
        self.write("web/index.ts", "export const value = 1;\n")
        self.commit()
        self.write("web/index.ts", "export const value = 2;\n")

        result = self.verify("--check", "yarn", env=env)
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("BLOCKED yarn web: Node.js 99.0.0 is required", result.stdout)
        self.assertIn("found v22.24.0", result.stdout)

    def test_yarn_package_blocks_on_missing_toolchain(self):
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')
        self.write("web/yarn.lock", "# fixture\n")
        self.write("web/index.ts", "export const value = 1;\n")
        self.commit()
        self.write("web/index.ts", "export const value = 2;\n")
        tools = self.root / "bin"
        tools.mkdir()
        (tools / "git").symlink_to(GIT)

        result = self.verify("--check", "yarn", env={**os.environ, "PATH": str(tools)})
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("BLOCKED yarn web: yarn is required", result.stdout)

    def test_yarn_package_fails_on_undeclared_script_or_lockfile(self):
        env = self.stub_node()
        self.write(".tool-versions", "nodejs 22.24.0\n")
        self.write("web/package.json", '{"name": "fixture", "scripts": {}}\n')
        self.commit()
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')

        result = self.verify("--check", "yarn", env=env)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("FAILED yarn web: yarn.lock is missing", result.stdout)

        self.write("web/yarn.lock", "# fixture\n")
        result = self.verify("--check", "yarn", env=env)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("PASSED yarn web: install (Node.js v22.24.0)", result.stdout)
        for script in ("test", "build"):
            self.assertIn(f"FAILED yarn web {script!r}: script is not declared", result.stdout)

    def test_go_package_blocks_on_missing_toolchain(self):
        self.write("daemons/server-monitor/go.mod", "module fixture\n")
        self.commit()
        self.write("daemons/server-monitor/go.mod", "module fixture\n\ngo 1.24\n")
        tools = self.root / "bin"
        tools.mkdir()
        (tools / "git").symlink_to(GIT)

        result = self.verify("--check", "go", env={**os.environ, "PATH": str(tools)})
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("BLOCKED go daemons/server-monitor: go is required", result.stdout)

    def test_python_package_blocks_on_missing_dependencies(self):
        # A fixture package that needs an import the interpreter lacks.
        self.write("tools/fixture-tool/pyproject.toml", "[project]\nname = 'fixture'\n")
        self.write("tools/fixture-tool/requirements-test.txt", "# fixture\n")
        self.write("tools/fixture-tool/tests/test_fixture.py", "import unittest\n")
        self.commit()
        self.write("tools/fixture-tool/tests/test_fixture.py", "import unittest  # changed\n")
        self.install_verifier(FIXTURE_PYTHON_PACKAGE)

        result = self.verify("--check", "python")
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn(
            "BLOCKED python tools/fixture-tool: test dependencies are not installed:"
            " ModuleNotFoundError: No module named 'fixture_package_that_is_not_installed'",
            result.stdout,
        )

    def test_component_checks_ignore_changes_outside_selected_components(self):
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')
        self.write("web/yarn.lock", "# fixture\n")
        self.write("daemons/server-monitor/go.mod", "module fixture\n")
        self.commit()
        self.write("daemons/server-monitor/go.mod", "module fixture\n\ngo 1.24\n")

        output = self.assert_succeeded(self.verify("--list"))
        self.assertIn("planned go daemons/server-monitor", output)
        self.assertNotIn("yarn web", output)

    def test_component_option_limits_component_checks(self):
        self.write("web/package.json", '{"name": "fixture", "scripts": {"lint": "true"}}\n')
        self.write("web/yarn.lock", "# fixture\n")
        self.write("web/settings.yml", "key: value\n")
        self.write("daemons/server-monitor/go.mod", "module fixture\n")
        self.write("daemons/server-monitor/cmd/server-monitor/main.go", "package main\n\nfunc main() {}\n")
        self.commit()
        self.write("web/settings.yml", "key: changed\n")
        self.write("daemons/server-monitor/go.mod", "module fixture\n\ngo 1.24\n")

        # Only the named package runs component checks...
        output = self.assert_succeeded(self.verify("--component", "daemons/server-monitor", "--list"))
        self.assertIn("planned go daemons/server-monitor", output)
        self.assertNotIn("planned yarn web", output)

        # ...while file checks still cover every selected component.
        output = self.assert_succeeded(
            self.verify("--component", "daemons/server-monitor", "--list", "--check", "yaml")
        )
        self.assertIn("web/settings.yml", output)
        self.assertNotIn("planned", output)

        result = self.verify("--component", "services/nope")
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("unknown component checks: services/nope", result.stdout + result.stderr)

    def test_env_test_fixture_is_checked_but_live_env_is_not(self):
        self.write("services/llm/.env.test", "example: fixture\n")
        self.write("services/llm/.env.yaml", "secret: hidden\n")
        self.write("services/llm/.env.local.yaml", "secret: hidden\n")
        self.write("services/llm/visible.yaml", "visible: value\n")
        self.commit()

        output = self.assert_succeeded(self.verify("--all", "--list", python_flags=("-S",)))
        self.assertIn("visible.yaml", output)
        self.assertNotIn(".env.yaml", output)
        self.assertNotIn(".env.local", output)

        # The verifier never reads or checks .env-style files. A committed
        # .env.test fixture is exempt from the name block; file selection for
        # it is covered by the safe_file unit check below and the YAML checks.
        helper = self.root / "safe-file-check.py"
        helper.write_text(
            "import importlib.machinery, importlib.util, sys\n"
            "from pathlib import Path\n"
            "loader = importlib.machinery.SourceFileLoader('verify', sys.argv[1])\n"
            "spec = importlib.util.spec_from_loader('verify', loader)\n"
            "verify = importlib.util.module_from_spec(spec)\n"
            "loader.exec_module(verify)\n"
            "root = Path(sys.argv[2])\n"
            "print(verify.safe_file(root, Path('services/llm/.env.test')))\n"
            "print(verify.safe_file(root, Path('services/llm/.env')))\n",
            encoding="utf-8",
        )
        safe = subprocess.run(
            [sys.executable, helper.name, str(VERIFIER), str(self.root)],
            cwd=self.root,
            text=True,
            capture_output=True,
        )
        self.assertEqual(safe.returncode, 0, safe.stdout + safe.stderr)
        self.assertEqual(safe.stdout.split(), ["True", "False"])


if __name__ == "__main__":
    unittest.main()
