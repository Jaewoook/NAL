import asyncio
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from urllib.parse import quote
from unittest.mock import patch
from zipfile import ZipFile

from starlette.exceptions import HTTPException
from starlette.testclient import TestClient

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from jobs import Queue, Settings
from server import Storage, create_app

CLIENT = {"Authorization": "Bearer " + "a" * 32}
RUNNER = {"Authorization": "Bearer " + "b" * 32}
PDF = b"%PDF-1.7\npayload"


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

    def upload(self, name="scan.pdf"):
        headers = {**CLIENT, "Content-Type": "application/pdf", "X-PDF-Name": quote(name)}
        response = self.client.post("/documents", headers=headers, content=PDF)
        self.assertEqual(response.status_code, 201, response.text)
        return response.json()["document_id"]

    def convert(self, doc, **kwargs):
        response = self.client.post("/mcp", headers={**CLIENT, "Accept": "application/json, text/event-stream"},
                                    json={"jsonrpc": "2.0", "method": "tools/call", "id": 1,
                                          "params": {"name": "convert_pdf", "arguments": {"document_id": doc, **kwargs}}})
        self.assertEqual(response.status_code, 200, response.text)
        return response.json()["result"]["structuredContent"]

    def claim(self):
        return self.client.post("/runner/claim", headers=RUNNER).json()

    def test_bundle_and_roles(self):
        self.assertEqual(self.client.post("/runner/claim", headers=CLIENT).status_code, 401)
        self.assertEqual(self.client.post("/documents", headers=RUNNER).status_code, 401)
        self.assertEqual(self.client.post("/documents", headers={**CLIENT, "Content-Type": "application/pdf"},
                                          content=bytes(1024**2 + 1)).status_code, 413)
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
        for _ in range(2):
            response = self.client.get(f"/documents/{doc}/bundle", headers=CLIENT)
            with ZipFile(io.BytesIO(response.content)) as archive:
                self.assertEqual(archive.read(folder.name + "/images/figure.jpg"), b"image")
        recovered = Queue(self.settings)
        self.assertEqual(recovered.jobs[doc].status, "ready")
        recovered.jobs[doc].updated -= 86401
        recovered.expire()
        self.assertFalse(folder.exists())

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
        route = "/documents/capabilities"
        self.assertEqual(self.client.get(route, headers=CLIENT).status_code, 503)
        doc = self.upload()
        self.convert(doc, mode="balanced")
        headers = {**RUNNER, "X-Marker-Version": "2.1.0", "X-Marker-Modes": "balanced,fast"}
        claim = self.client.post("/runner/claim", headers=headers).json()
        self.assertEqual((claim["heartbeat_seconds"], claim["lease_seconds"], claim["timeout_seconds"]),
                         (30, 120, 21600))
        info = self.client.get(route, headers=CLIENT).json()
        self.assertEqual(info["modes"], ["balanced", "fast"])
        self.assertEqual(info["default_mode"], "vllm")
        headers = {**CLIENT, "Content-Type": "application/pdf", "X-Marker-Mode": "vllm"}
        self.assertEqual(self.client.post("/documents", headers=headers, content=PDF).status_code, 422)
        headers["X-Marker-Mode"] = "fast"
        doc = self.client.post("/documents", headers=headers, content=PDF).json()["document_id"]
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
        with patch.dict("os.environ", {"MARKER_STORAGE_PATH": str(self.root), "MARKER_STORAGE_QUOTA_GIB":"1",
                                       "MARKER_MIN_FREE_SPACE_GIB":"0", "MARKER_LEASE_SECONDS":"180"}):
            settings = Settings.from_env()
        self.assertEqual(settings.lease_seconds, 180)
        storage = Storage(Queue(settings))

        async def run():
            async with storage.reserve(800 * 1024**2):
                with self.assertRaises(HTTPException) as error:
                    async with storage.reserve(300 * 1024**2):
                        self.fail("overcommitted quota")
                self.assertEqual(error.exception.status_code, 507)
            self.assertEqual(storage.reserved, 0)

        with patch("server.shutil.disk_usage") as usage:
            usage.return_value.free = 2 * 1024**3
            asyncio.run(run())
            usage.return_value.free = 1
            r = self.client.post("/documents", headers={**CLIENT, "Content-Type": "application/pdf"}, content=PDF)
            self.assertEqual(r.status_code, 507)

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
            self.assertEqual(self.client.get(f"/documents/{doc}/bundle", headers=CLIENT).status_code, 507)
        self.assertEqual(self.client.get(f"/documents/{doc}/bundle", headers=CLIENT).status_code, 200)
