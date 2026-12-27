"""Stage a per-user LaunchAgent with an explicit, non-secret environment."""

import os
from pathlib import Path
import plistlib
import shutil
import sys
from tempfile import TemporaryDirectory
from urllib.parse import urlsplit


def install(label: str, plist: Path):
    home = Path.home()
    runtime = home / ".local/share/nal-marker-runner"
    logs = home / "Library/Logs/marker-runner"
    token = home / ".config/nal-marker/runner-token"
    if not token.is_file() or token.stat().st_mode & 0o077:
        raise SystemExit("Create ~/.config/nal-marker/runner-token with mode 0600.")
    env = {key: os.environ[key] for key in (
        "MARKER_AXIS_URL", "MARKER_PYTHON", "MARKER_MAX_CONCURRENT",
        "SURYA_IDLE_TIMEOUT_SECONDS", "SURYA_DATA_DIR",
    ) if key in os.environ}
    url = urlsplit(env["MARKER_AXIS_URL"])
    if url.scheme != "https" or not url.hostname or url.username or url.password or url.query or url.fragment:
        raise SystemExit("Use a private HTTPS base URL for MARKER_AXIS_URL.")
    for key in ("MARKER_MAX_CONCURRENT", "SURYA_IDLE_TIMEOUT_SECONDS"):
        if int(env.get(key, "1")) < 1:
            raise SystemExit(f"{key} must be positive.")
    env["MARKER_TOKEN_FILE"] = str(token)
    env["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin"
    for directory in (runtime, logs, plist.parent):
        directory.mkdir(parents=True, exist_ok=True)
    config = {
        "Label": label, "ProgramArguments": [str(runtime / "marker-runner")],
        "EnvironmentVariables": env, "RunAtLoad": True, "KeepAlive": True,
        "ThrottleInterval": 10, "ExitTimeOut": 30,
        "StandardOutPath": str(logs / "runner.log"),
        "StandardErrorPath": str(logs / "runner.err.log"),
    }
    with TemporaryDirectory(dir=runtime) as stage:
        staged = Path(stage)
        shutil.copy2("build/marker-runner", staged / "marker-runner")
        shutil.copy2("task.py", staged / "task.py")
        shutil.copy2("../surya/service.sh", staged / "surya.sh")
        (staged / "agent.plist").write_bytes(plistlib.dumps(config))
        for name in ("task.py", "surya.sh", "marker-runner"):
            (staged / name).replace(runtime / name)
        (staged / "agent.plist").replace(plist)


if __name__ == "__main__":
    install(sys.argv[1], Path(sys.argv[2]))
