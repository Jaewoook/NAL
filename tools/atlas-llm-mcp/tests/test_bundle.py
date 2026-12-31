import asyncio
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import AsyncMock, patch
from zipfile import ZipFile

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import local_server
from marker_bundle import publish


class BundleTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.folder = "2026-12-27-11-00-scan"

    def write_bundle(self, archive, image="images/image.jpg"):
        with ZipFile(archive, "w") as output:
            output.writestr(f"{self.folder}/scan.md", "![graph](images/image.jpg)")
            output.writestr(f"{self.folder}/metadata.json", "{}")
            output.writestr(f"{self.folder}/{image}", b"fixture")

    def test_poll_and_extract_preserves_server_copy(self):
        client = AsyncMock()
        doc = "a" * 32
        result = {"document_id": doc, "folder": self.folder, "filename": "scan.md", "mode": "fast"}
        client.convert_pdf.side_effect = [dict(result, status="queued"), dict(result, status="ready")]
        client.download_bundle.side_effect = lambda _, archive: self.write_bundle(archive)
        with patch.object(local_server.MarkerClient, "from_environment", return_value=client):
            first = asyncio.run(local_server.convert_pdf("scan.pdf", workspace=str(self.root), mode="fast"))
            self.assertEqual(first["output_path"], str(self.root / self.folder))
            saved = asyncio.run(local_server.convert_pdf(document_id=doc, workspace=str(self.root),
                                                        output_path=first["output_path"]))
        self.assertEqual(client.convert_pdf.await_args_list[0].kwargs["mode"], "fast")
        path = Path(saved["output_path"])
        self.assertEqual(path.read_text(), "![graph](images/image.jpg)")
        self.assertEqual((path.parent / "images/image.jpg").read_bytes(), b"fixture")

    def test_pure_mcp_chunked_download_retries_and_verifies_sha256(self):
        import base64
        import hashlib
        from types import SimpleNamespace
        import marker_client

        raw_archive = self.root / "source.zip"
        self.write_bundle(raw_archive)
        payload = raw_archive.read_bytes()
        digest = hashlib.sha256(payload).hexdigest()
        mid = len(payload) // 2
        attempts = {"chunk1": 0}

        class _FakeSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                return SimpleNamespace(tools=[SimpleNamespace(name="marker-download_bundle_chunk")])

            async def call_tool(self, name: str, args: dict):
                self.assertEqual_name = name
                offset = args["offset"]
                if offset == 0:
                    piece = payload[:mid]
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={
                            "status": "ok",
                            "offset": 0,
                            "next_offset": mid,
                            "total_bytes": len(payload),
                            "sha256": digest,
                            "eof": False,
                            "data_base64": base64.b64encode(piece).decode("ascii"),
                        },
                        content=[],
                    )
                attempts["chunk1"] += 1
                if attempts["chunk1"] == 1:
                    raise ConnectionError("transient drop")
                piece = payload[mid:]
                return SimpleNamespace(
                    isError=False,
                    structuredContent={
                        "status": "ok",
                        "offset": mid,
                        "next_offset": None,
                        "total_bytes": len(payload),
                        "sha256": digest,
                        "eof": True,
                        "data_base64": base64.b64encode(piece).decode("ascii"),
                    },
                    content=[],
                )

        class _FakeTransport:
            def __init__(self, fail_exit: bool = False):
                self.fail_exit = fail_exit
                self.broken = False

            async def __aenter__(self):
                return (None, None, None)

            async def __aexit__(self, exc_type, _exc, _tb):
                # Simulate anyio TaskGroup raising ExceptionGroup during teardown after a transport drop.
                if self.fail_exit and exc_type is not None:
                    raise ExceptionGroup("tg", [ConnectionError("teardown error")])
                return None

        dest = self.root / "downloaded.zip"
        client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-test")
        with patch(
            "marker_client.streamable_http_client", side_effect=lambda *_a, **_kw: _FakeTransport(fail_exit=True)
        ), patch("marker_client.ClientSession", side_effect=lambda *_a, **_kw: _FakeSession()), patch(
            "marker_client.asyncio.sleep", new_callable=AsyncMock
        ):
            asyncio.run(client.download_bundle("a" * 32, dest))

        self.assertEqual(attempts["chunk1"], 2)
        self.assertEqual(dest.read_bytes(), payload)

        # Also test multi-chunk upload reconnect + SHA-256 preservation when chunk 2 fails on attempt 1.
        pdf = b"%PDF-1.7\n" + b"chunk-body\n" * 10
        pdf_path = self.root / "retry.pdf"
        pdf_path.write_bytes(pdf)
        expected_pdf_sha = hashlib.sha256(pdf).hexdigest()
        upload_state = {"received": bytearray(), "chunk2_fails": 0, "final_sha": ""}

        class _UploadSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                names = ("marker-get_capabilities", "marker-begin_pdf_upload", "marker-upload_pdf_chunk")
                return SimpleNamespace(tools=[SimpleNamespace(name=n) for n in names])

            async def call_tool(self, name: str, args: dict):
                if name == "marker-get_capabilities":
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={
                            "status": "ok",
                            "version": "2.2.1",
                            "modes": ["vllm"],
                            "default_mode": "vllm",
                            "max_bytes": 1024 * 1024,
                            "chunk_bytes": 40,
                        },
                        content=[],
                    )
                if name == "marker-begin_pdf_upload":
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={
                            "status": "uploading",
                            "document_id": "b" * 32,
                            "folder": self.folder,
                            "mode": "vllm",
                            "chunk_bytes": 40,
                        },
                        content=[],
                    )
                if name == "marker-upload_pdf_chunk":
                    if args["offset"] == 40 and upload_state["chunk2_fails"] == 0:
                        upload_state["chunk2_fails"] += 1
                        raise ConnectionError("chunk 2 dropped")
                    raw = base64.b64decode(args["data_base64"], validate=True)
                    if args["offset"] == len(upload_state["received"]):
                        upload_state["received"].extend(raw)
                    if args.get("finalize"):
                        upload_state["final_sha"] = args.get("sha256", "")
                        return SimpleNamespace(
                            isError=False,
                            structuredContent={"status": "uploaded", "document_id": "b" * 32, "folder": self.folder},
                            content=[],
                        )
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={"status": "uploading", "next_offset": len(upload_state["received"])},
                        content=[],
                    )
                raise AssertionError(name)

        upload_session_cls = _UploadSession
        upload_session_cls.folder = self.folder
        with patch(
            "marker_client.streamable_http_client", side_effect=lambda *_a, **_kw: _FakeTransport(fail_exit=True)
        ), patch("marker_client.ClientSession", side_effect=lambda *_a, **_kw: upload_session_cls()), patch(
            "marker_client.asyncio.sleep", new_callable=AsyncMock
        ):
            sub, chosen = asyncio.run(client._upload_pdf(pdf_path, "vllm"))
        self.assertEqual(sub["document_id"], "b" * 32)
        self.assertEqual(chosen, "vllm")
        self.assertEqual(bytes(upload_state["received"]), pdf)
        self.assertEqual(upload_state["final_sha"], expected_pdf_sha)
        self.assertEqual(upload_state["chunk2_fails"], 1)

        # Corrupted checksum must fail loudly
        bad_dest = self.root / "corrupt.zip"

        class _CorruptSession(_FakeSession):
            async def call_tool(self, _name: str, _args: dict):
                return SimpleNamespace(
                    isError=False,
                    structuredContent={
                        "status": "ok",
                        "offset": 0,
                        "next_offset": None,
                        "total_bytes": len(payload),
                        "sha256": "0" * 64,
                        "eof": True,
                        "data_base64": base64.b64encode(payload).decode("ascii"),
                    },
                    content=[],
                )

        with patch("marker_client.streamable_http_client", return_value=_FakeTransport()), patch(
            "marker_client.ClientSession", return_value=_CorruptSession()
        ):
            with self.assertRaisesRegex(ValueError, "checksum mismatch"):
                asyncio.run(client.download_bundle("a" * 32, bad_dest))

    def test_custom_markdown_path(self):
        archive = self.root / "result.zip"
        self.write_bundle(archive)
        path = publish(archive, self.folder, "scan.md", self.root / "my result.md")
        self.assertIn("my%20result.assets/images/image.jpg", path.read_text())
        self.assertTrue((self.root / "my result.assets/images/image.jpg").is_file())

    def test_rejects_escaping_zip(self):
        archive = self.root / "result.zip"
        self.write_bundle(archive, "../outside.jpg")
        with self.assertRaisesRegex(ValueError, "bundle path"):
            publish(archive, self.folder, "scan.md", self.root / self.folder)
        self.assertFalse((self.root / "outside.jpg").exists())
        self.assertFalse((self.root / self.folder).exists())

    def test_configured_extraction_limit(self):
        archive = self.root / "test.zip"
        with ZipFile(archive, "w") as output:
            output.writestr(f"{self.folder}/scan.md", b"x" * (1024**2 + 1))
            output.writestr(f"{self.folder}/metadata.json", "{}")
        with patch.dict(os.environ, MARKER_MAX_BUNDLE_MIB="1"):
            with self.assertRaisesRegex(ValueError, "Oversized"):
                publish(archive, self.folder, "scan.md", self.root / self.folder)
        self.assertFalse((self.root / self.folder).exists())

    def test_failed_upload_calls_abort_pdf_upload(self):
        from types import SimpleNamespace
        import marker_client

        pdf_path = self.root / "fail.pdf"
        pdf_path.write_bytes(b"%PDF-1.7\n" + b"body\n" * 20)
        aborted_ids: list[str] = []

        class _FakeTransport:
            async def __aenter__(self):
                return (None, None, None)

            async def __aexit__(self, *_a):
                return None

        class _AbortTrackingSession:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def initialize(self):
                return None

            async def list_tools(self):
                names = (
                    "marker-get_capabilities",
                    "marker-begin_pdf_upload",
                    "marker-upload_pdf_chunk",
                    "marker-abort_pdf_upload",
                )
                return SimpleNamespace(tools=[SimpleNamespace(name=n) for n in names], nextCursor=None)

            async def call_tool(self, name: str, args: dict):
                if name == "marker-get_capabilities":
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={
                            "status": "ok",
                            "version": "2.2.1",
                            "modes": ["vllm"],
                            "default_mode": "vllm",
                            "max_bytes": 1024 * 1024,
                            "chunk_bytes": 32,
                        },
                        content=[],
                    )
                if name == "marker-begin_pdf_upload":
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={
                            "status": "uploading",
                            "document_id": "c" * 32,
                            "folder": "2026-12-31-00-00-fail",
                            "mode": "vllm",
                            "chunk_bytes": 32,
                        },
                        content=[],
                    )
                if name == "marker-upload_pdf_chunk":
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={"status": "error", "code": 422, "error": "checksum mismatch"},
                        content=[],
                    )
                if name == "marker-abort_pdf_upload":
                    aborted_ids.append(args["document_id"])
                    return SimpleNamespace(
                        isError=False,
                        structuredContent={"status": "aborted", "document_id": args["document_id"]},
                        content=[],
                    )
                raise AssertionError(name)

        client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-test")
        with patch("marker_client.streamable_http_client", side_effect=lambda *_a, **_kw: _FakeTransport()), patch(
            "marker_client.ClientSession", side_effect=lambda *_a, **_kw: _AbortTrackingSession()
        ):
            with self.assertRaisesRegex(ValueError, "422.*checksum"):
                asyncio.run(client._upload_pdf(pdf_path, "vllm"))
        self.assertEqual(aborted_ids, ["c" * 32])
