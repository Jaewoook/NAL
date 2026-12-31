"""Upload a local PDF and call the Marker MCP endpoint via NAL AI Gateway (LiteLLM) or Axis."""

from __future__ import annotations

import asyncio
import base64
import binascii
from dataclasses import dataclass, field
import hashlib
import json
import os
from pathlib import Path
import secrets
from typing import Annotated, Any, Literal, get_args
from urllib.parse import urlsplit, urlunsplit

import httpx
from mcp import ClientSession, McpError
from mcp.client.streamable_http import streamable_http_client
from mcp.server.fastmcp import FastMCP
from pydantic import Field

from marker_bundle import bundle_limit

Mode = Literal["vllm", "balanced", "fast", "no_ocr", "auto", "indra", "surya", "accurate"]
DEFAULT_CHUNK_BYTES = 1536 * 1024
MAX_CHUNK_BYTES = 2 * 1024 * 1024
CHUNK_RETRIES = 3
DEFAULT_GATEWAY_URL = "https://aigateway.jaewook.dev/v1"


def derive_marker_mcp_url(gateway_url: str) -> str:
    """Map an AI Gateway OpenAI base URL (e.g. https://aigateway.jaewook.dev/v1) to /marker/mcp."""
    cleaned = gateway_url.strip().rstrip("/")
    parsed = urlsplit(cleaned)
    path = parsed.path.rstrip("/")
    if path.endswith("/mcp"):
        target_path = path
    elif path == "/v1":
        target_path = "/marker/mcp"
    elif path.endswith("/v1"):
        target_path = path.removesuffix("/v1") + "/marker/mcp"
    else:
        target_path = f"{path}/marker/mcp"
    return urlunsplit((parsed.scheme, parsed.netloc, target_path, "", ""))


def _validate_mcp_url(url: str) -> str:
    normalized = url.strip().rstrip("/")
    address = urlsplit(normalized)
    secure = address.scheme == "https" or (
        address.scheme == "http" and address.hostname in {"localhost", "127.0.0.1", "::1"}
    )
    if not secure or not address.hostname or not address.path.endswith("/mcp") or any(
        (address.username, address.password, address.query, address.fragment)
    ):
        raise ValueError("MARKER_MCP_URL must be an HTTPS or loopback HTTP endpoint ending in /mcp.")
    return normalized


def _format_http_error(response: httpx.Response) -> ValueError:
    detail = {
        401: "Unauthorized. Check ATLAS_API_KEY or MARKER_MCP_TOKEN.",
        403: "Access denied. Ensure your AI Gateway key has 'marker' MCP access.",
        413: "PDF or chunk exceeds the upload limit.",
        429: "Conversion queue or rate limit exceeded. Try again later.",
        503: "Marker service or runner unavailable. Try again shortly.",
        507: "Axis storage capacity exceeded.",
    }.get(response.status_code, response.reason_phrase or "Request failed.")
    try:
        payload = response.json()
    except (ValueError, httpx.HTTPError, httpx.StreamError):
        payload = None
    if isinstance(payload, dict):
        message = payload.get("error") or payload.get("detail")
        if isinstance(message, str) and message.strip():
            detail = message.strip()
        elif isinstance(message, dict) and isinstance(message.get("message"), str):
            detail = message["message"].strip()
    return ValueError(f"Marker HTTP {response.status_code}: {detail}")


def _unwrap_exception(exc: BaseException) -> ValueError | None:
    if isinstance(exc, ValueError):
        return exc
    if isinstance(exc, McpError):
        return ValueError(f"Marker MCP error: {exc}")
    if isinstance(exc, httpx.HTTPStatusError) and exc.response is not None:
        return _format_http_error(exc.response)
    if isinstance(exc, BaseExceptionGroup):
        for sub in exc.exceptions:
            found = _unwrap_exception(sub)
            if found is not None:
                return found
    cause = exc.__cause__ or exc.__context__
    if cause is not None and cause is not exc:
        return _unwrap_exception(cause)
    return None


def _leaf_exception(exc: BaseException) -> BaseException:
    while isinstance(exc, BaseExceptionGroup) and exc.exceptions:
        exc = exc.exceptions[0]
    return exc


def _contains_value_error(exc: BaseException) -> bool:
    if isinstance(exc, ValueError):
        return True
    if isinstance(exc, BaseExceptionGroup):
        return any(_contains_value_error(sub) for sub in exc.exceptions)
    cause = exc.__cause__ or exc.__context__
    if cause is not None and cause is not exc:
        return _contains_value_error(cause)
    return False


