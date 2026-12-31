"""Single-process Axis queue. All job state transitions run on the ASGI event loop."""

from collections.abc import Collection
from dataclasses import asdict, dataclass
from datetime import datetime
import json
import logging
import math
import os
from pathlib import Path
import re
import secrets
import shutil
from time import time
from typing import Literal, get_args
from zipfile import ZipFile, ZIP_DEFLATED
from zoneinfo import ZoneInfo

Mode = Literal["vllm", "balanced", "fast", "no_ocr", "auto", "indra", "surya", "accurate"]
IMAGE = re.compile(r"images/[A-Za-z0-9_.-]+\.(?:png|jpe?g|webp|gif|tiff?)", re.I)
SHA256_HEX = re.compile(r"[0-9a-f]{64}")


@dataclass(frozen=True)
class Settings:
    root: Path
    mode: str = "vllm"
    max_mib: int = 100
    max_pages: int = 500
    retries: int = 3
    retention_hours: int = 24
    cleanup_seconds: int = 300
    timestamp: str = "%Y-%m-%d-%H-%M"
    timezone: str = "Asia/Seoul"

    max_active: int = 12
    upload_ttl: int = 1
    queue_ttl: int = 24
    failed_ttl: int = 24
    timeout_hours: int = 6
    lease_seconds: int = 120
    heartbeat_seconds: int = 30
    quota_gib: int = 50
    min_free_gib: int = 10
    bundle_mib: int = 1024

    @property
    def bundle_bytes(self):
        return self.bundle_mib * 1024**2

    @classmethod
    def from_env(cls):
        root = Path(os.getenv("MARKER_STORAGE_PATH", "data/pdf-convert")).expanduser()
        if not root.is_absolute():
            root = Path(__file__).resolve().parents[2] / root
        return cls(
            root.resolve(),
            os.getenv("MARKER_DEFAULT_MODE", cls.mode),
            int(os.getenv("MARKER_MAX_FILE_SIZE_MIB", cls.max_mib)),
            int(os.getenv("MARKER_MAX_PAGES", cls.max_pages)),
            int(os.getenv("MARKER_MAX_RETRIES", cls.retries)),
            int(os.getenv("MARKER_RETENTION_HOURS", cls.retention_hours)),
            int(os.getenv("MARKER_CLEANUP_INTERVAL_SECONDS", cls.cleanup_seconds)),
            os.getenv("MARKER_TIMESTAMP_FORMAT", cls.timestamp),
            os.getenv("MARKER_TIMEZONE", cls.timezone),
            max_active=int(os.getenv("MARKER_MAX_ACTIVE_JOBS", cls.max_active)),
            upload_ttl=int(os.getenv("MARKER_UPLOAD_TTL_HOURS", cls.upload_ttl)),
            queue_ttl=int(os.getenv("MARKER_QUEUE_TTL_HOURS", cls.queue_ttl)),
            failed_ttl=int(os.getenv("MARKER_FAILED_JOB_TTL_HOURS", cls.failed_ttl)),
            timeout_hours=int(os.getenv("MARKER_JOB_TIMEOUT_HOURS", cls.timeout_hours)),
            lease_seconds=int(os.getenv("MARKER_LEASE_SECONDS", cls.lease_seconds)),
            heartbeat_seconds=int(os.getenv("MARKER_HEARTBEAT_SECONDS", cls.heartbeat_seconds)),
            quota_gib=int(os.getenv("MARKER_STORAGE_QUOTA_GIB", cls.quota_gib)),
            min_free_gib=int(os.getenv("MARKER_MIN_FREE_SPACE_GIB", cls.min_free_gib)),
            bundle_mib=int(os.getenv("MARKER_MAX_BUNDLE_MIB", cls.bundle_mib)),
        )

    def __post_init__(self):
        if self.mode not in get_args(Mode) or self.retries < 0:
            raise ValueError("Invalid Marker default mode or retry count.")
        if min(self.max_mib, self.max_pages, self.retention_hours, self.cleanup_seconds,
               self.max_active, self.upload_ttl, self.queue_ttl, self.failed_ttl, self.timeout_hours,
               self.lease_seconds, self.heartbeat_seconds, self.quota_gib, self.bundle_mib) < 1:
            raise ValueError("Marker limits and timeouts must be positive.")
        if self.min_free_gib < 0 or self.heartbeat_seconds * 2 >= self.lease_seconds:
            raise ValueError("Free space must be nonnegative and lease must exceed two heartbeat intervals.")
        self.prefix()

    def prefix(self):
        value = datetime.now(ZoneInfo(self.timezone)).strftime(self.timestamp)
        if not re.fullmatch(r"[A-Za-z0-9_-]{1,45}", value):
            raise ValueError("Use a filename-safe MARKER_TIMESTAMP_FORMAT.")
        return value


