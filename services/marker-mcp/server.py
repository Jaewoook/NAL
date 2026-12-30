"""Axis MCP, document storage and authenticated long polling for the Atlas runner."""

import asyncio
from contextlib import asynccontextmanager, suppress
import logging
import os
from pathlib import Path
import re
import secrets
import shutil
from tempfile import TemporaryDirectory
from time import monotonic
from typing import Annotated, Any, get_args
from urllib.parse import unquote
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


class Storage:
    """Serialize capacity checks and account for simultaneous uploads, extraction and downloads."""

    def __init__(self, queue: Queue):
        self.queue = queue
        self.reserved = 0
        self.lock = asyncio.Lock()

    @asynccontextmanager
    async def reserve(self, size: int):
        q = self.queue
        async with self.lock:
            # A previous transfer can publish and release its reservation
            # during the scan. Count it even if the scan misses the rename.
            needed = self.reserved + size
            used = await asyncio.to_thread(tree_size, q.root, q.state)
            free = shutil.disk_usage(q.root).free
            if (used + needed > q.settings.quota_gib * 1024**3
                    or free - needed < q.settings.min_free_gib * 1024**3):
                raise HTTPException(507, "Axis storage limit reached. Try again after space is available.")
            self.reserved += size
        try:
            yield
        finally:
            self.reserved -= size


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
    modes = ()
    seen = None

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

    async def capabilities(_request: Request):
        if seen is None or monotonic() - seen > max(90, settings.lease_seconds):
            raise HTTPException(503, "Waiting for Atlas to report supported Marker modes. Try again shortly.")
        return JSONResponse({"version": version, "modes": modes, "default_mode": settings.mode,
                             "max_bytes": settings.max_mib * 1024**2, "max_pages": settings.max_pages})

    uploading = 0
    mcp = FastMCP(
        "marker",
        instructions="POST the PDF to /documents with a URL-encoded X-PDF-Name, then call convert_pdf.",
        stateless_http=True,
        json_response=True,
        transport_security=TransportSecuritySettings(enable_dns_rebinding_protection=False),
    )

    async def cleanup():
        while True:
            await asyncio.sleep(settings.cleanup_seconds)
            try:
                queue.expire()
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

    async def upload(request: Request):
        nonlocal uploading
        if request.headers.get("content-type", "").split(";")[0].strip().lower() != "application/pdf":
            raise HTTPException(415, "Use application/pdf.")
        active = sum(job.status in {"uploaded", "queued", "running"} for job in queue.jobs.values())
        if uploading + active >= settings.max_active:
            raise HTTPException(429, "Conversion queue is full.")
        mode = request.headers.get("x-marker-mode")
        if mode is not None and (mode not in get_args(Mode) or modes and mode not in modes):
            raise HTTPException(422, "Selected mode unavailable. Check supported Marker modes.")
        size = transfer_size(request, settings.max_mib * 1024**2)
        uploading += 1
        try:
            async with storage.reserve(size + 4096):
                with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                    path = Path(directory) / "input.pdf"
                    await receive(request, path, size)
                    with path.open("rb") as source:
                        if b"%PDF-" not in source.read(1024):
                            raise HTTPException(422, "Upload is missing a PDF header.")
                    job = queue.add(unquote(request.headers.get("x-pdf-name", "document.pdf")), path, mode)
                    return JSONResponse({"document_id": job.id, "folder": job.folder}, status_code=201)
        finally:
            uploading -= 1

    @mcp.tool()
    async def convert_pdf(
        document_id: str,
        offset: Annotated[int, Field(ge=0)] = 0,
        max_chars: Annotated[int, Field(ge=1, le=12000)] = 6000,
        mode: Mode | None = None,
    ) -> dict[str, Any]:
        """Queue or poll conversion. Select a native Marker mode (vllm for quality) on the first call.

        Poll with the same document_id. Read more text with next_offset or get the complete
        Markdown and images from /documents/{document_id}/bundle when ready.
        """
        job = queue.jobs.get(document_id)
        if job is None:
            return {"status": "failed", "error": "Document ID is unknown or expired."}
        if job.status == "uploaded":
            queue.enqueue(job, mode)
            available.set()
        result = {"document_id": job.id, "status": job.status, "folder": job.folder,
                  "filename": f"{job.stem}.md", "mode": job.mode}
        if job.status == "failed":
            result["error"] = job.error
        if job.status == "ready":
            path = queue.root / job.folder / result["filename"]
            result.update(await asyncio.to_thread(read_chunk, path, offset, max_chars))
        return result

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
            size = transfer_size(request, settings.bundle_bytes)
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

    async def download(request: Request):
        job = get_job(request)
        if job.status != "ready":
            raise HTTPException(409, job.error or "Document is still processing.")
        folder = queue.root / job.folder
        if request.path_params["kind"] == "markdown":
            return FileResponse(folder / f"{job.stem}.md", media_type="text/markdown")
        if request.path_params["kind"] != "bundle":
            raise HTTPException(404, "Unknown format.")
        # Hold the reservation until the stream ends, including disconnects.
        class BundleResponse(Response):
            async def __call__(self, scope, receive, send):
                size = await asyncio.to_thread(tree_size, folder)
                async with storage.reserve(size + size // 50 + 16 * 1024**2):
                    with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                        archive = Path(directory) / "result.zip"
                        await asyncio.to_thread(make_bundle, folder, f"{job.stem}.md", archive)
                        response = FileResponse(archive, media_type="application/zip", filename=f"{job.folder}.zip")
                        await response(scope, receive, send)

        return BundleResponse()

    async def delete(request: Request):
        job = queue.jobs.get(request.path_params["document_id"])
        if job:
            if job.status in {"queued", "running"}:
                raise HTTPException(409, "Document is in use.")
            queue.remove(job)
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
            Route("/documents/capabilities", capabilities),
            Route("/documents", upload, methods=["POST"]),
            Route("/documents/{document_id}", delete, methods=["DELETE"]),
            Route("/documents/{document_id}/{kind}", download),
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