def _contains_mcp_error(exc: BaseException) -> bool:
    if isinstance(exc, McpError):
        return True
    if isinstance(exc, BaseExceptionGroup):
        return any(_contains_mcp_error(sub) for sub in exc.exceptions)
    cause = exc.__cause__ or exc.__context__
    if cause is not None and cause is not exc:
        return _contains_mcp_error(cause)
    return False


def _is_non_retryable_http(exc: BaseException) -> bool:
    if isinstance(exc, httpx.HTTPStatusError) and exc.response is not None:
        return exc.response.status_code in {400, 401, 403, 404, 405, 413, 422}
    if isinstance(exc, BaseExceptionGroup):
        return any(_is_non_retryable_http(sub) for sub in exc.exceptions)
    cause = exc.__cause__ or exc.__context__
    if cause is not None and cause is not exc:
        return _is_non_retryable_http(cause)
    return False


def _is_auth_error(exc: BaseException) -> bool:
    if isinstance(exc, httpx.HTTPStatusError) and exc.response is not None:
        return exc.response.status_code in {401, 403}
    if isinstance(exc, (ValueError, McpError)):
        msg = str(exc).lower()
        if any(
            phrase in msg
            for phrase in (
                "unavailable for this api key",
                "not allowed to access",
                "access denied",
                "forbidden",
                "unauthorized",
            )
        ):
            return True
    if isinstance(exc, BaseExceptionGroup):
        return any(_is_auth_error(sub) for sub in exc.exceptions)
    cause = exc.__cause__ or exc.__context__
    if cause is not None and cause is not exc:
        return _is_auth_error(cause)
    return False


def _resolve_tool_name(available: list[str], canonical: str) -> str:
    if canonical in available:
        return canonical
    preferred = f"marker-{canonical}"
    if preferred in available:
        return preferred
    for sep in ("-", "__"):
        suffix = f"{sep}{canonical}"
        matches = [name for name in available if name.endswith(suffix)]
        if len(matches) == 1:
            return matches[0]
    raise ValueError(
        f"Marker MCP tool '{canonical}' is unavailable for this API key. "
        "Ensure the 'marker' MCP server is registered on AI Gateway and your key has 'marker' MCP access."
    )


def _extract_payload(result: Any) -> dict[str, Any]:
    if getattr(result, "isError", False):
        texts = [
            getattr(item, "text", "").strip()
            for item in (getattr(result, "content", None) or [])
            if isinstance(getattr(item, "text", None), str) and getattr(item, "text", "").strip()
        ]
        detail = " ".join(texts) or "Marker MCP tool call failed."
        raise ValueError(f"Marker MCP error: {detail}")
    structured = getattr(result, "structuredContent", None)
    if isinstance(structured, dict):
        return structured
    for item in getattr(result, "content", None) or []:
        text = getattr(item, "text", None)
        if isinstance(text, str):
            try:
                parsed = json.loads(text)
            except ValueError:
                continue
            if isinstance(parsed, dict):
                return parsed
    raise ValueError("Marker returned an invalid conversion response.")


def _check_tool_status(payload: dict[str, Any]) -> None:
    status = payload.get("status")
    if status in {"error", "unavailable"}:
        code = payload.get("code")
        detail = str(payload.get("error") or "Marker operation failed.")
        if isinstance(code, int):
            raise ValueError(f"Marker HTTP {code}: {detail}")
        raise ValueError(f"Marker error: {detail}")


def _read_slice(path: Path, offset: int, count: int) -> bytes:
    with path.open("rb") as source:
        source.seek(offset)
        return source.read(count)


def _check_local_pdf(path: Path) -> int:
    if path.suffix.lower() != ".pdf" or not path.is_file():
        raise ValueError("Select an existing .pdf file.")
    size = path.stat().st_size
    if size < 1:
        raise ValueError("PDF file is empty. No PDF uploaded.")
    with path.open("rb") as source:
        if b"%PDF-" not in source.read(1024):
            raise ValueError("File is missing a PDF header. No PDF uploaded.")
    return size


