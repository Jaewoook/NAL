"""Short-lived helper run by the Python interpreter that owns marker_single."""

from importlib.metadata import version
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time
from zipfile import ZipFile, ZIP_DEFLATED

CLI = Path(os.environ["MARKER_CLI"])
PDF = Path("document.pdf")
IMAGE = re.compile(r"[A-Za-z0-9_.-]+\.(?:png|jpe?g|webp|gif|tiff?)", re.I)
MODES = {"vllm", "balanced", "fast", "no_ocr", "auto", "indra", "surya", "accurate"}
AUX_HOME = Path(__file__).resolve().parent / "aux-home"


def capabilities():
    env = {**os.environ, "COLUMNS": "240", "NO_COLOR": "1", "TERM": "dumb"}
    help_text = subprocess.check_output([CLI, "--help"], text=True, env=env)
    help_text = re.sub(r"\x1b\[[0-9;]*m", "", help_text)
    choices = re.search(r"--mode\s+\[([^\]]+)\]", help_text)
    modes: list[str] = []
    if choices:
        for line in choices[1].splitlines():
            segment = re.sub(r"^[\s│┃|]+", "", line)
            segment = re.split(r"\s{2,}|[│┃]", segment, maxsplit=1)[0]
            for token in re.findall(r"[a-z_]+", segment):
                if token in MODES and token not in modes:
                    modes.append(token)
    if not modes:
        raise RuntimeError("Cannot detect marker_single --mode choices")
    print(json.dumps({"version": version("marker-pdf"), "modes": modes}))


def stop_auxiliary():
    # Surya 0.23 spawns persistent helpers outside the CLI process group.
    # Scope ownership to the dedicated home and require the process to hold
    # its private log open. Never signal a PID based on a stale record alone.
    cache = AUX_HOME / ".cache/datalab/surya"
    failed = []
    for backend in ("fast_layout", "ocr_error", "detection"):
        record = cache / f"{backend}_server.json"
        if record.is_file():
            try:
                stop_helper(backend, record)
            except (ValueError, KeyError, TypeError, OSError, subprocess.TimeoutExpired, RuntimeError):
                failed.append(backend)
    if failed:
        raise RuntimeError(f"Could not clean up auxiliary servers: {failed}")


def stop_helper(backend: str, record: Path):
    data = json.loads(record.read_text())
    pid = data["pid"]
    if type(pid) is not int or pid <= 1 or data["backend"] != backend:
        raise ValueError("Invalid auxiliary process record")
    log = record.with_suffix(".log")

    def owned():
        result = subprocess.run(["/bin/ps", "-ww", "-p", str(pid), "-o", "command="],
                                capture_output=True, text=True)
        if f" -m surya.{backend}.server " not in result.stdout:
            return False
        return subprocess.run(["/usr/sbin/lsof", "-a", "-t", "-p", str(pid), str(log)],
                              capture_output=True, timeout=3).returncode == 0

    if owned():
        try:
            os.kill(pid, signal.SIGTERM)
            for _ in range(25):
                time.sleep(0.1)
                if not owned():
                    break
            else:
                raise RuntimeError("Auxiliary server still running")
        except ProcessLookupError:
            pass
    record.unlink(missing_ok=True)


def check(limit: int):
    from pypdfium2 import PdfDocument, PdfiumError

    try:
        with PdfDocument(PDF) as pdf:
            if not 1 <= len(pdf) <= limit:
                raise SystemExit(10)
    except PdfiumError:
        raise SystemExit(10)


def package(markdown: Path, mode: str):
    text = markdown.read_text(encoding="utf-8")
    metadata = {"marker_version": version("marker-pdf"), "marker_mode": mode}
    with ZipFile("result.zip", "w", compression=ZIP_DEFLATED, compresslevel=1) as bundle:
        for image in markdown.parent.iterdir():
            if image.is_symlink() or not image.is_file() or not IMAGE.fullmatch(image.name):
                continue
            # Marker emits sibling image filenames in Markdown and HTML tables.
            dest = f"images/{image.name}"
            pattern = r"""(?P<prefix>\]\(|src=["'])(?:\./)?""" + re.escape(image.name) + r"""(?=[)"'\s])"""
            text = re.sub(pattern, lambda match: match["prefix"] + dest, text)
            bundle.write(image, dest)
        bundle.writestr("document.md", text)
        bundle.writestr("metadata.json", json.dumps(metadata))


def main():
    action = sys.argv[1]
    if action == "capabilities":
        return capabilities()
    if action == "cleanup":
        return stop_auxiliary()
    mode = sys.argv[2]
    if mode not in MODES:
        raise ValueError("Unknown mode")
    if action == "check":
        check(int(sys.argv[3]))
    elif action == "convert":
        if version("surya-ocr").startswith("0.23."):
            AUX_HOME.mkdir(mode=0o700, exist_ok=True)
            os.environ["HOME"] = str(AUX_HOME)
        subprocess.run([CLI, PDF, "--output_dir", "out", "--output_format", "markdown", "--mode", mode],
                       check=True)
        outputs = list(Path("out").rglob("document.md"))
        if len(outputs) != 1 or outputs[0].is_symlink():
            raise SystemExit(12)
        package(outputs[0], mode)
    else:
        raise ValueError("Unknown task")


if __name__ == "__main__":
    main()
