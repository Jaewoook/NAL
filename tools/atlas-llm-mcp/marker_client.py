"""Upload a local PDF and call the Marker MCP endpoint on Axis."""

from __future__ import annotations

import asyncio
import os
from dataclasses import dataclass, field
from pathlib import Path
from typing import Annotated, Any, Literal, get_args
from urllib.parse import quote, urlsplit

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client
from mcp.server.fastmcp import FastMCP
from pydantic import Field

from marker_bundle import bundle_limit

Mode = Literal["vllm", "balanced", "fast", "no_ocr", "auto", "indra", "surya", "accurate"]


def check_response(response: httpx.Response):
    if response.is_success:
        return
    detail = {
        413: "PDF exceeds the upload limit.",
        429: "Conversion queue is full. Try again later.",
        503: "Marker runner unavailable. Try again shortly.",
        507: "Axis storage capacity exceeded.",
    }.get(response.status_code, response.reason_phrase)
    try:
        payload = response.json()
    except ValueError:
        payload = None
    if isinstance(payload, dict) and isinstance(payload.get("error"), str):
        detail = payload["error"]
    raise ValueError(f"Marker HTTP {response.status_code}: {detail}")


@dataclass(frozen=True)
class MarkerClient:
    url: str
    token: str = field(repr=False)

    @classmethod
    def from_environment(cls) -> MarkerClient | None:
        token = os.environ.get("MARKER_MCP_TOKEN", "").strip()
        if not token:
            path = Path.home() / ".config" / "marker-mcp" / "token"
            try:
                token = path.read_text(encoding="utf-8").strip()
            except FileNotFoundError:
                return None
        if not token:
            return None
        url = os.environ.get("MARKER_MCP_URL", "http://127.0.0.1:8766/mcp").rstrip("/")
        address = urlsplit(url)
        secure = address.scheme == "https" or (
            address.scheme == "http" and address.hostname in {"localhost", "127.0.0.1", "::1"}
        )
        if not secure or not address.hostname or not address.path.endswith("/mcp") or any(
            (address.username, address.password, address.query, address.fragment)
        ):
            raise ValueError("MARKER_MCP_URL must be an HTTPS or loopback HTTP endpoint ending in /mcp.")
        return cls(url, token)

    async def convert_pdf(
        self,
        *,
        pdf_path: Path | None = None,
        document_id: str = "",
        offset: int = 0,
        max_chars: int = 6000,
        mode: Mode | None = None,
    ) -> dict[str, Any]:
        if (pdf_path is None) == (not document_id):
            raise ValueError("Provide either a PDF path for a new conversion or an existing document_id.")
        if offset < 0 or not 1 <= max_chars <= 12000:
            raise ValueError("Use offset >= 0 and max_chars between 1 and 12000.")

        async with httpx.AsyncClient(
            headers={"Authorization": f"Bearer {self.token}"}, timeout=30, trust_env=False
        ) as client:
            if pdf_path is not None:
                if pdf_path.suffix.lower() != ".pdf" or not pdf_path.is_file():
                    raise ValueError("Select an existing .pdf file.")
                documents = self.url.removesuffix("/mcp") + "/documents"
                size = pdf_path.stat().st_size
                headers = {"Content-Type": "application/pdf", "X-PDF-Name": quote(pdf_path.name),
                           "Content-Length": str(size)}
                info = await client.get(documents + "/capabilities")
                if info.status_code not in {404, 405}:  # Older Markdown-only endpoints
                    check_response(info)
                    caps = info.json()
                    mode = mode or caps["default_mode"]
                    if mode not in get_args(Mode) or mode not in caps["modes"]:
                        choices = ", ".join(caps["modes"])
                        raise ValueError(f"Marker {caps['version']} cannot run {mode}. "
                                         f"Available modes: {choices}. No PDF uploaded.")
                    if size > caps["max_bytes"]:
                        raise ValueError(f"PDF exceeds {caps['max_bytes'] // 1024**2} MiB. No PDF uploaded.")
                    headers["X-Marker-Mode"] = mode
                response = await client.post(documents, content=_pdf_chunks(pdf_path), headers=headers, timeout=300)
                check_response(response)
                submission = response.json()
                document_id = submission["document_id"]
            else:
                submission = {"document_id": document_id}

            try:
                async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                    async with ClientSession(read, write) as session:
                        await session.initialize()
                        arguments = {"document_id": document_id, "offset": offset, "max_chars": max_chars}
                        if mode is not None:
                            arguments["mode"] = mode
                        deadline = asyncio.get_running_loop().time() + 10
                        while True:
                            result = await session.call_tool("convert_pdf", arguments)
                            if result.isError or result.structuredContent is None:
                                raise ValueError("Marker returned an invalid conversion response.")
                            data = result.structuredContent
                            if data["status"] not in {"queued", "running"}:
                                return data
                            if asyncio.get_running_loop().time() >= deadline:
                                return data
                            await asyncio.sleep(1)
            except Exception:
                # The upload succeeded. Return a resumable receipt even if the first
                # MCP request failed before Axis could enqueue the document.
                receipt = {**submission, "status": "interrupted",
                           "error": "Marker MCP request interrupted. Resume using this document_id."}
                if mode:
                    receipt["mode"] = mode
                return receipt

    async def download_bundle(self, document_id: str, archive: Path) -> None:
        url = self.url.removesuffix("/mcp") + f"/documents/{document_id}/bundle"
        async with httpx.AsyncClient(trust_env=False, timeout=300) as client:
            async with client.stream("GET", url, headers={"Authorization": f"Bearer {self.token}"}) as response:
                response.raise_for_status()
                limit = bundle_limit()
                # Reserve ZIP headers for up to 20,000 entries and DEFLATE overhead.
                wire_limit = limit + limit // 50 + 16 * 1024**2
                with archive.open("xb") as output:
                    async for chunk in response.aiter_bytes(256 * 1024):
                        if output.tell() + len(chunk) > wire_limit:
                            raise ValueError("Conversion archive exceeds the download limit.")
                        output.write(chunk)

    async def download_markdown(self, document_id: str) -> str:
        url = self.url.removesuffix("/mcp") + f"/documents/{document_id}/markdown"
        async with httpx.AsyncClient(trust_env=False, timeout=30) as client:
            response = await client.get(url, headers={"Authorization": f"Bearer {self.token}"})
            response.raise_for_status()
            return response.text

    async def delete_document(self, document_id: str) -> None:
        url = self.url.removesuffix("/mcp") + f"/documents/{document_id}"
        async with httpx.AsyncClient(trust_env=False, timeout=5) as client:
            response = await client.delete(url, headers={"Authorization": f"Bearer {self.token}"})
            response.raise_for_status()


async def _pdf_chunks(path: Path):
    with path.open("rb") as source:
        while chunk := await asyncio.to_thread(source.read, 256 * 1024):
            yield chunk


mcp = FastMCP("marker-client")


@mcp.tool()
async def convert_pdf(
    pdf_path: str = "",
    document_id: str = "",
    offset: Annotated[int, Field(ge=0)] = 0,
    max_chars: Annotated[int, Field(ge=1, le=12000)] = 6000,
    mode: Mode | None = None,
) -> dict[str, Any]:
    """Convert a user-selected local PDF to Markdown through Marker MCP on Axis.

    Give the absolute PDF path on the first call. If queued, running or interrupted, call
    again with its document_id. For more Markdown, pass next_offset as offset.
    """
    client = MarkerClient.from_environment()
    if client is None:
        raise ValueError("Set MARKER_MCP_TOKEN or install the Marker token in ~/.config/marker-mcp/token.")
    path = Path(pdf_path).expanduser().resolve() if pdf_path else None
    return await client.convert_pdf(pdf_path=path, document_id=document_id, offset=offset, max_chars=max_chars, mode=mode)


def main():
    mcp.run(transport="stdio")