@dataclass
class Job:
    id: str
    stem: str
    folder: str
    updated: float
    status: str = "uploaded"
    mode: str = ""
    attempts: int = 0
    lease: str = ""
    error: str = ""
    size_bytes: int = 0
    received_bytes: int = 0
    sha256: str = ""


def extract_result(archive: Path, dest: Path, job: Job, limit: int):
    """Accept only the fixed runner format. Never unpack user-supplied paths."""
    seen = set()
    total = 0
    with ZipFile(archive) as bundle:
        for entry in bundle.infolist():
            name = entry.filename
            total += entry.file_size
            if total > limit or len(seen) >= 20000 or name.casefold() in seen:
                raise ValueError("Invalid result size or duplicate entry.")
            seen.add(name.casefold())
            if name == "document.md":
                target = dest / f"{job.stem}.md"
            elif name == "metadata.json" or IMAGE.fullmatch(name):
                target = dest / name
            else:
                raise ValueError("Unexpected file in result.")
            target.parent.mkdir(exist_ok=True)
            with bundle.open(entry) as source, target.open("xb") as output:
                shutil.copyfileobj(source, output)
    if "document.md" not in seen or "metadata.json" not in seen:
        raise ValueError("Missing Markdown or metadata.")
    if (dest / "metadata.json").stat().st_size > 1024**2:
        raise ValueError("Oversized metadata.")
    metadata = json.loads((dest / "metadata.json").read_text(encoding="utf-8"))
    if not isinstance(metadata, dict) or not (dest / f"{job.stem}.md").stat().st_size:
        raise ValueError("Missing output.")
    metadata.update(document_id=job.id, mode=job.mode, filename=f"{job.stem}.pdf")
    (dest / "metadata.json").write_text(json.dumps(metadata, ensure_ascii=False, indent=2), encoding="utf-8")


def make_bundle(folder: Path, filename: str, output: Path):
    with ZipFile(output, "w", compression=ZIP_DEFLATED, compresslevel=1) as bundle:
        for name in (filename, "metadata.json"):
            path = folder / name
            if path.is_symlink():
                raise ValueError("Invalid result file.")
            bundle.write(path, path.relative_to(folder.parent))
        images = folder / "images"
        if images.is_dir() and not images.is_symlink():
            for path in images.iterdir():
                if IMAGE.fullmatch(f"images/{path.name}") and path.is_file() and not path.is_symlink():
                    bundle.write(path, path.relative_to(folder.parent))


