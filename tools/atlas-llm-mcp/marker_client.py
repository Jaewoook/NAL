"""Upload a local PDF and call the Marker MCP endpoint on Axis."""

from __future__ import annotations

import asyncio
import os
from dataclasses import dataclass, field
from pathlib import Path
from typing import Annotated, Any
from urllib.parse import urlsplit

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client
from mcp.server.fastmcp import FastMCP
from pydantic import Field

MAX_PDF_BYTES = 20 * 1024 * 1024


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
    ) -> dict[str, Any]:
        if (pdf_path is None) == (not document_id):
            raise ValueError("Provide either a PDF path for a new conversion or an existing document_id.")
        if offset < 0 or not 1 <= max_chars <= 12000:
            raise ValueError("Use offset >= 0 and max_chars between 1 and 12000.")

        async with httpx.AsyncClient(
            headers={"Authorization": f"Bearer {self.token}"}, timeout=30, trust_env=False
        ) as client:
            if pdf_path is not None:
                pdf = await asyncio.to_thread(_read_pdf, pdf_path)
                response = await client.post(
                    self.url.removesuffix("/mcp") + "/documents",
                    content=pdf,
                    headers={"Content-Type": "application/pdf"},
                )
                if response.status_code in {413, 415, 422, 429}:
                    raise ValueError(response.json()["error"])
                response.raise_for_status()
                document_id = response.json()["document_id"]

            try:
                async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                    async with ClientSession(read, write) as session:
                        await session.initialize()
                        arguments = {"document_id": document_id, "offset": offset, "max_chars": max_chars}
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
            except Exception as exc:
                raise ValueError(f"Marker MCP request failed. Retry with document_id {document_id}.") from exc


def _read_pdf(path: Path) -> bytes:
    if path.suffix.lower() != ".pdf" or not path.is_file():
        raise ValueError("Select an existing .pdf file.")
    with path.open("rb") as source:
        pdf = source.read(MAX_PDF_BYTES + 1)
    if len(pdf) > MAX_PDF_BYTES:
        raise ValueError("PDF exceeds 20 MiB.")
    return pdf


mcp = FastMCP("marker-client")


@mcp.tool()
async def convert_pdf(
    pdf_path: str = "",
    document_id: str = "",
    offset: Annotated[int, Field(ge=0)] = 0,
    max_chars: Annotated[int, Field(ge=1, le=12000)] = 6000,
) -> dict[str, Any]:
    """Convert a user-selected local PDF to Markdown using Marker on Axis.

    Give the absolute PDF path on the first call. If queued or running, call
    again with its document_id. For more Markdown, pass next_offset as offset.
    """
    client = MarkerClient.from_environment()
    if client is None:
        raise ValueError("Set MARKER_MCP_TOKEN or install the Marker token in ~/.config/marker-mcp/token.")
    path = Path(pdf_path).expanduser().resolve() if pdf_path else None
    return await client.convert_pdf(pdf_path=path, document_id=document_id, offset=offset, max_chars=max_chars)


def main():
    mcp.run(transport="stdio")
