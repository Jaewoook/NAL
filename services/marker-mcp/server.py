"""Axis MCP, document storage and authenticated long polling for the Atlas runner."""

import asyncio
import base64
import binascii
from contextlib import asynccontextmanager, suppress
import hashlib
import logging
import os
from pathlib import Path
import re
import secrets
import shutil
from tempfile import TemporaryDirectory
from time import monotonic
from typing import Annotated, Any, Callable, get_args
import weakref
from zipfile import BadZipFile, ZipFile

from mcp.server.fastmcp import FastMCP
from mcp.server.transport_security import TransportSecuritySettings
from pydantic import Field
from starlette.applications import Starlette
from starlette.exceptions import HTTPException
from starlette.middleware import Middleware
from starlette.middleware.base import BaseHTTPMiddleware
from starlette.requests import ClientDisconnect, Request
from starlette.responses import FileResponse, JSONResponse, PlainTextResponse, Response
from starlette.routing import Mount, Route

from jobs import Mode, Queue, Settings, extract_result, make_bundle

logger = logging.getLogger(__name__)
# 1.5 MiB raw -> exactly 2.0 MiB base64 JSON, staying well below LiteLLM's 4 MiB MCP body limit.
CHUNK_BYTES = 1536 * 1024
MAX_CHUNK_BYTES = 2 * 1024 * 1024
MAX_BASE64_CHARS = ((MAX_CHUNK_BYTES + 2) // 3) * 4
DOC_ID_RE = re.compile(r"[A-Za-z0-9_-]{32}")
SHA256_RE = re.compile(r"[0-9a-fA-F]{64}")

FAILURES = {
    "unsupported": "Installed Marker lacks the selected mode. Check available modes and resubmit.",
    "invalid": "Cannot open this PDF. Check its contents, encryption and page count.",
    "surya": "Surya could not load its vision model.",
    "conversion": "Marker could not convert this PDF.",
    "storage": "Axis storage limit reached. Free space before resubmitting.",
    "transfer": "The runner could not transfer the document.",
    "output": "Marker produced an invalid or oversized result.",
}


def tree_size(root: Path, state: Path | None = None) -> int:
    total = 0
    for path in root.iterdir():
        if root == state and path.name.startswith(".tmp-"):
            continue  # Temporary transfers already have space reserved.
        try:
            if not path.is_symlink():
                total += tree_size(path, state) if path.is_dir() else path.stat().st_size
        except FileNotFoundError:
            continue  # Concurrent expiry or publication
    return total


def write_part_chunk(path: Path, offset: int, data: bytes) -> None:
    with path.open("r+b") as stream:
        stream.seek(offset)
        stream.write(data)
        stream.truncate(offset + len(data))
        stream.flush()


def read_slice(path: Path, offset: int, count: int) -> bytes:
    with path.open("rb") as stream:
        stream.seek(offset)
        return stream.read(count)


def has_pdf_header(path: Path) -> bool:
    with path.open("rb") as stream:
        return b"%PDF-" in stream.read(1024)


def file_sha256(path: Path) -> tuple[int, str]:
    digest = hashlib.sha256()
    total = 0
    with path.open("rb") as stream:
        while block := stream.read(256 * 1024):
            total += len(block)
            digest.update(block)
    return total, digest.hexdigest()


class Storage:
    """Serialize capacity checks and account for simultaneous uploads, extraction and downloads."""

    def __init__(self, queue: Queue):
        self.queue = queue
        self.reserved = 0
        self.lock = asyncio.Lock()

    def pending_upload_bytes(self) -> int:
        total = 0
        for job in self.queue.jobs.values():
            if job.status == "uploading":
                try:
                    on_disk = self.queue.part(job).stat().st_size
                except FileNotFoundError:
                    on_disk = 0
                total += max(0, job.size_bytes - on_disk)
        return total

    async def _check_capacity_locked(self, size: int) -> None:
        q = self.queue
        # A previous transfer can publish and release its reservation during the scan.
        # Count both active in-flight reservations and remaining unwritten chunked uploads.
        needed = self.reserved + self.pending_upload_bytes() + size
        used = await asyncio.to_thread(tree_size, q.root, q.state)
        free = shutil.disk_usage(q.root).free
        if (used + needed > q.settings.quota_gib * 1024**3
                or free - needed < q.settings.min_free_gib * 1024**3):
            raise HTTPException(507, "Axis storage limit reached. Try again after space is available.")

    @asynccontextmanager
    async def reserve(self, size: int):
        async with self.lock:
            await self._check_capacity_locked(size)
            self.reserved += size
        try:
            yield
        finally:
            self.reserved -= size

    async def reserve_upload(self, size: int, create_job: Callable[[], Any]) -> Any:
        async with self.lock:
            await self._check_capacity_locked(size)
            return create_job()


def expanded_size(archive: Path, limit: int) -> int:
    with ZipFile(archive) as bundle:
        size = sum(entry.file_size for entry in bundle.infolist())
        if size > limit or len(bundle.infolist()) > 20000:
            raise ValueError("Oversized archive.")
        return size


def transfer_size(request: Request, limit: int) -> int:
    length = request.headers.get("content-length")
    if length is None:
        return limit
    if not length.isdecimal() or len(length) > 20:
        raise HTTPException(400, "Invalid Content-Length.")
    if int(length) > limit:
        raise HTTPException(413, f"Upload exceeds {limit // 1024**2} MiB.")
    return int(length)


async def receive(request: Request, path: Path, limit: int):
    count = 0
    try:
        async with asyncio.timeout(300):
            with path.open("wb") as stream:
                async for chunk in request.stream():
                    count += len(chunk)
                    if count > limit:
                        raise HTTPException(413, f"Upload exceeds {limit // 1024**2} MiB.")
                    stream.write(chunk)
    except (ClientDisconnect, TimeoutError):
        raise HTTPException(408, "Upload interrupted.")


def read_chunk(path: Path, offset: int, count: int) -> dict:
    with path.open(encoding="utf-8") as stream:
        remaining = offset
        while remaining:
            skipped = stream.read(min(remaining, 65536))
            if not skipped:
                break
            remaining -= len(skipped)
        chunk = stream.read(count + 1)
    return {"markdown": chunk[:count], "next_offset": offset + count if len(chunk) > count else None}


def create_app(token: str, worker_token: str, settings: Settings | None = None) -> Starlette:
    if min(len(token), len(worker_token)) < 32 or token == worker_token:
        raise ValueError("Set distinct Marker client and worker tokens of at least 32 characters.")
    settings = settings or Settings.from_env()
    queue = Queue(settings)
    storage = Storage(queue)
    available = asyncio.Event()
    version = ""
    modes: tuple[str, ...] = ()
    seen = None
    job_locks: weakref.WeakValueDictionary[str, asyncio.Lock] = weakref.WeakValueDictionary()
    bundle_meta: dict[str, tuple[int, str]] = {}
    active_bundles: dict[str, int] = {}

    def lock_for(document_id: str) -> asyncio.Lock:
        lock = job_locks.get(document_id)
        if lock is None:
            lock = asyncio.Lock()
            job_locks[document_id] = lock
        return lock

    def advertise(request: Request):
        nonlocal version, modes, seen
        reported = request.headers.get("x-marker-version", "")
        if not reported:
            return
        choices = tuple(request.headers.get("x-marker-modes", "").split(","))
        if not re.fullmatch(r"[0-9A-Za-z.+_-]{1,64}", reported) or not all(
                mode in get_args(Mode) for mode in choices):
            raise HTTPException(400, "Invalid Marker capabilities.")
        version, modes, seen = reported, choices, monotonic()

    mcp = FastMCP(
        "marker",
        instructions=(
            "Check get_capabilities, upload a PDF via begin_pdf_upload and upload_pdf_chunk "
            "(or cancel an incomplete upload with abort_pdf_upload), "
            "queue/poll with convert_pdf, and retrieve the ZIP archive with download_bundle_chunk."
        ),
        stateless_http=True,
        json_response=True,
        transport_security=TransportSecuritySettings(enable_dns_rebinding_protection=False),
    )

    async def cleanup():
        while True:
            await asyncio.sleep(settings.cleanup_seconds)
            try:
                queue.expire(active_bundles)
                for doc_id in list(bundle_meta):
                    job = queue.jobs.get(doc_id)
                    if job is None or job.status != "ready" or not queue.bundle(job).is_file():
                        bundle_meta.pop(doc_id, None)
            except (ValueError, OSError):
                logger.exception("Could not clean up expired conversions")

    @asynccontextmanager
    async def lifespan(_app):
        async with mcp.session_manager.run():
            task = asyncio.create_task(cleanup())
            try:
                yield
            finally:
                task.cancel()
                with suppress(asyncio.CancelledError):
                    await task

    @mcp.tool()
    async def get_capabilities() -> dict[str, Any]:
        """Return installed Marker version, supported native modes, limits and transfer chunk size."""
        if seen is None or monotonic() - seen > max(90, settings.lease_seconds):
            return {
                "status": "unavailable",
                "code": 503,
                "error": "Waiting for Atlas to report supported Marker modes. Try again shortly.",
            }
        return {
            "status": "ok",
            "version": version,
            "modes": list(modes),
            "default_mode": settings.mode,
            "max_bytes": settings.max_mib * 1024**2,
            "max_pages": settings.max_pages,
            "max_bundle_bytes": settings.bundle_bytes,
            "chunk_bytes": CHUNK_BYTES,
        }

    @mcp.tool()
    async def begin_pdf_upload(
        filename: Annotated[str, Field(min_length=1, max_length=512)],
        size_bytes: Annotated[int, Field(ge=1)],
        mode: Mode | None = None,
    ) -> dict[str, Any]:
        """Reserve a conversion slot and storage capacity for a chunked PDF upload."""
        max_bytes = settings.max_mib * 1024**2
        if size_bytes > max_bytes:
            return {"status": "error", "code": 413, "error": f"Upload exceeds {settings.max_mib} MiB."}
        selected = mode or settings.mode
        if selected not in get_args(Mode) or (modes and selected not in modes):
            detail = (
                f"Selected mode {selected} unavailable. Supported modes: {', '.join(modes)}."
                if modes
                else "Selected mode unavailable. Check supported Marker modes."
            )
            return {"status": "error", "code": 422, "error": detail}

        def create_job():
            active = sum(
                job.status in {"uploading", "uploaded", "queued", "running"}
                for job in queue.jobs.values()
            )
            if active >= settings.max_active:
                raise HTTPException(429, "Conversion queue is full.")
            uploading = sum(job.status == "uploading" for job in queue.jobs.values())
            max_uploading = max(1, settings.max_active // 2)
            if uploading >= max_uploading:
                raise HTTPException(429, "Too many uploads in progress. Try again later.")
            return queue.begin_upload(filename, size_bytes, mode)

        try:
            job = await storage.reserve_upload(size_bytes + 4096, create_job)
        except HTTPException as exc:
            return {"status": "error", "code": exc.status_code, "error": str(exc.detail)}
        return {
            "status": "uploading",
            "document_id": job.id,
            "folder": job.folder,
            "mode": job.mode or settings.mode,
            "size_bytes": job.size_bytes,
            "next_offset": 0,
            "chunk_bytes": CHUNK_BYTES,
        }

    @mcp.tool()
    async def upload_pdf_chunk(
        document_id: str,
        offset: Annotated[int, Field(ge=0)],
        data_base64: str,
        finalize: bool = False,
        sha256: str = "",
    ) -> dict[str, Any]:
        """Upload a base64-encoded PDF chunk sequentially. Set finalize=true on the final chunk."""
        if not DOC_ID_RE.fullmatch(document_id):
            return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
        if sha256 and not SHA256_RE.fullmatch(sha256):
            return {"status": "error", "code": 400, "error": "Invalid SHA-256 digest format."}
        if len(data_base64) > MAX_BASE64_CHARS:
            return {
                "status": "error",
                "code": 413,
                "error": f"Chunk exceeds maximum size of {MAX_CHUNK_BYTES} bytes.",
            }
        try:
            raw = base64.b64decode(data_base64, validate=True) if data_base64 else b""
        except (binascii.Error, ValueError):
            return {"status": "error", "code": 400, "error": "Invalid base64 chunk data."}
        if len(raw) > MAX_CHUNK_BYTES:
            return {
                "status": "error",
                "code": 413,
                "error": f"Chunk exceeds maximum size of {MAX_CHUNK_BYTES} bytes.",
            }

        lock = lock_for(document_id)
        try:
            async with lock:
                job = queue.jobs.get(document_id)
                if job is None:
                    return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
                if job.status != "uploading":
                    if (finalize and sha256 and job.sha256
                            and job.status in {"uploaded", "queued", "running", "ready"}
                            and secrets.compare_digest(job.sha256, sha256.lower())):
                        return {
                            "status": job.status,
                            "document_id": job.id,
                            "folder": job.folder,
                            "mode": job.mode or settings.mode,
                            "size_bytes": job.size_bytes,
                            "sha256": job.sha256,
                        }
                    return {"status": "error", "code": 409, "error": "Document upload is already finalized."}

                if not raw and not (finalize and offset == job.size_bytes):
                    return {"status": "error", "code": 400, "error": "Chunk data must be non-empty."}

                part_path = queue.part(job)
                if offset < job.received_bytes:
                    if offset + len(raw) > job.received_bytes:
                        return {
                            "status": "error",
                            "code": 409,
                            "error": f"Overlapping chunk offset {offset}; expected {job.received_bytes}.",
                            "next_offset": job.received_bytes,
                        }
                    if raw:
                        existing = await asyncio.to_thread(read_slice, part_path, offset, len(raw))
                        if not secrets.compare_digest(existing, raw):
                            return {
                                "status": "error",
                                "code": 409,
                                "error": f"Chunk data mismatch at offset {offset}.",
                                "next_offset": job.received_bytes,
                            }
                elif offset > job.received_bytes:
                    return {
                        "status": "error",
                        "code": 409,
                        "error": f"Unexpected chunk offset {offset}; expected {job.received_bytes}.",
                        "next_offset": job.received_bytes,
                    }
                elif offset + len(raw) > job.size_bytes:
                    return {
                        "status": "error",
                        "code": 413,
                        "error": "Chunk extends past declared upload size.",
                        "next_offset": job.received_bytes,
                    }
                elif raw:
                    await asyncio.to_thread(write_part_chunk, part_path, offset, raw)
                    job.received_bytes = offset + len(raw)
                    queue.save(job)
                    if job.received_bytes >= min(job.size_bytes, 1024):
                        if not await asyncio.to_thread(has_pdf_header, part_path):
                            queue.remove(job)
                            return {"status": "error", "code": 422, "error": "Upload is missing a PDF header."}

                if not finalize:
                    return {
                        "status": "uploading",
                        "document_id": job.id,
                        "folder": job.folder,
                        "received_bytes": job.received_bytes,
                        "next_offset": job.received_bytes,
                    }

                if job.received_bytes != job.size_bytes:
                    return {
                        "status": "error",
                        "code": 400,
                        "error": f"Incomplete upload ({job.received_bytes} of {job.size_bytes} bytes received).",
                        "next_offset": job.received_bytes,
                    }
                if not await asyncio.to_thread(has_pdf_header, part_path):
                    queue.remove(job)
                    return {"status": "error", "code": 422, "error": "Upload is missing a PDF header."}
                actual_size, actual_sha = await asyncio.to_thread(file_sha256, part_path)
                if actual_size != job.size_bytes:
                    return {
                        "status": "error",
                        "code": 400,
                        "error": "Upload size mismatch.",
                        "next_offset": job.received_bytes,
                    }
                if sha256 and not secrets.compare_digest(actual_sha, sha256.lower()):
                    return {"status": "error", "code": 422, "error": "Uploaded PDF checksum mismatch."}
                queue.finish_upload(job, actual_sha)
                return {
                    "status": job.status,
                    "document_id": job.id,
                    "folder": job.folder,
                    "mode": job.mode or settings.mode,
                    "size_bytes": job.size_bytes,
                    "sha256": actual_sha,
                }
        except FileNotFoundError:
            return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}

    @mcp.tool()
    async def abort_pdf_upload(document_id: str) -> dict[str, Any]:
        """Cancel an incomplete chunked PDF upload and release its reserved slot and disk space."""
        if not DOC_ID_RE.fullmatch(document_id):
            return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
        lock = lock_for(document_id)
        async with lock:
            job = queue.jobs.get(document_id)
            if job is None:
                return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
            if job.status != "uploading":
                return {
                    "status": "error",
                    "code": 409,
                    "error": "Only incomplete uploads can be aborted.",
                }
            queue.remove(job)
            return {"status": "aborted", "document_id": document_id}

    @mcp.tool()
    async def convert_pdf(
        document_id: str,
        offset: Annotated[int, Field(ge=0)] = 0,
        max_chars: Annotated[int, Field(ge=1, le=12000)] = 6000,
        mode: Mode | None = None,
    ) -> dict[str, Any]:
        """Queue or poll conversion. Select a native Marker mode (vllm for quality) on the first call.

        Poll with the same document_id. Read more text with next_offset or retrieve the complete
        Markdown and images archive with download_bundle_chunk when ready.
        """
        job = queue.jobs.get(document_id)
        if job is None:
            return {"status": "failed", "error": "Document ID is unknown or expired."}
        if job.status == "uploading":
            return {
                "status": "uploading",
                "document_id": job.id,
                "folder": job.folder,
                "received_bytes": job.received_bytes,
                "size_bytes": job.size_bytes,
                "error": "Upload is incomplete. Finish uploading before converting.",
            }
        if job.status == "uploaded":
            selected = job.mode or mode or settings.mode
            if modes and selected not in modes:
                return {
                    "status": "failed",
                    "error": f"Selected mode {selected} unavailable. Supported modes: {', '.join(modes)}.",
                }
            queue.enqueue(job, mode)
            available.set()
        result: dict[str, Any] = {
            "document_id": job.id,
            "status": job.status,
            "folder": job.folder,
            "filename": f"{job.stem}.md",
            "mode": job.mode,
        }
        if job.status == "failed":
            result["error"] = job.error
        if job.status == "ready":
            path = queue.root / job.folder / result["filename"]
            result.update(await asyncio.to_thread(read_chunk, path, offset, max_chars))
        return result

    @mcp.tool(structured_output=False)
    async def download_bundle_chunk(
        document_id: str,
        offset: Annotated[int, Field(ge=0)] = 0,
        max_bytes: Annotated[int, Field(ge=1, le=MAX_CHUNK_BYTES)] = CHUNK_BYTES,
    ) -> dict[str, Any]:
        """Download a base64-encoded chunk of the completed result ZIP bundle."""
        if not DOC_ID_RE.fullmatch(document_id):
            return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
        lock = lock_for(document_id)
        active_bundles[document_id] = active_bundles.get(document_id, 0) + 1
        try:
            async with lock:
                job = queue.jobs.get(document_id)
                if job is None:
                    return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
                if job.status != "ready":
                    return {
                        "status": "error",
                        "code": 409,
                        "error": job.error or "Document is still processing.",
                    }
                bundle_path = queue.bundle(job)
                meta = bundle_meta.get(document_id)
                if not bundle_path.is_file():
                    bundle_meta.pop(document_id, None)
                    folder = queue.root / job.folder
                    size = await asyncio.to_thread(tree_size, folder)
                    wire_limit = settings.bundle_bytes + settings.bundle_bytes // 50 + 16 * 1024**2
                    try:
                        async with storage.reserve(size + size // 50 + 16 * 1024**2):
                            with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                                staged = Path(directory) / "result.zip"
                                await asyncio.to_thread(make_bundle, folder, f"{job.stem}.md", staged)
                                total_bytes, sha256_hex = await asyncio.to_thread(file_sha256, staged)
                                if total_bytes > wire_limit:
                                    return {
                                        "status": "error",
                                        "code": 500,
                                        "error": "Conversion archive exceeds the configured bundle limit.",
                                    }
                                staged.replace(bundle_path)
                                meta = (total_bytes, sha256_hex)
                                bundle_meta[document_id] = meta
                    except HTTPException as exc:
                        return {"status": "error", "code": exc.status_code, "error": str(exc.detail)}
                elif meta is None:
                    meta = await asyncio.to_thread(file_sha256, bundle_path)
                    bundle_meta[document_id] = meta

                total_bytes, sha256_hex = meta
                if offset > total_bytes:
                    return {"status": "error", "code": 416, "error": "Offset exceeds bundle size."}
                with suppress(OSError):
                    os.utime(bundle_path, None)
                raw = await asyncio.to_thread(read_slice, bundle_path, offset, max_bytes)
                next_pos = offset + len(raw)
                eof = next_pos >= total_bytes
                return {
                    "status": "ok",
                    "document_id": job.id,
                    "folder": job.folder,
                    "filename": f"{job.stem}.md",
                    "offset": offset,
                    "next_offset": None if eof else next_pos,
                    "total_bytes": total_bytes,
                    "sha256": sha256_hex,
                    "eof": eof,
                    "data_base64": base64.b64encode(raw).decode("ascii"),
                }
        except FileNotFoundError:
            bundle_meta.pop(document_id, None)
            return {"status": "error", "code": 404, "error": "Document ID is unknown or expired."}
        finally:
            remaining = active_bundles.get(document_id, 0) - 1
            if remaining > 0:
                active_bundles[document_id] = remaining
            else:
                active_bundles.pop(document_id, None)

    async def claim(request: Request):
        advertise(request)
        deadline = asyncio.get_running_loop().time() + 25
        while True:
            job = queue.claim()
            if job:
                return JSONResponse({"id": job.id, "lease": job.lease, "mode": job.mode,
                                     "max_pages": settings.max_pages, "max_bytes": settings.max_mib * 1024**2,
                                     "lease_seconds": settings.lease_seconds,
                                     "heartbeat_seconds": settings.heartbeat_seconds,
                                     "timeout_seconds": settings.timeout_hours * 3600})
            available.clear()
            try:
                async with asyncio.timeout_at(deadline):
                    await available.wait()
            except TimeoutError:
                return Response(status_code=204)

    def get_job(request: Request):
        job = queue.jobs.get(request.path_params["document_id"])
        if job is None:
            raise HTTPException(404, "Document ID is unknown or expired.")
        return job

    async def runner(request: Request):
        job = get_job(request)
        lease = request.headers.get("x-job-lease", "")
        action = request.path_params["action"]
        if action == "result" and job.status == "ready" and secrets.compare_digest(lease, job.lease):
            return Response(status_code=204)
        if not queue.owns(job, lease):
            raise HTTPException(409, "Expired assignment.")
        if action == "pdf" and request.method == "GET":
            return FileResponse(queue.pdf(job), media_type="application/pdf")
        if action == "heartbeat" and request.method == "POST":
            advertise(request)
            queue.save(job)
        elif action == "fail" and request.method == "POST":
            code = request.headers.get("x-job-error", "conversion")
            queue.fail(job, FAILURES.get(code, FAILURES["conversion"]),
                       code not in {"invalid", "unsupported", "output", "storage"})
            available.set()
        elif action == "result" and request.method == "PUT":
            wire_limit = settings.bundle_bytes + settings.bundle_bytes // 50 + 16 * 1024**2
            size = transfer_size(request, wire_limit)
            async with storage.reserve(size + 4096):
                with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                    archive = Path(directory) / "result.zip"
                    output = Path(directory) / "output"
                    output.mkdir()
                    await receive(request, archive, size)
                    try:
                        expanded = await asyncio.to_thread(expanded_size, archive, settings.bundle_bytes)
                        async with storage.reserve(expanded):
                            await asyncio.to_thread(extract_result, archive, output, job, settings.bundle_bytes)
                            if not queue.owns(job, lease):
                                raise HTTPException(409, "Expired assignment.")
                            target = queue.root / job.folder
                            if target.exists():
                                raise HTTPException(409, "Output directory is occupied.")
                            output.rename(target)
                            queue.ready(job)
                    except (BadZipFile, ValueError, RuntimeError, EOFError) as exc:
                        raise HTTPException(422, "Malformed conversion bundle.") from exc
        else:
            raise HTTPException(405, "Unknown runner operation.")
        return Response(status_code=204)

    async def health(_request: Request):
        return PlainTextResponse("ok")

    async def authenticate(request: Request, call_next):
        if "origin" in request.headers:
            return PlainTextResponse("Browser origins are not supported.", status_code=403)
        path = request.scope["path"]
        expected = worker_token if path.startswith("/runner/") else token
        header = request.headers.get("authorization", "").encode()
        if path != "/health" and not secrets.compare_digest(header, f"Bearer {expected}".encode()):
            return PlainTextResponse("Unauthorized", status_code=401, headers={"WWW-Authenticate": "Bearer"})
        response = await call_next(request)
        response.headers["Cache-Control"] = "no-store"
        return response

    async def error(_request, exc):
        return JSONResponse({"error": exc.detail}, status_code=exc.status_code)

    return Starlette(
        routes=[
            Route("/health", health),
            Route("/runner/claim", claim, methods=["POST"]),
            Route("/runner/{document_id}/{action}", runner, methods=["GET", "POST", "PUT"]),
            Mount("/", app=mcp.streamable_http_app()),
        ],
        middleware=[Middleware(BaseHTTPMiddleware, dispatch=authenticate)],
        exception_handlers={HTTPException: error},
        lifespan=lifespan,
    )


def app():
    return create_app(os.environ["MARKER_MCP_TOKEN"], os.environ["MARKER_WORKER_TOKEN"])