class Queue:
    def __init__(self, settings: Settings):
        self.settings = settings
        self.root = settings.root
        self.state = self.root / ".jobs"
        self.state.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.jobs: dict[str, Job] = {}
        for path in self.state.glob("*.json"):
            try:
                job = self.load(path)
            except (ValueError, TypeError, RecursionError, OverflowError, OSError):
                logging.exception("Quarantining invalid Marker record %s", path.name)
                quarantine = self.state / "quarantine" / secrets.token_hex(12)
                quarantine.mkdir(mode=0o700, parents=True)
                for related in (
                    path.with_suffix(".pdf"),
                    path.with_suffix(".part"),
                    self.state / f"{path.stem}.bundle.zip",
                ):
                    if related.exists():
                        related.rename(quarantine / related.name)
                path.rename(quarantine / path.name)
                continue
            self.jobs[job.id] = job
            if job.status in {"ready", "failed"}:
                self.pdf(job).unlink(missing_ok=True)
                self.part(job).unlink(missing_ok=True)
            elif job.status in {"uploaded", "queued", "running"}:
                self.part(job).unlink(missing_ok=True)
                self.bundle(job).unlink(missing_ok=True)
            elif job.status == "uploading":
                self.pdf(job).unlink(missing_ok=True)
                self.bundle(job).unlink(missing_ok=True)
        for path in self.state.glob("*.pdf"):
            job = self.jobs.get(path.stem)
            if job is None or job.status not in {"uploaded", "queued", "running"}:
                path.unlink()
        for path in self.state.glob("*.part"):
            job = self.jobs.get(path.stem)
            if job is None or job.status != "uploading":
                path.unlink()
        for path in self.state.glob("*.bundle.zip"):
            doc_id = path.name.removesuffix(".bundle.zip")
            job = self.jobs.get(doc_id)
            if job is None or job.status != "ready":
                path.unlink()
        for path in self.state.glob(".tmp-*"):
            if path.is_dir():
                shutil.rmtree(path)
            else:
                path.unlink()
        self.expire()

    def load(self, path: Path) -> Job:
        job = Job(**json.loads(path.read_text(encoding="utf-8")))
        # Migrate jobs queued by the previous release without accepting the old CLI alias.
        if job.mode == "quality":
            job.mode = "vllm"
        max_bytes = self.settings.max_mib * 1024**2
        if (path.stem != job.id or not re.fullmatch(r"[a-zA-Z0-9_-]{32}", job.id)
                or not isinstance(job.folder, str) or not job.folder or job.folder.startswith(".")
                or Path(job.folder).name != job.folder or not isinstance(job.stem, str) or not job.stem
                or Path(job.stem).name != job.stem or "\0" in job.folder + job.stem
                or len(job.folder.encode()) > 255 or len(job.stem.encode()) > 150
                or job.status not in {"uploading", "uploaded", "queued", "running", "ready", "failed"}
                or (job.mode not in get_args(Mode)
                    and not (job.status in {"uploading", "uploaded"} and job.mode == ""))
                or type(job.attempts) is not int or job.attempts < 0
                or not isinstance(job.error, str) or not isinstance(job.lease, str)
                or (job.status == "running" and not re.fullmatch(r"[a-zA-Z0-9_-]{32}", job.lease))
                or type(job.size_bytes) is not int or not 0 <= job.size_bytes <= max_bytes
                or type(job.received_bytes) is not int or job.received_bytes < 0
                or (job.size_bytes > 0 and job.received_bytes > job.size_bytes)
                or not isinstance(job.sha256, str)
                or (job.sha256 and not SHA256_HEX.fullmatch(job.sha256))
                or not math.isfinite(job.updated)):
            raise ValueError("Invalid Marker queue record.")
        if job.status == "uploading":
            part = self.part(job)
            if job.size_bytes < 1 or not part.is_file() or part.is_symlink():
                raise ValueError("Missing upload staging file.")
            actual = part.stat().st_size
            if actual < job.received_bytes:
                raise ValueError("Truncated upload staging file.")
            if actual > job.received_bytes:
                with part.open("r+b") as stream:
                    stream.truncate(job.received_bytes)
        metadata = self.root / job.folder / "metadata.json"
        if job.status == "ready" and not metadata.is_file():
            raise ValueError("Missing result metadata.")
        if job.status in {"ready", "running"} and metadata.is_file():
            data = json.loads(metadata.read_text(encoding="utf-8"))
            if not isinstance(data, dict) or data.get("document_id") != job.id:
                raise ValueError("Result ownership mismatch.")
            if job.status == "running":
                self.ready(job)
        return job

    def pdf(self, job: Job) -> Path:
        return self.state / f"{job.id}.pdf"

    def part(self, job: Job) -> Path:
        return self.state / f"{job.id}.part"

    def bundle(self, job: Job) -> Path:
        return self.state / f"{job.id}.bundle.zip"

    def save(self, job: Job):
        job.updated = time()
        staged = self.state / f".tmp-{job.id}"
        staged.write_text(json.dumps(asdict(job)), encoding="utf-8")
        staged.replace(self.state / f"{job.id}.json")
        self.jobs[job.id] = job

    def _reserve_folder(self, filename: str) -> tuple[str, str]:
        name = Path(filename.replace("\\", "/")).stem
        stem = re.sub(r"[^\w .()-]", "_", name).strip(" .") or "document"
        stem = stem.encode()[:150].decode(errors="ignore").rstrip(" .")
        base = f"{self.settings.prefix()}-{stem}"
        folder = base
        reserved = {job.folder.casefold() for job in self.jobs.values()}
        number = 1
        while folder.casefold() in reserved or (self.root / folder).exists():
            number += 1
            folder = f"{base}-{number}"
        return stem, folder

    def begin_upload(self, filename: str, size_bytes: int, mode: Mode | None = None) -> Job:
        max_bytes = self.settings.max_mib * 1024**2
        if not 1 <= size_bytes <= max_bytes:
            raise ValueError(f"Upload exceeds {self.settings.max_mib} MiB.")
        stem, folder = self._reserve_folder(filename)
        job = Job(
            secrets.token_urlsafe(24),
            stem,
            folder,
            time(),
            status="uploading",
            mode=mode or "",
            size_bytes=size_bytes,
            received_bytes=0,
        )
        part = self.part(job)
        part.write_bytes(b"")
        try:
            self.save(job)
        except OSError:
            part.unlink(missing_ok=True)
            raise
        return job

    def finish_upload(self, job: Job, sha256: str):
        self.part(job).replace(self.pdf(job))
        job.status = "uploaded"
        job.sha256 = sha256
        self.save(job)

    def add(self, filename: str, source: Path, mode: Mode | None = None) -> Job:
        stem, folder = self._reserve_folder(filename)
        size = source.stat().st_size
        job = Job(
            secrets.token_urlsafe(24),
            stem,
            folder,
            time(),
            mode=mode or "",
            size_bytes=size,
            received_bytes=size,
        )
        source.replace(self.pdf(job))
        try:
            self.save(job)
        except OSError:
            self.pdf(job).unlink(missing_ok=True)
            raise
        return job

    def enqueue(self, job: Job, mode: Mode | None):
        if job.status == "uploaded":
            job.mode = job.mode or mode or self.settings.mode
            job.status = "queued"
            self.save(job)

    def claim(self) -> Job | None:
        self.reap()
        queued = (job for job in self.jobs.values() if job.status == "queued")
        job = min(queued, key=lambda item: item.updated, default=None)
        if job:
            job.attempts += 1
            job.status = "running"
            job.lease = secrets.token_urlsafe(24)
            self.save(job)
        return job

    def owns(self, job: Job, lease: str) -> bool:
        return (job.status == "running" and secrets.compare_digest(job.lease, lease)
                and time() - job.updated < self.settings.lease_seconds)

    def reap(self):
        for job in self.jobs.values():
            if job.status == "running" and time() - job.updated >= self.settings.lease_seconds:
                self.fail(job, "Atlas stopped responding.", True)
            elif job.status == "queued" and time() - job.updated >= self.settings.queue_ttl * 3600:
                self.fail(job, "Queue wait limit exceeded. Resubmit the PDF.", False)

    def fail(self, job: Job, message: str, retry: bool):
        job.lease = ""
        if retry and job.attempts <= self.settings.retries:
            job.status = "queued"
        else:
            job.status = "failed"
            job.error = message
        self.save(job)
        if job.status == "failed":
            self.pdf(job).unlink(missing_ok=True)
            self.part(job).unlink(missing_ok=True)

    def ready(self, job: Job):
        job.status = "ready"
        self.save(job)
        self.pdf(job).unlink(missing_ok=True)
        self.part(job).unlink(missing_ok=True)

    def remove(self, job: Job):
        if job.status == "ready":
            folder = self.root / job.folder
            if folder.is_dir():
                metadata = json.loads((folder / "metadata.json").read_text())
                if not isinstance(metadata, dict) or metadata.get("document_id") != job.id:
                    raise ValueError("Result ownership mismatch.")
                shutil.rmtree(folder)
        self.pdf(job).unlink(missing_ok=True)
        self.part(job).unlink(missing_ok=True)
        self.bundle(job).unlink(missing_ok=True)
        (self.state / f"{job.id}.json").unlink(missing_ok=True)
        del self.jobs[job.id]

    def expire(self, active_bundles: Collection[str] = ()):
        self.reap()
        lifetimes = {
            "uploading": self.settings.upload_ttl,
            "uploaded": self.settings.upload_ttl,
            "ready": self.settings.retention_hours,
            "failed": self.settings.failed_ttl,
        }
        now = time()
        for job in list(self.jobs.values()):
            age = now - job.updated
            ttl = lifetimes.get(job.status)
            if ttl is not None and age >= ttl * 3600:
                if job.status == "ready" and job.id in active_bundles:
                    continue
                try:
                    self.remove(job)
                except (OSError, ValueError):
                    logging.exception("Could not remove expired Marker result %s", job.id)
                continue
            if job.status == "ready" and job.id not in active_bundles:
                bundle_path = self.bundle(job)
                try:
                    if bundle_path.is_file() and now - bundle_path.stat().st_mtime >= self.settings.upload_ttl * 3600:
                        bundle_path.unlink(missing_ok=True)
                except OSError:
                    logging.exception("Could not evict idle Marker bundle cache %s", job.id)
