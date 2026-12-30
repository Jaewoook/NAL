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
        client.delete_document.assert_not_awaited()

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
