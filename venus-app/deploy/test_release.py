"""Check the release archive without executing or extracting its contents."""

import argparse
import hashlib
import json
from pathlib import Path
import tarfile
import tempfile
import unittest

from release import package, release_version, seal


class ReleaseTest(unittest.TestCase):
    def test_version(self):
        self.assertEqual(release_version("venus-v0.1.12"), "venus-v0.1.12")
        for value in ("v1.2.3", "venus-v0.1", "../venus-v1.2.3", "venus-v1.2.3 -s"):
            with self.subTest(value=value), self.assertRaises(argparse.ArgumentTypeError):
                release_version(value)

    def test_archive(self):
        version = "venus-v0.1.12"
        commit = "a" * 40
        files = {"venus-core", "voice/main.py", "voice/pyproject.toml", "voice/uv.lock"}
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / "runtime"
            (directory / "voice").mkdir(parents=True)
            for name in files:
                (directory / name).write_text(name)
            seal(directory, commit, version, "linux-arm64")
            (directory / ".env").write_text("excluded")
            archive = package(directory, version)
            self.assertEqual(archive.name, f"{version}-linux-arm64.tar.gz")
            with tarfile.open(archive, "r:gz") as tar:
                self.assertCountEqual(tar.getnames(), files | {"manifest.json"})
                self.assertTrue(all(member.isfile() for member in tar))
                data = json.load(tar.extractfile("manifest.json"))
                self.assertEqual(data["version"], version)
                self.assertEqual(data["commit"], commit)
                self.assertEqual(data["target"], "linux-arm64")
                for name in files:
                    mode = 0o755 if name == "venus-core" else 0o644
                    self.assertEqual(tar.getmember(name).mode, mode)
                    actual = hashlib.sha256(tar.extractfile(name).read()).hexdigest()
                    self.assertEqual(actual, data["sha256"][name])
            with self.assertRaises(FileExistsError):
                package(directory, version)


if __name__ == "__main__":
    unittest.main()
