"""Axis MCP, document storage and authenticated long polling for the Atlas runner."""

import asyncio
from contextlib import asynccontextmanager, suppress
import logging
import os
from pathlib import Path
import secrets
from tempfile import NamedTemporaryFile, TemporaryDirectory
from typing import Annotated, Any
from urllib.parse import unquote
from zipfile import BadZipFile

from mcp.server.fastmcp import FastMCP
from mcp.server.transport_security import TransportSecuritySettings
from pydantic import Field
from starlette.applications import Starlette
from starlette.background import BackgroundTask
from starlette.exceptions import HTTPException
from starlette.middleware import Middleware
from starlette.middleware.base import BaseHTTPMiddleware
from starlette.requests import ClientDisconnect, Request
from starlette.responses import FileResponse, JSONResponse, PlainTextResponse, Response
from starlette.routing import Mount, Route

from jobs import MAX_ACTIVE, MAX_BUNDLE, Mode, Queue, Settings, extract_result, make_bundle

logger = logging.getLogger(__name__)
FAILURES = {
    "unsupported": "Installed Marker lacks full-page VLM mode. Select balanced or fast explicitly.",
    "invalid": "Cannot open this PDF. Check its contents, encryption and page count.",
    "surya": "Surya could not load its vision model.",
    "conversion": "Marker could not convert this PDF.",
    "transfer": "The runner could not transfer the document.",
    "output": "Marker produced an invalid or oversized result.",
}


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
    available = asyncio.Event()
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
        if uploading + active >= MAX_ACTIVE:
            raise HTTPException(429, "Conversion queue is full.")
        uploading += 1
        try:
            with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                path = Path(directory) / "input.pdf"
                await receive(request, path, settings.max_mib * 1024**2)
                with path.open("rb") as source:
                    if b"%PDF-" not in source.read(1024):
                        raise HTTPException(422, "Upload is missing a PDF header.")
                job = queue.add(unquote(request.headers.get("x-pdf-name", "document.pdf")), path)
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
        """Queue or poll conversion. Select quality (full VLM), balanced, fast or auto on the first call.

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

    async def claim(_request: Request):
        deadline = asyncio.get_running_loop().time() + 25
        while True:
            job = queue.claim()
            if job:
                return JSONResponse({"id": job.id, "lease": job.lease, "mode": job.mode,
                                     "max_pages": settings.max_pages, "max_bytes": settings.max_mib * 1024**2})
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
            queue.save(job)
        elif action == "fail" and request.method == "POST":
            code = request.headers.get("x-job-error", "conversion")
            queue.fail(job, FAILURES.get(code, FAILURES["conversion"]),
                       code not in {"invalid", "unsupported", "output"})
            available.set()
        elif action == "result" and request.method == "PUT":
            with TemporaryDirectory(dir=queue.state, prefix=".tmp-") as directory:
                archive = Path(directory) / "result.zip"
                output = Path(directory) / "output"
                output.mkdir()
                await receive(request, archive, MAX_BUNDLE)
                try:
                    await asyncio.to_thread(extract_result, archive, output, job)
                except (BadZipFile, ValueError, RuntimeError, EOFError) as exc:
                    raise HTTPException(422, "Malformed conversion bundle.") from exc
                if not queue.owns(job, lease):
                    raise HTTPException(409, "Expired assignment.")
                target = queue.root / job.folder
                if target.exists():
                    raise HTTPException(409, "Output directory is occupied.")
                output.rename(target)
                queue.ready(job)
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
        with NamedTemporaryFile(dir=queue.state, prefix=".tmp-", delete=False) as temp:
            archive = Path(temp.name)
        try:
            await asyncio.to_thread(make_bundle, folder, f"{job.stem}.md", archive)
            return FileResponse(archive, media_type="application/zip", filename=f"{job.folder}.zip",
                                background=BackgroundTask(archive.unlink, missing_ok=True))
        except BaseException:
            archive.unlink(missing_ok=True)
            raise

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
