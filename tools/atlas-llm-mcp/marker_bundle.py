"""Validate and publish an Axis result without overwriting workspace files."""

import os
from pathlib import Path
import re
import shutil
from urllib.parse import quote
from zipfile import ZipFile


def bundle_limit() -> int:
    return int(os.getenv("MARKER_MAX_BUNDLE_MIB", "1024")) * 1024**2


def checked_name(value: str) -> str:
    if not value or value in {".", ".."} or any(char in value for char in "/\\:\0"):
        raise ValueError("Invalid conversion result name.")
    return value


def publish(archive: Path, folder: str, filename: str, target: Path) -> Path:
    """Extract into private staging on the destination filesystem."""
    checked_name(folder)
    checked_name(filename)
    if not filename.endswith(".md"):
        raise ValueError("Invalid Markdown filename.")
    stage = archive.parent / "output"
    stage.mkdir()
    limit = bundle_limit()
    total = 0
    with ZipFile(archive) as bundle:
        for entry in bundle.infolist():
            total += entry.file_size
            if total > limit or len(bundle.filelist) > 20000:
                raise ValueError("Oversized conversion bundle.")
            prefix = folder + "/"
            name = entry.filename.removeprefix(prefix)
            if not entry.filename.startswith(prefix) or not (
                name in {filename, "metadata.json"} or
                re.fullmatch(r"images/[A-Za-z0-9_.-]+\.(png|jpe?g|webp|gif|tiff?)", name, re.I)
            ):
                raise ValueError("Invalid conversion bundle path.")
            path = stage / name
            path.parent.mkdir(exist_ok=True)
            with bundle.open(entry) as source, path.open("xb") as dest:
                shutil.copyfileobj(source, dest)
    markdown = stage / filename
    if not markdown.is_file() or not (stage / "metadata.json").is_file():
        raise ValueError("Incomplete conversion bundle.")
    if target.exists():
        raise FileExistsError(target)
    if target.name == folder or target.suffix.lower() != ".md":
        stage.rename(target)
        return target / filename

    # Preserve the caller's exact Markdown destination and isolate its assets.
    assets = target.with_suffix(".assets")
    if assets.exists():
        raise FileExistsError(assets)
    text = markdown.read_text(encoding="utf-8")
    base = quote(assets.name, safe="")
    text = re.sub(r"""(\]\(|src=["'])images/""", lambda m: m[1] + base + "/images/", text)
    staged_md = archive.parent / "custom.md"
    staged_md.write_text(text, encoding="utf-8")
    markdown.unlink()
    stage.rename(assets)
    try:
        target.hardlink_to(staged_md)
    except OSError:
        assets.rename(stage)
        raise
    return target
