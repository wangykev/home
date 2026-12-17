"""Run the persistent update phases in a temporary tree without system privileges."""

import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import service
from release import package, seal

DEPLOY = Path(__file__).resolve().parent


class ServiceTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name).resolve()
        self.run = self.root / "run"
        self.run.mkdir()
        (self.root / "releases").mkdir()
        self.current = self.root / "current"
        self.trial = self.run / "candidate"

    def stage(self, n):
        tag = f"venus-v0.1.{n}"
        commit = str(n) * 40
        source = self.root / tag
        (source / "voice").mkdir(parents=True)
        for name in service.u.FILES:
            (source / name).write_text("test")
        (source / "venus-core").write_bytes(b"\x7fELF\x02\x01" + bytes(12) + b"\xb7\x00")
        seal(source, commit, tag, "linux-arm64")
        archive = package(source, tag)
        with patch.object(service.u, "latest", return_value={
            "tag_name": tag, "target_commitish": commit,
        }), patch.object(service.u, "verify_download", return_value=archive), \
             patch.object(service.u, "prepare_voice"):
            service.stage(self.root, self.run)
        self.assertEqual((self.trial / "venus-core").stat().st_mode & 0o777, 0o750)
        return self.trial.readlink()

    @patch.object(service, "health")
    def test_activation_repeat_and_real_upgrade(self, health):
        first = self.stage(1)
        self.assertFalse(self.current.exists())
        service.confirm(self.root, self.run)
        self.assertEqual(self.current.readlink(), first)
        with patch.object(service.u, "latest", return_value={
                "tag_name": "venus-v0.1.1", "target_commitish": "1" * 40,
        }), patch.object(service.u, "verify_download") as download:
            service.stage(self.root, self.run)
            download.assert_not_called()
            self.assertFalse(self.trial.is_symlink())
            service.confirm(self.root, self.run)
        second = self.stage(2)
        self.assertEqual(self.current.readlink(), first)
        service.confirm(self.root, self.run)
        health.assert_called_with("venus-v0.1.2")
        self.assertEqual(self.current.readlink(), second)
        self.assertTrue(first.exists())
        service.recover(self.root, self.run)
        self.assertEqual(list(self.run.iterdir()), [])

    @patch.object(service, "health")
    def test_failure_restores_prior_release(self, health):
        first = self.stage(1)
        service.confirm(self.root, self.run)
        self.stage(2)
        health.side_effect = RuntimeError("trial failed")
        with self.assertRaises(RuntimeError):
            service.confirm(self.root, self.run)
        service.recover(self.root, self.run)
        self.assertEqual(self.current.readlink(), first)
        self.assertFalse(self.trial.is_symlink())
        self.assertTrue((self.run / "restore").exists())
        health.side_effect = None
        service.verify_recovery(self.root, self.run)
        health.assert_called_with("venus-v0.1.1")

    def test_failed_first_start_and_network_failure(self):
        with patch.object(service.u, "latest", side_effect=OSError("offline")):
            with self.assertRaises(OSError):
                service.stage(self.root, self.run)
        service.recover(self.root, self.run)
        self.assertEqual(list(self.run.iterdir()), [])
        self.stage(1)
        service.recover(self.root, self.run)
        self.assertTrue((self.run / "stop").exists())
        self.assertFalse(self.current.is_symlink())

    @patch.dict(service.os.environ, VENUS_LISTEN_ADDR="127.0.0.1:8100")
    @patch.object(service, "HTTPConnection")
    @patch.object(service.time, "sleep")
    def test_health_requires_stable_service_pid_and_correct_version(self, sleep, http):
        response = http.return_value.getresponse.return_value
        response.status = 200
        response.read.return_value = json.dumps({"status": "ok", "version": "v1"})
        with patch.object(service, "core_pid", side_effect=[1, 2, 2]) as pid:
            service.health("v1")
            self.assertEqual(pid.call_count, 3)
        with patch.object(service, "core_pid", return_value=1):
            with self.assertRaisesRegex(ValueError, "unexpected Core"):
                service.health("v2")

    @unittest.skipUnless(shutil.which("systemd-analyze"), "systemd-analyze needs Linux")
    def test_units(self):
        paths = []
        for src in (DEPLOY / "systemd").glob("venus-*"):
            dest = self.root / src.name
            dest.write_text(src.read_text().replace("@MOUNT@", "/mnt/test")
                            .replace("@ROOT@", "/mnt/test/venus-app").replace("@LABEL@", "Test"))
            paths.append(dest)
        self.assertEqual(len(paths), 4)
        subprocess.run(["systemd-analyze", "verify", *paths], check=True)


if __name__ == "__main__":
    unittest.main()
