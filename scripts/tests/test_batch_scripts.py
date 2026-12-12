import json
import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BACKUP = ROOT.parent / "batch" / "backup-volumes.sh"
RESTORE = ROOT.parent / "batch" / "restore-volumes.sh"


class StubbedBatchTest(unittest.TestCase):
    """Runs the batch scripts against stub docker/rclone binaries.

    The stubs share a fake state directory: docker reports volumes from
    `volumes.txt` and streams a fixed tar payload; rclone records uploads
    and reports sizes. STUB_MODE steers failure scenarios.
    """

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.state = self.root / "state"
        self.state.mkdir()
        (self.state / "volumes.txt").write_text("alpha_data\nbeta_data\n", encoding="utf-8")
        import gzip as _gzip
        payload = _gzip.compress(b"tar-bytes" * 10)
        (self.state / "payload.bin").write_bytes(payload)
        (self.state / "object.bin").write_bytes(payload)
        self.calls_log = self.state / "calls.log"
        self.calls_log.touch()

        bin_dir = self.root / "bin"
        bin_dir.mkdir()
        self.write_stub(bin_dir / "docker", self.DOCKER_STUB)
        self.write_stub(bin_dir / "rclone", self.RCLONE_STUB)
        for name in ("sh", "bash", "sed", "wc", "tr", "gzip", "tar", "cat", "rm", "mktemp", "date", "sort", "tee", "tail", "python3", "head"):
            executable = shutil.which(name)
            if executable:
                (bin_dir / name).symlink_to(executable)
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "NAL_BACKUP_REMOTE": "stub:bucket/nal",
            "STUB_STATE": str(self.state),
            "STUB_CALLS": str(self.calls_log),
            "STUB_MODE": "ok",
        }

    @staticmethod
    def write_stub(path, body):
        path.write_text("#!/bin/bash\n" + body, encoding="utf-8")
        path.chmod(path.stat().st_mode | stat.S_IEXEC)

    DOCKER_STUB = """
set -e
echo "docker $*" >> "$STUB_CALLS"
case "$1 $2" in
  "volume ls") cat "$STUB_STATE/volumes.txt"; exit 0 ;;
  "volume inspect") exit 0 ;;
  "volume create") echo "$3"; exit 0 ;;
  run*)
    case " $* " in
      *" xzf "*) cat > /dev/null; exit 0 ;;   # restore write path
    esac
    if [ "$STUB_MODE" = "tar-fail" ]; then echo "tar: I/O error" >&2; exit 2; fi
    cat "$STUB_STATE/payload.bin"
    exit 0 ;;
esac
"""

    RCLONE_STUB = """
set -e
echo "rclone $*" >> "$STUB_CALLS"
is_remote() { case "$1" in stub:*) return 0 ;; *) return 1 ;; esac; }
case "$1" in
  lsf)
    printf 'alpha_data_20260101-000000.tar.gz\\nalpha_data_20260102-000000.tar.gz\\n'
    exit 0 ;;
  copyto)
    src="$2"; dest="$3"
    if is_remote "$src"; then
      # Download: the remote object's bytes are served from object.bin.
      [ "$STUB_MODE" = "download-fail" ] && exit 1
      if [ "$STUB_MODE" = "corrupt" ]; then
        printf 'not gzip data' > "$dest"
      else
        cp "$STUB_STATE/object.bin" "$dest"
      fi
      exit 0
    fi
    # Upload: record what arrived.
    cp "$src" "$STUB_STATE/upload.bin"
    exit 0 ;;
  size)
    bytes=0
    if [ -f "$STUB_STATE/upload.bin" ]; then bytes=$(wc -c < "$STUB_STATE/upload.bin" | tr -d '[:space:]'); fi
    if [ "$STUB_MODE" = "size-mismatch" ]; then bytes=$((bytes + 1)); fi
    echo "{\\"bytes\\": $bytes, \\"count\\": 1}"
    exit 0 ;;
esac
exit 0
"""

    def run_script(self, script, *args, mode="ok", extra_env=None, stdin=""):
        env = {**self.env, "STUB_MODE": mode, **(extra_env or {})}
        return subprocess.run(
            ["bash", str(script), *args],
            env=env,
            text=True,
            capture_output=True,
            input=stdin,
            cwd=self.root,
        )

    def calls(self):
        return self.calls_log.read_text(encoding="utf-8")

    # --- backup -----------------------------------------------------------

    def test_backup_dry_run_lists_volumes_without_uploading(self):
        result = self.run_script(BACKUP, "--dry-run")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("alpha_data", result.stdout)
        self.assertIn("beta_data", result.stdout)
        self.assertNotIn("rclone", self.calls())
        self.assertNotIn("docker run", self.calls())

    def test_backup_uploads_and_verifies_each_volume(self):
        result = self.run_script(BACKUP)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("verified stub:bucket/nal/alpha_data_", result.stdout)
        self.assertIn("verified stub:bucket/nal/beta_data_", result.stdout)
        self.assertIn("rclone copyto", self.calls())
        self.assertIn("rclone size", self.calls())

    def test_backup_fails_when_tar_fails(self):
        result = self.run_script(BACKUP, "alpha_data", mode="tar-fail")
        self.assertEqual(result.returncode, 1)
        self.assertNotIn("rclone copyto", self.calls())

    def test_backup_fails_on_remote_size_mismatch(self):
        result = self.run_script(BACKUP, "alpha_data", mode="size-mismatch")
        self.assertEqual(result.returncode, 1)
        self.assertIn("expected", result.stderr)

    def test_backup_requires_remote(self):
        result = self.run_script(BACKUP, extra_env={"NAL_BACKUP_REMOTE": ""})
        self.assertEqual(result.returncode, 1)
        self.assertIn("NAL_BACKUP_REMOTE is not set", result.stderr)

    # --- restore ----------------------------------------------------------

    def test_restore_list_shows_backups(self):
        result = self.run_script(RESTORE, "list", "alpha_data")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("alpha_data_20260102-000000.tar.gz", result.stdout)

    def test_restore_dry_run_verifies_without_writing(self):
        result = self.run_script(RESTORE, "--dry-run", "alpha_data")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("dry run: would overwrite existing volume 'alpha_data'", result.stdout)
        self.assertIn("alpha_data_20260102-000000.tar.gz", result.stdout)
        self.assertNotIn("docker run", self.calls())
        self.assertNotIn("docker volume create", self.calls())

    def test_restore_uses_latest_backup_and_writes_volume(self):
        # The stub reports the volume exists, so the overwrite prompt
        # fires; answer it.
        result = self.run_script(RESTORE, "alpha_data", stdin="y\n")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("alpha_data_20260102-000000.tar.gz", result.stdout)
        self.assertIn("restoring alpha_data", result.stdout)

    def test_restore_refuses_corrupt_archive(self):
        # A non-gzip archive must stop the restore before any volume write.
        (self.state / "upload.bin").write_text("not gzip data", encoding="utf-8")
        result = self.run_script(RESTORE, "alpha_data", mode="corrupt")
        self.assertEqual(result.returncode, 1)
        self.assertIn("gzip integrity check", result.stderr)
        self.assertNotIn("restoring alpha_data", result.stdout)

    def test_restore_fails_cleanly_when_download_fails(self):
        result = self.run_script(RESTORE, "alpha_data", mode="download-fail")
        self.assertEqual(result.returncode, 1)
        self.assertIn("failed to download", result.stderr)
        self.assertNotIn("restoring alpha_data", result.stdout)

    def test_restore_abort_on_empty_confirmation(self):
        result = self.run_script(RESTORE, "alpha_data", stdin="\n")
        self.assertEqual(result.returncode, 1)
        self.assertIn("Aborted", result.stderr)
        self.assertNotIn("restoring alpha_data", result.stdout)


if __name__ == "__main__":
    unittest.main()
