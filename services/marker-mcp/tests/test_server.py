import asyncio
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import time
import unittest
from unittest.mock import patch
from zipfile import ZipFile

from starlette.exceptions import HTTPException
from starlette.testclient import TestClient

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from jobs import Queue, Settings
from server import Storage, create_app

CLIENT = {"Authorization": "Bearer " + "a" * 32}
RUNNER = {"Authorization": "Bearer " + "b" * 32}
PDF = b"%PDF-1.7\n" + b"payload-line\n" * 16


def result_zip(name="images/figure.jpg"):
    output = io.BytesIO()
    with ZipFile(output, "w") as bundle:
        bundle.writestr("document.md", "![figure](images/figure.jpg)")
        bundle.writestr("metadata.json", '{"marker_version":"test"}')
        bundle.writestr(name, b"image")
    return output.getvalue()


class QueueTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.settings = Settings(self.root, max_mib=1, min_free_gib=0, bundle_mib=2)
        self.client = self.enterContext(TestClient(create_app("a" * 32, "b" * 32, self.settings)))

    def mcp_call(self, tool: str, arguments: dict | None = None, headers: dict | None = None):
        response = self.client.post(
            "/mcp",
            headers={**(headers or CLIENT), "Accept": "application/json, text/event-stream"},
            json={
                "jsonrpc": "2.0",
                "method": "tools/call",
                "id": 1,
                "params": {"name": tool, "arguments": arguments or {}},
            },
        )
        return response

    def call_tool(self, tool: str, arguments: dict | None = None):
        response = self.mcp_call(tool, arguments)
        self.assertEqual(response.status_code, 200, response.text)
        body = response.json()
        self.assertNotIn("error", body, body)
        result = body["result"]
        self.assertFalse(result.get("isError"), body)
        if result.get("structuredContent") is not None:
            return result["structuredContent"]
        return json.loads(result["content"][0]["text"])

    def upload(self, name="scan.pdf", data=PDF, mode=None, chunk_size=64):
        begin_args = {"filename": name, "size_bytes": len(data)}
        if mode is not None:
            begin_args["mode"] = mode
        start = self.call_tool("begin_pdf_upload", begin_args)
        self.assertEqual(start["status"], "uploading", start)
        doc_id = start["document_id"]
        digest = hashlib.sha256(data).hexdigest()
        offset = 0
        while offset < len(data):
            piece = data[offset:offset + chunk_size]
            is_final = offset + len(piece) >= len(data)
            args = {
                "document_id": doc_id,
                "offset": offset,
                "data_base64": base64.b64encode(piece).decode("ascii"),
                "finalize": is_final,
            }
            if is_final:
                args["sha256"] = digest
            ack = self.call_tool("upload_pdf_chunk", args)
            expected_status = "uploaded" if is_final else "uploading"
            self.assertEqual(ack["status"], expected_status, ack)
            offset += len(piece)
        return doc_id

    def download_bundle(self, doc: str, chunk_size: int = 64) -> bytes:
        buf = bytearray()
        offset = 0
        expected_sha = None
        expected_total = None
        while True:
            part = self.call_tool(
                "download_bundle_chunk",
                {"document_id": doc, "offset": offset, "max_bytes": chunk_size},
            )
            self.assertEqual(part["status"], "ok", part)
            if expected_sha is None:
                expected_sha = part["sha256"]
                expected_total = part["total_bytes"]
            else:
                self.assertEqual(part["sha256"], expected_sha)
                self.assertEqual(part["total_bytes"], expected_total)
            raw = base64.b64decode(part["data_base64"], validate=True)
            buf.extend(raw)
            offset += len(raw)
            if part["eof"]:
                self.assertIsNone(part["next_offset"])
                break
            self.assertEqual(part["next_offset"], offset)
        self.assertEqual(len(buf), expected_total)
        self.assertEqual(hashlib.sha256(buf).hexdigest(), expected_sha)
        return bytes(buf)

    def convert(self, doc, **kwargs):
        return self.call_tool("convert_pdf", {"document_id": doc, **kwargs})

    def claim(self):
        return self.client.post("/runner/claim", headers=RUNNER).json()

    def test_bundle_and_roles(self):
        self.assertEqual(self.client.post("/runner/claim", headers=CLIENT).status_code, 401)
        self.assertEqual(self.mcp_call("get_capabilities", headers=RUNNER).status_code, 401)
        # Legacy HTTP /documents routes are removed; clients use Pure MCP only.
        self.assertEqual(self.client.post("/documents", headers=CLIENT, content=PDF).status_code, 404)
        self.assertEqual(self.client.get("/documents/capabilities", headers=CLIENT).status_code, 404)

        oversized = self.call_tool("begin_pdf_upload", {"filename": "big.pdf", "size_bytes": 1024**2 + 1})
        self.assertEqual(oversized["status"], "error")
        self.assertEqual(oversized["code"], 413)

        doc = self.upload("../테스트.pdf")
        queued = self.convert(doc)
        self.assertRegex(queued["folder"], r"^\d{4}(-\d{2}){4}-테스트$")
        self.assertEqual(queued["mode"], "vllm")
        job = self.claim()
        self.assertEqual(job["id"], doc)
        self.assertEqual(job["max_pages"], 500)
        headers = {**RUNNER, "X-Job-Lease": job["lease"]}
        route = f"/runner/{doc}"
        self.assertEqual(self.client.get(route + "/pdf", headers=headers).content, PDF)
        self.assertEqual(self.client.post(route + "/heartbeat", headers=headers).status_code, 204)
        self.assertEqual(self.client.put(route + "/result", headers=headers,
                                         content=result_zip("../oops")).status_code, 422)
        for _ in range(2):
            self.assertEqual(self.client.put(route + "/result", headers=headers,
                                             content=result_zip()).status_code, 204)
        self.assertFalse((self.root / ".jobs" / f"{doc}.pdf").exists())
        self.assertEqual(self.convert(doc, max_chars=2)["markdown"], "![")
        self.assertEqual(self.convert(doc, offset=2)["markdown"], "figure](images/figure.jpg)")
        folder = self.root / queued["folder"]
        self.assertTrue((folder / "테스트.md").is_file())

        bundle_cache = self.root / ".jobs" / f"{doc}.bundle.zip"
        for _ in range(2):
            raw_zip = self.download_bundle(doc, chunk_size=64)
            with ZipFile(io.BytesIO(raw_zip)) as archive:
                self.assertEqual(archive.read(folder.name + "/images/figure.jpg"), b"image")
        self.assertTrue(bundle_cache.is_file())

        # Idle bundle cache eviction frees the zip while keeping the extracted folder,
        # and a subsequent download transparently rebuilds it.
        old = time.time() - 3700
        os.utime(bundle_cache, (old, old))
        recovered = Queue(self.settings)
        self.assertEqual(recovered.jobs[doc].status, "ready")
        self.assertFalse(bundle_cache.exists())
        self.assertTrue(folder.is_dir())
        raw_zip_rebuilt = self.download_bundle(doc, chunk_size=128)
        with ZipFile(io.BytesIO(raw_zip_rebuilt)) as archive:
            self.assertEqual(archive.read(folder.name + "/images/figure.jpg"), b"image")

        recovered = Queue(self.settings)
        recovered.jobs[doc].updated -= 86401
        recovered.expire()
        self.assertFalse(folder.exists())
        self.assertFalse(bundle_cache.exists())

    def test_chunked_upload_idempotency_validation_and_recovery(self):
        # Reject non-PDF early on chunk 0
        bad = self.call_tool("begin_pdf_upload", {"filename": "not.pdf", "size_bytes": 16})
        bad_res = self.call_tool(
            "upload_pdf_chunk",
            {
                "document_id": bad["document_id"],
                "offset": 0,
                "data_base64": base64.b64encode(b"plain text data!").decode("ascii"),
                "finalize": True,
            },
        )
        self.assertEqual(bad_res["code"], 422)
        self.assertIn("PDF header", bad_res["error"])
        self.assertFalse((self.root / ".jobs" / f"{bad['document_id']}.part").exists())

        # Idempotent chunk retry, gap/mismatch rejection, checksum check, and idempotent finalize retry
        start = self.call_tool("begin_pdf_upload", {"filename": "chunked.pdf", "size_bytes": len(PDF)})
        doc = start["document_id"]
        first_part = PDF[:40]
        second_part = PDF[40:]
        b64_first = base64.b64encode(first_part).decode("ascii")
        b64_second = base64.b64encode(second_part).decode("ascii")

        ack1 = self.call_tool("upload_pdf_chunk", {"document_id": doc, "offset": 0, "data_base64": b64_first})
        self.assertEqual(ack1["next_offset"], 40)
        # Retry same chunk identically -> idempotent success
        ack1_retry = self.call_tool("upload_pdf_chunk", {"document_id": doc, "offset": 0, "data_base64": b64_first})
        self.assertEqual(ack1_retry["status"], "uploading")
        self.assertEqual(ack1_retry["next_offset"], 40)
        # Conflicting bytes at existing offset -> 409
        conflict = self.call_tool(
            "upload_pdf_chunk",
            {"document_id": doc, "offset": 0, "data_base64": base64.b64encode(b"X" * 40).decode("ascii")},
        )
        self.assertEqual(conflict["code"], 409)
        # Gap offset -> 409 with expected next_offset
        gap = self.call_tool("upload_pdf_chunk", {"document_id": doc, "offset": 50, "data_base64": b64_second})
        self.assertEqual(gap["code"], 409)
        self.assertEqual(gap["next_offset"], 40)
        # Calling convert_pdf while still uploading -> uploading error
        early = self.convert(doc)
        self.assertEqual(early["status"], "uploading")
        # Bad checksum on finalize -> 422 without finalizing
        bad_sha = self.call_tool(
            "upload_pdf_chunk",
            {
                "document_id": doc,
                "offset": 40,
                "data_base64": b64_second,
                "finalize": True,
                "sha256": "0" * 64,
            },
        )
        self.assertEqual(bad_sha["code"], 422)
        self.assertIn("checksum", bad_sha["error"].lower())
        # Retry finalize with correct checksum (now all bytes already received)
        good_sha = hashlib.sha256(PDF).hexdigest()
        done = self.call_tool(
            "upload_pdf_chunk",
            {
                "document_id": doc,
                "offset": 40,
                "data_base64": b64_second,
                "finalize": True,
                "sha256": good_sha,
            },
        )
        self.assertEqual(done["status"], "uploaded")
        self.assertEqual(done["sha256"], good_sha)
        # Idempotent retry of finalize after upload already completed
        done_retry = self.call_tool(
            "upload_pdf_chunk",
            {
                "document_id": doc,
                "offset": 40,
                "data_base64": b64_second,
                "finalize": True,
                "sha256": good_sha,
            },
        )
        self.assertEqual(done_retry["status"], "uploaded")
        self.assertEqual(done_retry["sha256"], good_sha)

        # Simulate interrupted upload with trailing uncommitted bytes in .part -> truncated on recovery
        partial = self.call_tool("begin_pdf_upload", {"filename": "partial.pdf", "size_bytes": len(PDF)})
        pdoc = partial["document_id"]
        self.call_tool("upload_pdf_chunk", {"document_id": pdoc, "offset": 0, "data_base64": b64_first})
        part_file = self.root / ".jobs" / f"{pdoc}.part"
        part_file.write_bytes(first_part + b"uncommitted-tail")
        recovered = Queue(self.settings)
        self.assertEqual(recovered.jobs[pdoc].status, "uploading")
        self.assertEqual(part_file.stat().st_size, len(first_part))
        # Expired abandoned upload cleans up .part
        recovered.jobs[pdoc].updated -= 3601
        recovered.expire()
        self.assertNotIn(pdoc, recovered.jobs)
        self.assertFalse(part_file.exists())

    def test_retry_fencing_and_unsupported_mode(self):
        doc = self.upload()
        self.convert(doc, mode="balanced")
        first = self.claim()
        self.assertEqual(first["mode"], "balanced")
        for attempt in range(4):
            current = first if attempt == 0 else self.claim()
            if attempt:
                stale = {**RUNNER, "X-Job-Lease": first["lease"]}
                self.assertEqual(self.client.put(f"/runner/{doc}/result", headers=stale,
                                                 content=result_zip()).status_code, 409)
            self.assertEqual(self.client.post(f"/runner/{doc}/fail",
                headers={**RUNNER, "X-Job-Lease": current["lease"]}).status_code, 204)
        self.assertEqual(self.convert(doc)["status"], "failed")
        other = self.upload()
        self.convert(other)
        job = self.claim()
        self.client.post(f"/runner/{other}/fail", headers={
            **RUNNER, "X-Job-Lease": job["lease"], "X-Job-Error": "unsupported"})
        self.assertIn("selected mode", self.convert(other)["error"])

    def test_collisions_and_interrupted_runner(self):
        queue = Queue(Settings(self.root, timestamp="fixed"))
        for _ in range(2):
            path = self.root / "pending"
            path.write_bytes(PDF)
            job = queue.add("a.pdf", path)
            queue.enqueue(job, "auto")
        self.assertEqual(job.folder, "fixed-a-2")
        first = queue.claim()
        second = queue.claim()
        self.assertNotEqual(first.id, second.id)
        old = first.lease
        first.updated -= 121
        self.assertEqual(queue.claim().id, first.id)
        self.assertFalse(queue.owns(first, old))
        self.assertTrue(queue.owns(second, second.lease))

    def test_capabilities_and_resume_before_first_poll(self):
        unavail = self.call_tool("get_capabilities")
        self.assertEqual(unavail["status"], "unavailable")
        self.assertEqual(unavail["code"], 503)

        doc = self.upload()
        self.convert(doc, mode="balanced")
        headers = {**RUNNER, "X-Marker-Version": "2.1.0", "X-Marker-Modes": "balanced,fast"}
        claim = self.client.post("/runner/claim", headers=headers).json()
        self.assertEqual((claim["heartbeat_seconds"], claim["lease_seconds"], claim["timeout_seconds"]),
                         (30, 120, 21600))
        info = self.call_tool("get_capabilities")
        self.assertEqual(info["status"], "ok")
        self.assertEqual(info["modes"], ["balanced", "fast"])
        self.assertEqual(info["default_mode"], "vllm")
        self.assertGreater(info["chunk_bytes"], 0)

        rejected = self.call_tool("begin_pdf_upload", {"filename": "scan.pdf", "size_bytes": len(PDF), "mode": "vllm"})
        self.assertEqual(rejected["status"], "error")
        self.assertEqual(rejected["code"], 422)

        doc = self.upload(mode="fast")
        self.assertEqual(self.convert(doc)["mode"], "fast")

    def test_queued_expiry_is_visible(self):
        queue = Queue(self.settings)
        path = self.root / "pending"
        path.write_bytes(PDF)
        job = queue.add("a.pdf", path)
        queue.enqueue(job, "no_ocr")
        job.updated -= 3601
        queue.expire()
        self.assertEqual(queue.jobs[job.id].status, "queued")
        self.assertTrue(queue.pdf(job).exists())
        job.updated -= 24 * 3600
        self.assertIsNone(queue.claim())
        self.assertEqual(job.status, "failed")
        self.assertIn("wait limit", Queue(self.settings).jobs[job.id].error)
        self.assertFalse(queue.pdf(job).exists())
        job.updated -= 24 * 3600 + 1
        queue.expire()
        self.assertNotIn(job.id, queue.jobs)

    def test_quarantine_preserves_pdf_and_other_jobs(self):
        good = self.upload()
        bad = self.upload()
        state = self.root / ".jobs"
        (state / f"{bad}.json").write_text("{")
        with self.assertLogs(level="ERROR"):
            queue = Queue(self.settings)
        self.assertIn(good, queue.jobs)
        self.assertNotIn(bad, queue.jobs)
        self.assertEqual(next((state / "quarantine").rglob("*.pdf")).read_bytes(), PDF)
        self.assertIn(good, Queue(self.settings).jobs)

    def test_config_and_concurrent_reservations(self):
        with self.assertRaises(ValueError):
            Settings(self.root, heartbeat_seconds=60)
        with patch.dict("os.environ", {"MARKER_STORAGE_PATH": str(self.root), "MARKER_STORAGE_QUOTA_GIB": "1",
                                       "MARKER_MIN_FREE_SPACE_GIB": "0", "MARKER_LEASE_SECONDS": "180",
                                       "MARKER_MAX_FILE_SIZE_MIB": "700"}):
            settings = Settings.from_env()
        self.assertEqual(settings.lease_seconds, 180)
        queue = Queue(settings)
        storage = Storage(queue)

        async def run():
            async with storage.reserve(800 * 1024**2):
                with self.assertRaises(HTTPException) as error:
                    async with storage.reserve(300 * 1024**2):
                        self.fail("overcommitted quota")
                self.assertEqual(error.exception.status_code, 507)
            self.assertEqual(storage.reserved, 0)
            # In-progress chunked uploads also count against remaining quota.
            job = await storage.reserve_upload(
                600 * 1024**2,
                lambda: queue.begin_upload("huge.pdf", 600 * 1024**2),
            )
            self.assertEqual(storage.pending_upload_bytes(), 600 * 1024**2)
            with self.assertRaises(HTTPException) as error:
                await storage.reserve_upload(500 * 1024**2, lambda: self.fail("should not create"))
            self.assertEqual(error.exception.status_code, 507)
            queue.remove(job)
            self.assertEqual(storage.pending_upload_bytes(), 0)

        with patch("server.shutil.disk_usage") as usage:
            usage.return_value.free = 2 * 1024**3
            asyncio.run(run())
            usage.return_value.free = 1
            r = self.call_tool("begin_pdf_upload", {"filename": "scan.pdf", "size_bytes": len(PDF)})
            self.assertEqual(r["status"], "error")
            self.assertEqual(r["code"], 507)

    def test_native_modes_and_previous_queue_migration(self):
        for mode in ("auto", "fast", "balanced", "indra", "surya", "accurate", "no_ocr", "vllm"):
            doc = self.upload()
            self.assertEqual(self.convert(doc, mode=mode)["mode"], mode)
            self.assertEqual(self.claim()["mode"], mode)
        record = self.root / ".jobs" / f"{doc}.json"
        old = json.loads(record.read_text())
        old["mode"] = "quality"
        record.write_text(json.dumps(old))
        self.assertEqual(Queue(self.settings).jobs[doc].mode, "vllm")

    def test_expanded_archive_capacity(self):
        doc = self.upload()
        self.convert(doc)
        job = self.claim()
        headers = {**RUNNER, "X-Job-Lease": job["lease"]}
        data = result_zip()
        with patch("server.shutil.disk_usage") as usage:
            usage.return_value.free = len(data) + 4096
            response = self.client.put(f"/runner/{doc}/result", headers=headers, content=data)
            self.assertEqual(response.status_code, 507)
        self.assertEqual(self.client.put(f"/runner/{doc}/result", headers=headers, content=data).status_code, 204)
        with patch("server.shutil.disk_usage") as usage:
            usage.return_value.free = 1
            err = self.call_tool("download_bundle_chunk", {"document_id": doc})
            self.assertEqual(err["status"], "error")
            self.assertEqual(err["code"], 507)
        raw_zip = self.download_bundle(doc)
        self.assertGreater(len(raw_zip), 0)

    def test_download_bundle_chunk_avoids_structured_duplication_and_defers_expiry(self):
        # H1: download_bundle_chunk must omit structuredContent so base64 isn't serialized twice.
        doc = self.upload()
        self.convert(doc)
        job = self.claim()
        headers = {**RUNNER, "X-Job-Lease": job["lease"]}
        incompressible = os.urandom(512 * 1024)
        payload = io.BytesIO()
        with ZipFile(payload, "w") as bundle:
            bundle.writestr("document.md", "![fig](images/fig.png)")
            bundle.writestr("metadata.json", '{"marker_version":"test"}')
            bundle.writestr("images/fig.png", incompressible)
        self.assertEqual(
            self.client.put(f"/runner/{doc}/result", headers=headers, content=payload.getvalue()).status_code,
            204,
        )

        resp = self.mcp_call("download_bundle_chunk", {"document_id": doc, "offset": 0, "max_bytes": 1024 * 1024})
        self.assertEqual(resp.status_code, 200)
        body = resp.json()
        self.assertNotIn("structuredContent", body["result"])
        part = json.loads(body["result"]["content"][0]["text"])
        self.assertTrue(part["eof"])
        raw_zip_len = part["total_bytes"]
        self.assertGreater(raw_zip_len, 512 * 1024)
        # Base64 is ~1.333x; without structuredContent duplication the entire JSON-RPC body stays < 1.4x.
        self.assertLess(len(resp.content), int(raw_zip_len * 1.4))

        # L1: active_bundles defers retention expiry until the download finishes.
        recovered = Queue(self.settings)
        folder = self.root / recovered.jobs[doc].folder
        bundle_cache = self.root / ".jobs" / f"{doc}.bundle.zip"
        recovered.jobs[doc].updated -= 86401
        recovered.expire(active_bundles={doc})
        self.assertIn(doc, recovered.jobs)
        self.assertTrue(folder.is_dir())
        self.assertTrue(bundle_cache.is_file())
        recovered.expire()
        self.assertNotIn(doc, recovered.jobs)
        self.assertFalse(folder.exists())
        self.assertFalse(bundle_cache.exists())

    def test_abort_upload_uploading_cap_and_failed_replay(self):
        # M4: concurrent uploading cap prevents abandoned uploads from exhausting all max_active slots,
        # and abort_pdf_upload releases uploading slots immediately.
        capped_root = self.root / "capped"
        capped_root.mkdir()
        capped_settings = Settings(capped_root, max_mib=1, min_free_gib=0, max_active=4, bundle_mib=2)
        with TestClient(create_app("a" * 32, "b" * 32, capped_settings)) as capped_client:
            def call(tool: str, arguments: dict | None = None):
                r = capped_client.post(
                    "/mcp",
                    headers={**CLIENT, "Accept": "application/json, text/event-stream"},
                    json={"jsonrpc": "2.0", "method": "tools/call", "id": 1, "params": {"name": tool, "arguments": arguments or {}}},
                )
                self.assertEqual(r.status_code, 200, r.text)
                res = r.json()["result"]
                return res["structuredContent"] if res.get("structuredContent") is not None else json.loads(res["content"][0]["text"])

            up1 = call("begin_pdf_upload", {"filename": "a.pdf", "size_bytes": len(PDF)})
            up2 = call("begin_pdf_upload", {"filename": "b.pdf", "size_bytes": len(PDF)})
            self.assertEqual(up1["status"], "uploading")
            self.assertEqual(up2["status"], "uploading")
            # max_uploading = max(1, 4 // 2) = 2 -> 3rd concurrent upload is rejected with 429.
            up3 = call("begin_pdf_upload", {"filename": "c.pdf", "size_bytes": len(PDF)})
            self.assertEqual(up3["code"], 429)

            # Invalid / unknown abort returns 404.
            self.assertEqual(call("abort_pdf_upload", {"document_id": "bad"})["code"], 404)
            self.assertEqual(call("abort_pdf_upload", {"document_id": "z" * 32})["code"], 404)

            # Aborting up1 removes its .part and frees a slot for up3.
            aborted = call("abort_pdf_upload", {"document_id": up1["document_id"]})
            self.assertEqual(aborted, {"status": "aborted", "document_id": up1["document_id"]})
            self.assertFalse((capped_root / ".jobs" / f"{up1['document_id']}.part").exists())
            up3_ok = call("begin_pdf_upload", {"filename": "c.pdf", "size_bytes": len(PDF)})
            self.assertEqual(up3_ok["status"], "uploading")

            # Finalize up2 -> abort_pdf_upload must reject finalized jobs with 409.
            digest = hashlib.sha256(PDF).hexdigest()
            done = call(
                "upload_pdf_chunk",
                {
                    "document_id": up2["document_id"],
                    "offset": 0,
                    "data_base64": base64.b64encode(PDF).decode("ascii"),
                    "finalize": True,
                    "sha256": digest,
                },
            )
            self.assertEqual(done["status"], "uploaded")
            self.assertEqual(call("abort_pdf_upload", {"document_id": up2["document_id"]})["code"], 409)

            # Failed job must not accept idempotent upload_pdf_chunk replay.
            call("convert_pdf", {"document_id": up2["document_id"]})
            claimed = capped_client.post("/runner/claim", headers=RUNNER).json()
            capped_client.post(
                f"/runner/{claimed['id']}/fail",
                headers={**RUNNER, "X-Job-Lease": claimed["lease"], "X-Job-Error": "invalid"},
            )
            replay_failed = call(
                "upload_pdf_chunk",
                {
                    "document_id": up2["document_id"],
                    "offset": 0,
                    "data_base64": base64.b64encode(PDF).decode("ascii"),
                    "finalize": True,
                    "sha256": digest,
                },
            )
            self.assertEqual(replay_failed["code"], 409)

    def test_runner_result_allows_zip_overhead_within_expanded_limit(self):
        # L2: compressed ZIP slightly over bundle_bytes (due to ZIP headers on incompressible data)
        # must succeed when uncompressed expanded content is <= bundle_bytes.
        tight_root = self.root / "tight"
        tight_root.mkdir()
        tight_settings = Settings(tight_root, max_mib=1, min_free_gib=0, bundle_mib=1)
        with TestClient(create_app("a" * 32, "b" * 32, tight_settings)) as tight_client:
            def call(tool: str, arguments: dict | None = None):
                r = tight_client.post(
                    "/mcp",
                    headers={**CLIENT, "Accept": "application/json, text/event-stream"},
                    json={"jsonrpc": "2.0", "method": "tools/call", "id": 1, "params": {"name": tool, "arguments": arguments or {}}},
                )
                res = r.json()["result"]
                return res["structuredContent"] if res.get("structuredContent") is not None else json.loads(res["content"][0]["text"])

            start = call("begin_pdf_upload", {"filename": "tight.pdf", "size_bytes": len(PDF)})
            doc = start["document_id"]
            call(
                "upload_pdf_chunk",
                {
                    "document_id": doc,
                    "offset": 0,
                    "data_base64": base64.b64encode(PDF).decode("ascii"),
                    "finalize": True,
                    "sha256": hashlib.sha256(PDF).hexdigest(),
                },
            )
            call("convert_pdf", {"document_id": doc})
            claimed = tight_client.post("/runner/claim", headers=RUNNER).json()
            headers = {**RUNNER, "X-Job-Lease": claimed["lease"]}

            # Build a ZIP whose uncompressed total is <= 1 MiB, but whose ZIP wire size > 1 MiB.
            md = "![img](images/raw.png)"
            meta = '{"marker_version":"test"}'
            img_size = 1024**2 - len(md.encode()) - len(meta.encode())
            buf = io.BytesIO()
            with ZipFile(buf, "w") as bundle:
                bundle.writestr("document.md", md)
                bundle.writestr("metadata.json", meta)
                bundle.writestr("images/raw.png", os.urandom(img_size))
            wire_zip = buf.getvalue()
            self.assertGreater(len(wire_zip), 1024**2)

            resp = tight_client.put(f"/runner/{doc}/result", headers=headers, content=wire_zip)
            self.assertEqual(resp.status_code, 204, resp.text)

            # A ZIP whose uncompressed content exceeds bundle_bytes must still fail with 422.
            start2 = call("begin_pdf_upload", {"filename": "over.pdf", "size_bytes": len(PDF)})
            doc2 = start2["document_id"]
            call(
                "upload_pdf_chunk",
                {
                    "document_id": doc2,
                    "offset": 0,
                    "data_base64": base64.b64encode(PDF).decode("ascii"),
                    "finalize": True,
                    "sha256": hashlib.sha256(PDF).hexdigest(),
                },
            )
            call("convert_pdf", {"document_id": doc2})
            claimed2 = tight_client.post("/runner/claim", headers=RUNNER).json()
            headers2 = {**RUNNER, "X-Job-Lease": claimed2["lease"]}
            over_buf = io.BytesIO()
            with ZipFile(over_buf, "w") as bundle:
                bundle.writestr("document.md", "x" * (1024**2 + 1))
                bundle.writestr("metadata.json", meta)
            resp2 = tight_client.put(f"/runner/{doc2}/result", headers=headers2, content=over_buf.getvalue())
            self.assertEqual(resp2.status_code, 422, resp2.text)

    def test_end_to_end_via_simulated_litellm_gateway(self):
        import httpx
        from starlette.applications import Starlette
        from starlette.requests import Request
        from starlette.responses import JSONResponse, PlainTextResponse, Response
        from starlette.routing import Route

        tools_dir = str(Path(__file__).resolve().parents[3] / "tools" / "atlas-llm-mcp")
        if tools_dir not in sys.path:
            sys.path.insert(0, tools_dir)
        import local_server
        import marker_client

        internal_token = "a" * 32
        worker_token = "b" * 32
        allowed_virtual_key = "sk-user-marker-allowed"
        guest_virtual_key = "sk-openwebui-guest"

        marker_app = create_app(internal_token, worker_token, self.settings)
        real_async_client = httpx.AsyncClient

        # Simulated LiteLLM gateway: authenticates virtual keys, enforces marker access group,
        # swaps credentials to internal MARKER_MCP_TOKEN, and prefixes tool names with `marker-`.
        async def gateway_mcp(request: Request):
            auth = request.headers.get("authorization", "")
            if auth == f"Bearer {guest_virtual_key}":
                return JSONResponse({"detail": "Key lacks 'marker' MCP access group."}, status_code=403)
            if auth != f"Bearer {allowed_virtual_key}":
                return PlainTextResponse("Unauthorized", status_code=401)

            raw_body = await request.body()
            payload = json.loads(raw_body) if raw_body else None
            method = payload.get("method") if isinstance(payload, dict) else None
            if method == "tools/call":
                params = payload.get("params") or {}
                name = str(params.get("name", ""))
                if name.startswith("marker-"):
                    params["name"] = name.removeprefix("marker-")
                raw_body = json.dumps(payload).encode("utf-8")

            fwd_headers = {
                "Authorization": f"Bearer {internal_token}",
                "Accept": request.headers.get("accept", "application/json, text/event-stream"),
                "Content-Type": request.headers.get("content-type", "application/json"),
            }
            if "mcp-protocol-version" in request.headers:
                fwd_headers["MCP-Protocol-Version"] = request.headers["mcp-protocol-version"]

            async with real_async_client(transport=httpx.ASGITransport(app=marker_app)) as upstream:
                fwd = await upstream.request(
                    request.method,
                    "http://marker-mcp:8766/mcp",
                    headers=fwd_headers,
                    content=raw_body,
                )
            content = fwd.content
            if method == "tools/list" and fwd.status_code == 200:
                data = fwd.json()
                for tool in data.get("result", {}).get("tools", []):
                    tool["name"] = f"marker-{tool['name']}"
                content = json.dumps(data).encode("utf-8")
            return Response(
                content=content,
                status_code=fwd.status_code,
                media_type=fwd.headers.get("content-type"),
            )

        gateway_app = Starlette(routes=[Route("/marker/mcp", gateway_mcp, methods=["POST", "GET", "DELETE"])])

        async def scenario():
            async with marker_app.router.lifespan_context(marker_app):
                # Advertise runner capabilities first.
                async with real_async_client(transport=httpx.ASGITransport(app=marker_app)) as runner_http:
                    runner_ready = asyncio.Event()
                    runner_done = asyncio.Event()

                    async def fake_runner():
                        claim_task = asyncio.create_task(
                            runner_http.post(
                                "http://marker-mcp:8766/runner/claim",
                                headers={
                                    "Authorization": f"Bearer {worker_token}",
                                    "X-Marker-Version": "2.2.1",
                                    "X-Marker-Modes": "vllm,balanced,fast,no_ocr,auto,indra,surya,accurate",
                                },
                            )
                        )
                        await asyncio.sleep(0.05)
                        runner_ready.set()
                        claimed = (await claim_task).json()
                        lease_headers = {
                            "Authorization": f"Bearer {worker_token}",
                            "X-Job-Lease": claimed["lease"],
                        }
                        pdf_resp = await runner_http.get(
                            f"http://marker-mcp:8766/runner/{claimed['id']}/pdf",
                            headers=lease_headers,
                        )
                        self.assertEqual(pdf_resp.status_code, 200)
                        self.assertEqual(pdf_resp.content, PDF)
                        put_resp = await runner_http.put(
                            f"http://marker-mcp:8766/runner/{claimed['id']}/result",
                            headers=lease_headers,
                            content=result_zip(),
                        )
                        self.assertEqual(put_resp.status_code, 204)
                        runner_done.set()

                    runner_task = asyncio.create_task(fake_runner())
                    await runner_ready.wait()

                    def routed_http_client(self_client, *, timeout=120.0):
                        return real_async_client(
                            headers={"Authorization": f"Bearer {self_client.token}"},
                            timeout=httpx.Timeout(timeout, connect=30.0),
                            trust_env=False,
                            transport=httpx.ASGITransport(app=gateway_app),
                        )

                    with tempfile.TemporaryDirectory() as ws_tmp:
                        ws = Path(ws_tmp).resolve()
                        (ws / "scan.pdf").write_bytes(PDF)

                        # 1. Guest key without 'marker' access group -> 403
                        guest_client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", guest_virtual_key)
                        with patch.object(marker_client.MarkerClient, "_http_client", routed_http_client):
                            with self.assertRaisesRegex(ValueError, r"403.*marker"):
                                await guest_client.convert_pdf(pdf_path=ws / "scan.pdf", mode="vllm")

                        # 2. Invalid key -> 401
                        bad_client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", "sk-invalid")
                        with patch.object(marker_client.MarkerClient, "_http_client", routed_http_client):
                            with self.assertRaisesRegex(ValueError, r"401"):
                                await bad_client.convert_pdf(pdf_path=ws / "scan.pdf", mode="vllm")

                        # 3. Authorized virtual key -> full multi-chunk upload + convert + multi-chunk download
                        user_client = marker_client.MarkerClient("https://aigateway.jaewook.dev/marker/mcp", allowed_virtual_key)
                        with patch.object(marker_client.MarkerClient, "_http_client", routed_http_client), patch(
                            "server.CHUNK_BYTES", 64
                        ), patch("marker_client.DEFAULT_CHUNK_BYTES", 64), patch.object(
                            local_server.MarkerClient, "from_environment", return_value=user_client
                        ):
                            saved = await local_server.convert_pdf("scan.pdf", workspace=str(ws), mode="vllm")
                        await runner_task
                        self.assertTrue(runner_done.is_set())
                        self.assertEqual(saved["status"], "ready")
                        self.assertEqual(saved["mode"], "vllm")
                        md_path = Path(saved["output_path"])
                        self.assertEqual(md_path.read_text(encoding="utf-8"), "![figure](images/figure.jpg)")
                        self.assertEqual((md_path.parent / "images" / "figure.jpg").read_bytes(), b"image")

        asyncio.run(scenario())