@dataclass(frozen=True)
class MarkerClient:
    url: str
    token: str = field(repr=False)

    @classmethod
    def from_environment(cls, *, strict: bool = True) -> MarkerClient | None:
        if os.environ.get("MARKER_MCP_DISABLED", "").strip().lower() in {"1", "true", "yes"}:
            return None

        marker_token = os.environ.get("MARKER_MCP_TOKEN", "").strip()
        marker_url = os.environ.get("MARKER_MCP_URL", "").strip()
        explicit_gateway_url = (
            os.environ.get("ATLAS_GATEWAY_URL")
            or os.environ.get("AIGATEWAY_BASE_URL")
            or ""
        ).strip()
        atlas_key = (
            os.environ.get("ATLAS_API_KEY")
            or os.environ.get("NAL_AIGATEWAY_KEY")
            or ""
        ).strip()
        openai_key = os.environ.get("OPENAI_API_KEY", "").strip()
        # Only fall back to OPENAI_API_KEY when an explicit gateway/Marker endpoint is configured,
        # so an unrelated OpenAI key is never sent to the default NAL AI Gateway host.
        gateway_key = atlas_key or (openai_key if (explicit_gateway_url or marker_url) else "")

        derived_url = False
        if marker_token:
            token = marker_token
            url = marker_url or "http://127.0.0.1:8766/mcp"
        elif gateway_key:
            token = gateway_key
            if marker_url:
                url = marker_url
            else:
                url = derive_marker_mcp_url(explicit_gateway_url or DEFAULT_GATEWAY_URL)
                derived_url = True
        else:
            path = Path.home() / ".config" / "marker-mcp" / "token"
            try:
                file_token = path.read_text(encoding="utf-8").strip()
            except FileNotFoundError:
                file_token = ""
            if not file_token:
                return None
            token = file_token
            url = marker_url or "http://127.0.0.1:8766/mcp"

        try:
            validated = _validate_mcp_url(url)
        except ValueError:
            if not strict and derived_url:
                return None
            raise
        return cls(validated, token)

    def _http_client(self, *, timeout: float = 120.0) -> httpx.AsyncClient:
        return httpx.AsyncClient(
            headers={"Authorization": f"Bearer {self.token}"},
            timeout=httpx.Timeout(timeout, connect=30.0),
            trust_env=False,
        )

    async def _discover_tools(self, session: ClientSession, required: tuple[str, ...]) -> dict[str, str]:
        available: list[str] = []
        cursor: str | None = None
        seen_cursors: set[str] = set()
        for _ in range(50):
            listed = await (session.list_tools(cursor=cursor) if cursor is not None else session.list_tools())
            available.extend(tool.name for tool in listed.tools)
            next_cursor = getattr(listed, "nextCursor", None)
            if not next_cursor or next_cursor in seen_cursors:
                break
            seen_cursors.add(next_cursor)
            cursor = next_cursor
        return {name: _resolve_tool_name(available, name) for name in required}

    async def _call_tool(
        self,
        session: ClientSession,
        tool_map: dict[str, str],
        canonical: str,
        arguments: dict[str, Any],
    ) -> dict[str, Any]:
        result = await session.call_tool(tool_map[canonical], arguments)
        return _extract_payload(result)

    async def _abort_upload_best_effort(self, document_id: str) -> None:
        try:
            async with self._http_client(timeout=15.0) as client:
                async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                    async with ClientSession(read, write) as session:
                        await session.initialize()
                        tool_map = await self._discover_tools(session, ("abort_pdf_upload",))
                        await self._call_tool(session, tool_map, "abort_pdf_upload", {"document_id": document_id})
        except BaseException as exc:
            if isinstance(exc, (KeyboardInterrupt, SystemExit, asyncio.CancelledError)):
                raise
            return

    async def _upload_pdf(self, pdf_path: Path, mode: Mode | None) -> tuple[dict[str, Any], Mode]:
        size = _check_local_pdf(pdf_path)
        document_id = ""
        folder = ""
        effective_mode: Mode | None = None
        chunk_bytes = DEFAULT_CHUNK_BYTES
        digest = hashlib.sha256()
        offset = 0
        consecutive_failures = 0

        while offset < size or not document_id:
            required = (
                ("upload_pdf_chunk",)
                if document_id
                else ("get_capabilities", "begin_pdf_upload", "upload_pdf_chunk")
            )
            try:
                async with self._http_client() as client:
                    async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                        async with ClientSession(read, write) as session:
                            await session.initialize()
                            tool_map = await self._discover_tools(session, required)

                            if not document_id:
                                caps = await self._call_tool(session, tool_map, "get_capabilities", {})
                                _check_tool_status(caps)
                                chosen_mode = mode or caps["default_mode"]
                                if chosen_mode not in get_args(Mode) or chosen_mode not in caps["modes"]:
                                    choices = ", ".join(caps["modes"])
                                    raise ValueError(
                                        f"Marker {caps['version']} cannot run {chosen_mode}. "
                                        f"Available modes: {choices}. No PDF uploaded."
                                    )
                                if size > caps["max_bytes"]:
                                    raise ValueError(
                                        f"PDF exceeds {caps['max_bytes'] // 1024**2} MiB. No PDF uploaded."
                                    )
                                effective_mode = chosen_mode
                                chunk_bytes = min(
                                    max(1, int(caps.get("chunk_bytes", DEFAULT_CHUNK_BYTES))),
                                    MAX_CHUNK_BYTES,
                                )
                                begin_args: dict[str, Any] = {
                                    "filename": pdf_path.name,
                                    "size_bytes": size,
                                    "mode": effective_mode,
                                }
                                start = await self._call_tool(session, tool_map, "begin_pdf_upload", begin_args)
                                _check_tool_status(start)
                                document_id = start["document_id"]
                                folder = start["folder"]
                                chunk_bytes = min(
                                    max(1, int(start.get("chunk_bytes", chunk_bytes))),
                                    MAX_CHUNK_BYTES,
                                )

                            while offset < size:
                                raw = await asyncio.to_thread(_read_slice, pdf_path, offset, chunk_bytes)
                                if not raw:
                                    raise ValueError("Local PDF changed while uploading.")
                                next_digest = digest.copy()
                                next_digest.update(raw)
                                is_final = offset + len(raw) >= size
                                chunk_args: dict[str, Any] = {
                                    "document_id": document_id,
                                    "offset": offset,
                                    "data_base64": base64.b64encode(raw).decode("ascii"),
                                    "finalize": is_final,
                                }
                                if is_final:
                                    chunk_args["sha256"] = next_digest.hexdigest()

                                ack = await self._call_tool(session, tool_map, "upload_pdf_chunk", chunk_args)
                                _check_tool_status(ack)
                                digest = next_digest
                                offset += len(raw)
                                consecutive_failures = 0
            except BaseException as exc:
                if isinstance(exc, (KeyboardInterrupt, SystemExit, asyncio.CancelledError)):
                    raise
                unwrapped = _unwrap_exception(exc)
                # Never retry non-transient errors (validation/auth/4xx) or pre-upload failures.
                if (
                    _contains_value_error(exc)
                    or _is_non_retryable_http(exc)
                    or _is_auth_error(exc)
                    or not document_id
                ):
                    if document_id:
                        await self._abort_upload_best_effort(document_id)
                    if unwrapped is not None:
                        raise unwrapped from exc
                    raise ValueError(f"Marker upload failed: {_leaf_exception(exc)}") from exc
                consecutive_failures += 1
                if consecutive_failures >= CHUNK_RETRIES:
                    await self._abort_upload_best_effort(document_id)
                    if unwrapped is not None:
                        raise unwrapped from exc
                    raise ValueError(
                        f"Marker upload failed after {CHUNK_RETRIES} attempts: {_leaf_exception(exc)}"
                    ) from exc
                await asyncio.sleep(0.5 * consecutive_failures)

        assert effective_mode is not None
        return {"document_id": document_id, "folder": folder}, effective_mode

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

        if pdf_path is not None:
            submission, mode = await self._upload_pdf(pdf_path, mode)
            document_id = submission["document_id"]
        else:
            submission = {"document_id": document_id}

        try:
            async with self._http_client() as client:
                async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                    async with ClientSession(read, write) as session:
                        await session.initialize()
                        tool_map = await self._discover_tools(session, ("convert_pdf",))
                        arguments: dict[str, Any] = {
                            "document_id": document_id,
                            "offset": offset,
                            "max_chars": max_chars,
                        }
                        if mode is not None:
                            arguments["mode"] = mode
                        deadline = asyncio.get_running_loop().time() + 10
                        while True:
                            data = await self._call_tool(session, tool_map, "convert_pdf", arguments)
                            if data.get("status") not in {"queued", "running"}:
                                return data
                            if asyncio.get_running_loop().time() >= deadline:
                                return data
                            await asyncio.sleep(1)
        except BaseException as exc:
            if isinstance(exc, (KeyboardInterrupt, SystemExit, asyncio.CancelledError)):
                raise
            unwrapped = _unwrap_exception(exc)
            if _is_auth_error(exc):
                raise (unwrapped or ValueError(f"Marker MCP error: {_leaf_exception(exc)}")) from exc
            if pdf_path is None and (
                _contains_value_error(exc)
                or _is_non_retryable_http(exc)
                or _contains_mcp_error(exc)
            ):
                raise (unwrapped or ValueError(f"Marker MCP error: {_leaf_exception(exc)}")) from exc
            # The upload succeeded (or a transient transport error occurred while polling).
            # Return a resumable receipt so callers never re-upload the PDF.
            reason = str(unwrapped or _leaf_exception(exc)).strip()
            detail = (
                f"Marker MCP request interrupted ({reason}). Resume using this document_id."
                if reason
                else "Marker MCP request interrupted. Resume using this document_id."
            )
            receipt: dict[str, Any] = {
                **submission,
                "status": "interrupted",
                "error": detail,
            }
            if mode:
                receipt["mode"] = mode
            return receipt

    async def download_bundle(self, document_id: str, archive: Path) -> None:
        limit = bundle_limit()
        # Reserve ZIP headers for up to 20,000 entries and DEFLATE overhead.
        wire_limit = limit + limit // 50 + 16 * 1024**2
        digest = hashlib.sha256()
        expected_total: int | None = None
        expected_sha256: str | None = None
        offset = 0
        eof = False
        consecutive_failures = 0

        with archive.open("xb") as output:
            while not eof:
                try:
                    async with self._http_client() as client:
                        async with streamable_http_client(self.url, http_client=client) as (read, write, _):
                            async with ClientSession(read, write) as session:
                                await session.initialize()
                                tool_map = await self._discover_tools(session, ("download_bundle_chunk",))
                                while not eof:
                                    chunk_args = {
                                        "document_id": document_id,
                                        "offset": offset,
                                        "max_bytes": DEFAULT_CHUNK_BYTES,
                                    }
                                    part = await self._call_tool(
                                        session, tool_map, "download_bundle_chunk", chunk_args
                                    )
                                    _check_tool_status(part)
                                    total_bytes = int(part["total_bytes"])
                                    sha256_hex = str(part["sha256"]).lower()
                                    if expected_total is None:
                                        expected_total = total_bytes
                                        expected_sha256 = sha256_hex
                                        if expected_total > wire_limit:
                                            raise ValueError("Conversion archive exceeds the download limit.")
                                    elif total_bytes != expected_total or sha256_hex != expected_sha256:
                                        raise ValueError("Conversion archive changed during download. Retry download.")

                                    try:
                                        raw = base64.b64decode(part["data_base64"], validate=True)
                                    except (binascii.Error, ValueError, KeyError) as exc:
                                        raise ValueError("Marker returned invalid base64 bundle data.") from exc

                                    if output.tell() + len(raw) > wire_limit or offset + len(raw) > expected_total:
                                        raise ValueError("Conversion archive exceeds the download limit.")
                                    if raw:
                                        output.write(raw)
                                        digest.update(raw)
                                        offset += len(raw)
                                    consecutive_failures = 0
                                    if part.get("eof"):
                                        eof = True
                                        break
                                    if not raw:
                                        raise ValueError("Marker returned an empty non-final bundle chunk.")
                except BaseException as exc:
                    if isinstance(exc, (KeyboardInterrupt, SystemExit, asyncio.CancelledError)):
                        raise
                    unwrapped = _unwrap_exception(exc)
                    if _contains_value_error(exc) or _is_non_retryable_http(exc) or _is_auth_error(exc):
                        if unwrapped is not None:
                            raise unwrapped from exc
                        raise ValueError(f"Marker bundle download failed: {_leaf_exception(exc)}") from exc
                    consecutive_failures += 1
                    if consecutive_failures >= CHUNK_RETRIES:
                        if unwrapped is not None:
                            raise unwrapped from exc
                        raise ValueError(
                            f"Marker bundle download failed after {CHUNK_RETRIES} attempts: {_leaf_exception(exc)}"
                        ) from exc
                    await asyncio.sleep(0.5 * consecutive_failures)

        if expected_total is None or offset != expected_total:
            raise ValueError("Incomplete conversion archive download.")
        if expected_sha256 is None or not secrets.compare_digest(digest.hexdigest(), expected_sha256):
            raise ValueError("Conversion archive checksum mismatch.")


mcp = FastMCP("marker-client")


@mcp.tool()
async def convert_pdf(
    pdf_path: str = "",
    document_id: str = "",
    offset: Annotated[int, Field(ge=0)] = 0,
    max_chars: Annotated[int, Field(ge=1, le=12000)] = 6000,
    mode: Mode | None = None,
) -> dict[str, Any]:
    """Convert a user-selected local PDF to Markdown through Marker MCP via AI Gateway.

    Give the absolute PDF path on the first call. If queued, running or interrupted, call
    again with its document_id. For more Markdown, pass next_offset as offset.
    """
    client = MarkerClient.from_environment()
    if client is None:
        raise ValueError(
            "Set ATLAS_API_KEY (or MARKER_MCP_TOKEN / ~/.config/marker-mcp/token) to use Marker MCP."
        )
    path = Path(pdf_path).expanduser().resolve() if pdf_path else None
    return await client.convert_pdf(pdf_path=path, document_id=document_id, offset=offset, max_chars=max_chars, mode=mode)


def main():
    mcp.run(transport="stdio")
