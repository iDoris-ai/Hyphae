"""Tests for check_component_lock.py, the Python mirror of Agent24's lock.rs validation."""

from __future__ import annotations

import contextlib
import copy
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_component_lock as chk  # noqa: E402

SERVE_RUN = {"form": "resident", "args": ["serve", "--port", "{port}", "--data-dir", "{data_dir}", "--launch-secret-stdin"],
             "secret": "stdin", "ready_http_path": "/health"}

# lock.rs TEST_LOCK (origin/ab/ui), verbatim: the checker must accept what Agent24's own parser accepts.
AGENT24_TEST_LOCK = """{
  "schema": 2, "id": "demo", "version": "v1.2.3",
  "source": { "repo": "https://github.com/example/demo", "commit": "0123456789abcdef0123456789abcdef01234567" },
  "contract": { "name": "demo-http", "major": 1, "min_minor": 1, "tested": "1.2.0" },
  "release_url_base": "https://github.com/example/demo/releases/download",
  "assets": { "darwin-arm64": { "name": "demo-v1.2.3-darwin-arm64.tar.gz",
      "sha256": "ab46e0180090ef5143b8fb6ea98b0333f2ef9c3a137bab2dc3cf7307960476d5",
      "files": ["demo", "config/a.yaml"], "executables": ["demo"] } },
  "signing": { "macos_team_id": "HYAP444FN9", "notarized": true },
  "provides": [ { "id": "demo-cap", "name": { "zh": "演示", "en": "Demo", "th": "สาธิต" },
      "summary": { "zh": "演示能力", "en": "A demo capability", "th": "สาธิต" }, "tools": ["demo.run"] } ],
  "requires": { "kernel": ["events"], "operations": [] }, "assurance": []
}"""


class LockCheckerTests(unittest.TestCase):
    def setUp(self) -> None:
        self.good = {
            "schema": 2, "id": "hyphae", "version": "v1.0.0",
            "source": {"repo": "https://github.com/iDoris-ai/Hyphae", "commit": "a" * 40},
            "contract": {"name": "hyphae", "major": 2, "min_minor": 0, "tested": "2.0"},
            "assets": {"darwin-arm64": {"name": "x.tar.gz", "url": "https://github.com/iDoris-ai/Hyphae/releases/download/v1.0.0/x.tar.gz",
                                        "bytes": 10, "sha256": "b" * 64, "files": ["hyphae"], "executables": ["hyphae"]}},
            "signing": {"macos_team_id": "HYAP444FN9", "notarized": True},
            "run": copy.deepcopy(SERVE_RUN), "stop_grace_ms": 8000, "start": "background",
            "provides": [{"id": "message-in"}], "requires": {"kernel": [], "operations": []},
        }

    def test_accepts_good_and_agent24_samples(self) -> None:
        chk.validate(self.good)
        chk.validate(json.loads(AGENT24_TEST_LOCK))
        chk.validate(json.loads((Path(__file__).with_name("fixtures") / "hyphae.lock.v0.30.0.json").read_text()))
        self.good["run"]["env"] = {"HYPHAE_LOG": "{data_dir}/log"}
        chk.validate(self.good)

    def test_cli_refuses_duplicate_fields(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "lock.json"
            path.write_text(json.dumps(self.good)[:-1] + ', "schema": 2}')
            with contextlib.redirect_stderr(io.StringIO()) as err:
                self.assertEqual(chk.main([str(path)]), 1)
            self.assertIn("duplicate field", err.getvalue())
            path.write_text(json.dumps(self.good))
            with contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(chk.main([str(path)]), 0)

    def test_rejections(self) -> None:
        cases = {
            "reserved env name": lambda l: l["run"].__setitem__("env", {"dyld_insert_libraries": "x"}),
            "env template": lambda l: l["run"].__setitem__("env", {"X": "{content_files}"}),
            "too many env": lambda l: l["run"].__setitem__("env", {f"V{i}": "" for i in range(33)}),
            "port out of range": lambda l: l["assets"]["darwin-arm64"].__setitem__("url", "https://github.com:70000/x"),
            "u64 overflow version": lambda l: l.__setitem__("version", "v18446744073709551616.0.0"),
            "unknown top field": lambda l: l.__setitem__("extra", 1),
            "pre-release version": lambda l: l.__setitem__("version", "v1.0.0-serve.1"),
            "unknown template": lambda l: l["run"]["args"].append("{secret}"),
            "content_files not whole": lambda l: l["run"]["args"].append("x{content_files}"),
            "null option": lambda l: l.__setitem__("ui", None),
            "exe not in files": lambda l: l["assets"]["darwin-arm64"].__setitem__("executables", ["other"]),
            "archive too big": lambda l: l["assets"]["darwin-arm64"].__setitem__("bytes", chk.MAX_ARCHIVE_BYTES + 1),
            "url without bytes": lambda l: l["assets"]["darwin-arm64"].pop("bytes"),
            "darwin unsigned section missing": lambda l: l.pop("signing"),
            "bad secret": lambda l: l["run"].__setitem__("secret", "env"),
            "bad start": lambda l: l.__setitem__("start", "eager"),
            "contract major mismatch": lambda l: l["contract"].__setitem__("tested", "1.0"),
            "unsafe file": lambda l: l["assets"]["darwin-arm64"].__setitem__("files", ["../hyphae"]),
            "bool as int": lambda l: l.__setitem__("stop_grace_ms", True),
            "bad provides id": lambda l: l["provides"].append({"id": "x"}),
            "no url, no base": lambda l: l["assets"]["darwin-arm64"].pop("url"),
            "dot segment in base": lambda l: l.__setitem__("release_url_base", "https://github.com/iDoris-ai/Hyphae/releases/download/../x"),
        }
        for name, mutate in cases.items():
            with self.subTest(name):
                lock = copy.deepcopy(self.good)
                mutate(lock)
                with self.assertRaises(chk.LockInvalid):
                    chk.validate(lock)


if __name__ == "__main__":
    unittest.main()
