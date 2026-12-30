"""Tests for the `hyphae serve` packaging: deterministic archive, schema-2 resident lock, lock checker."""

from __future__ import annotations

import contextlib
import copy
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import build_release_artifacts as build  # noqa: E402
import check_component_lock as chk  # noqa: E402
import finalize_signed_release as fin  # noqa: E402
import test_finalize_signed_release as base  # noqa: E402

SERVE_TAG = "v9.9.9"



class ArchiveDeterminismTests(unittest.TestCase):
    def test_same_bytes_regardless_of_input_metadata(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            d = Path(temp)
            binary = d / "bin"
            binary.write_bytes(b"\xcf\xfa\xed\xfe" + os.urandom(4096))
            build.write_tar_gz(d / "a.tar.gz", {"hyphae": binary}, executables=("hyphae",))
            binary.chmod(0o600)
            os.utime(binary, (1, 1))
            build.write_tar_gz(d / "b.tar.gz", {"hyphae": binary}, executables=("hyphae",))
            self.assertEqual((d / "a.tar.gz").read_bytes(), (d / "b.tar.gz").read_bytes())
            raw = (d / "a.tar.gz").read_bytes()
            self.assertEqual(raw[4:8], b"\0\0\0\0")  # gzip header mtime
            self.assertEqual(gzip.decompress(raw)[-1024:], b"\0" * 1024)  # zero-only tar trailer
            with tarfile.open(d / "a.tar.gz") as archive:
                (member,) = archive.getmembers()
                self.assertEqual((member.name, member.mode, member.mtime, member.uid, member.gid, member.uname, member.gname),
                                 ("hyphae", 0o755, 0, 0, 0, "", ""))
                self.assertTrue(member.isreg())
                self.assertEqual(member.pax_headers, {})


class ServeFinalizeTests(unittest.TestCase):
    setUp, tearDown, run_main, read, assert_no_output = (
        base.FinalizeTests.setUp, base.FinalizeTests.tearDown, base.FinalizeTests.run_main,
        base.FinalizeTests.read, base.FinalizeTests.assert_no_output)

    def make_unsigned(self) -> None:
        saved, base.TAG = base.TAG, SERVE_TAG
        try:
            base.FinalizeTests.make_unsigned(self)
        finally:
            base.TAG = saved

    def test_serve_lock_exact(self) -> None:
        code, err = self.run_main(None, "--serve")
        self.assertEqual(code, 0, err)
        archive = self.out / fin.SERVE_ARCHIVE
        lock = self.read("hyphae.lock.json")
        self.assertEqual(lock, {
            "schema": 2, "id": "hyphae", "version": SERVE_TAG,
            "source": {"repo": "https://github.com/iDoris-ai/Hyphae", "commit": self.commit},
            "contract": {"name": "hyphae", "major": 2, "min_minor": 1, "tested": "2.1"},
            "assets": {"darwin-arm64": {
                "name": "hyphae-serve-darwin-arm64.tar.gz",
                "url": f"https://github.com/iDoris-ai/Hyphae/releases/download/{SERVE_TAG}/hyphae-serve-darwin-arm64.tar.gz",
                "bytes": archive.stat().st_size, "sha256": build.sha256_file(archive),
                "files": ["hyphae"], "executables": ["hyphae"]}},
            "signing": {"macos_team_id": "HYAP444FN9", "notarized": True},
            "run": {"form": "resident", "args": ["serve", "--port", "{port}", "--data-dir", "{data_dir}", "--launch-secret-stdin"],
                    "secret": "stdin", "ready_http_path": "/health"},
            "stop_grace_ms": 8000, "start": "background",
            "provides": [{"id": i} for i in ("message-in", "nostr-dm", "nostr-friend", "nostr-group", "nostr-identity", "nostr-relay")],
            "requires": {"kernel": ["events"], "operations": []}, "assurance": [],
        })
        chk.validate(lock)
        with tarfile.open(archive) as tar:
            self.assertEqual(tar.getnames(), ["hyphae"])
            self.assertEqual(tar.extractfile("hyphae").read(), base.MACHO)
        sums = (self.out / "SHA256SUMS").read_text()
        self.assertIn(f"{lock['assets']['darwin-arm64']['sha256']}  {fin.SERVE_ARCHIVE}\n", sums)
        self.assertIn(fin.SERVE_ARCHIVE, self.read("artifact-manifest.json")["intended_urls"]["assets"])
        # re-running gives the identical archive
        first = archive.read_bytes()
        self.out = self.base / "final2"
        self.assertEqual(self.run_main(None, "--serve")[0], 0)
        self.assertEqual((self.out / fin.SERVE_ARCHIVE).read_bytes(), first)

    def test_without_serve_flag_no_serve_archive(self) -> None:
        self.assertEqual(self.run_main()[0], 0)
        self.assertFalse((self.out / fin.SERVE_ARCHIVE).exists())
        self.assertEqual(self.read("hyphae.lock.json")["contract"]["name"], "hyphae-cli")

    def test_serve_refuses_prerelease_tag(self) -> None:
        for name in os.listdir(self.unsigned):
            os.unlink(self.unsigned / name)
        os.rmdir(self.unsigned)
        base.FinalizeTests.make_unsigned(self)  # base.TAG is a pre-release ("v9.9.9-test")
        code, err = self.run_main(None, "--serve")
        self.assertIn("plain vX.Y.Z", err)
        self.assert_no_output(code)

    def test_serve_constants_match_go(self) -> None:
        serve_go = (Path(__file__).resolve().parents[1] / "internal" / "serve" / "serve.go").read_text()
        self.assertEqual(re.search(r'HTTPContractVersion\s*=\s*"([^"]+)"', serve_go).group(1), fin.SERVE_CONTRACT_TESTED)
        for flag in ("port", "launch-secret-stdin"):
            self.assertIn(f'Name: "{flag}"', serve_go)

    def test_consistency_check_validates_serve_lock(self) -> None:
        self.assertEqual(self.run_main(None, "--serve")[0], 0)
        lock = self.read("hyphae.lock.json")
        lock["run"]["secret"] = "argv"  # assets still match the files; only the lock schema is wrong
        with self.assertRaises(chk.LockInvalid):
            fin.consistency_check(self.out, lock, self.read("artifact-manifest.json"))

    def test_serve_size_limits(self) -> None:
        for name in ("MAX_ARCHIVE_BYTES", "MAX_UNPACKED_BYTES"):
            with self.subTest(name), mock.patch.object(fin, name, 16):
                code, err = self.run_main(None, "--serve")
                self.assertIn("512 MiB packed / 1 GiB unpacked", err)
                self.assert_no_output(code)


class CheckServeArchiveTests(unittest.TestCase):
    def check(self, members: list[tuple[str, bytes, int]], unpacked_limit: int = fin.MAX_UNPACKED_BYTES) -> None:
        manifest = {"platforms": {"darwin-arm64": {"binaries": {"hyphae": {"sha256": hashlib.sha256(base.MACHO).hexdigest()}}}}}
        with tempfile.TemporaryDirectory() as temp, mock.patch.object(fin, "MAX_UNPACKED_BYTES", unpacked_limit):
            path = Path(temp) / fin.SERVE_ARCHIVE
            with tarfile.open(path, "w:gz") as tar:
                for name, data, mode in members:
                    info = tarfile.TarInfo(name)
                    info.size, info.mode = len(data), mode
                    tar.addfile(info, io.BytesIO(data))
            fin.check_serve_archive(path, ["hyphae"], manifest)

    def test_good_archive_passes(self) -> None:
        self.check([("hyphae", base.MACHO, 0o755)])

    def test_bad_archives_rejected(self) -> None:
        for message, members, limit in (
            ("unexpected members", [("hyphae", base.MACHO, 0o755), ("extra", b"x", 0o755)], fin.MAX_UNPACKED_BYTES),
            ("unexpected members", [("hyphae", base.MACHO, 0o644)], fin.MAX_UNPACKED_BYTES),
            ("recorded darwin hyphae", [("hyphae", b"not the signed cli", 0o755)], fin.MAX_UNPACKED_BYTES),
            ("more than 1 GiB", [("hyphae", base.MACHO, 0o755)], 16),
        ):
            with self.subTest(message, members=members), self.assertRaisesRegex(fin.BuildError, message):
                self.check(members, limit)


if __name__ == "__main__":
    unittest.main()
