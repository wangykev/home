"""Offline fixtures for selection, authenticity failures and Pi-only guards."""

import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import updater
from release import package, seal


def release(tag="venus-v0.1.10"):
    return dict(tag_name=tag, target_commitish="a" * 40, draft=False, prerelease=False)


class UpdaterTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.dest = self.root / "candidate"
        self.dest.mkdir()

    def test_public_stable_venus_only(self):
        rows = [release("other-v1.0.0"), release("venus-v0.1.9"), release(),
                dict(release("venus-v0.2.0"), draft=True),
                dict(release("venus-v1.0.0"), prerelease=True)]
        with patch.object(updater, "fetch", return_value=json.dumps(rows)):
            self.assertEqual(updater.latest(), release())

    def test_authentication_before_unpack(self):
        data = b"fake archive"
        name = "venus-v0.1.10-linux-arm64.tar.gz"
        sums = f"{hashlib.sha256(data).hexdigest()}  {name}\n".encode()
        with patch.object(updater, "fetch", side_effect=[data, b"wrong"]):
            with self.assertRaisesRegex(ValueError, "SHA256SUMS"):
                updater.verify_download(release(), self.root)
        with patch.object(updater, "fetch", side_effect=[
            data, sums, '{"attestations":[{"bundle":{}}]}'
        ]), patch.object(subprocess, "run", side_effect=subprocess.CalledProcessError(1, "gh")) as gh:
            with self.assertRaises(subprocess.CalledProcessError):
                updater.verify_download(release(), self.root)
            command = gh.call_args.args[0]
            for option, value in [("--repo", "wangykev/home"),
                                  ("--signer-workflow", "wangykev/home/.github/workflows/venus.yml"),
                                  ("--source-ref", "refs/heads/main"), ("--source-digest", "a" * 40)]:
                self.assertEqual(command[command.index(option) + 1], value)
            self.assertIn("--deny-self-hosted-runners", command)

    def test_unsafe_archives(self):
        for kind in ("../escape", "link", "duplicate", "missing"):
            with self.subTest(kind=kind):
                dest = self.dest / ("traversal" if kind.startswith(".") else kind)
                dest.mkdir()
                path = self.root / "bad.tar.gz"
                with tarfile.open(path, "w:gz") as tar:
                    member = tarfile.TarInfo(kind if kind.startswith(".") else "venus-core")
                    if kind == "link":
                        member.type = tarfile.SYMTYPE
                        member.linkname = "../escape"
                    tar.addfile(member, io.BytesIO())
                    if kind == "duplicate":
                        tar.addfile(member, io.BytesIO())
                with self.assertRaises(ValueError):
                    updater.unpack(path, dest, release())
        self.assertFalse((self.root / "escape").exists())

    def test_install_and_rejection(self):
        # An inert ELF header tests the Pi path without executing ARM code.
        src = self.root / "source"
        (src / "voice").mkdir(parents=True)
        for name in updater.FILES:
            (src / name).write_bytes(b"fixture")
        (src / "venus-core").write_bytes(b"\x7fELF\x02\x01" + bytes(12) + b"\xb7\x00")
        tag = release()["tag_name"]
        seal(src, "a" * 40, tag, "linux-arm64")
        archive = package(src, tag)
        (self.root / "releases").mkdir()
        current = self.root / "current"
        with patch.object(updater, "latest", return_value=release()) as latest, \
             patch.object(updater, "verify_download", return_value=archive) as download, \
             patch.object(updater, "prepare_voice"), patch.object(updater, "probe") as probe:
            updater.update(self.root, False)
            before = current.readlink()
            updater.update(self.root, False)
            download.assert_called_once()
            probe.side_effect = [None, updater.VersionMismatch(), None, None]
            updater.update(self.root, True)
            self.assertEqual(current.readlink(), before)
            for bad in (release("venus-v0.1.9"), dict(release(), target_commitish="b" * 40)):
                latest.return_value = bad
                with self.assertRaises(ValueError):
                    updater.update(self.root, False)
                self.assertEqual(current.readlink(), before)
        (before / "voice/main.py").write_bytes(b"modified")
        with self.assertRaisesRegex(ValueError, "hash mismatch"):
            updater.installed(self.root)

    def test_first_probe_failure_leaves_no_current(self):
        current = self.root / "current"
        with patch.object(updater, "probe", side_effect=RuntimeError()):
            with self.assertRaises(RuntimeError):
                updater.activate(current, self.dest, "venus-v0.1.10")
        self.assertFalse(current.is_symlink())

    def test_wrong_volume_and_unrelated_directory(self):
        root = self.root / "update.12345678"
        root.mkdir(mode=0o700)
        (root / "unrelated").touch()
        with patch.dict(updater.os.environ, VENUS_STORAGE_LABEL="test-store"), \
             patch.object(updater.sys, "platform", "linux"), \
             patch.object(updater.platform, "machine", return_value="aarch64"), \
             patch.object(subprocess, "check_output", side_effect=["wrong", "test-store"]):
            for message in ("volume", "unrelated"):
                with self.assertRaisesRegex(ValueError, message):
                    updater.isolated_update(root, False)
        self.assertEqual(list(root.iterdir()), [root / "unrelated"])


if __name__ == "__main__":
    unittest.main()
