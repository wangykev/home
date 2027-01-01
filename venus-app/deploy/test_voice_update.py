"""Install, update and roll back Voice in a temporary home. No network, mic or systemd."""

import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import release
import voice_update as v


class VoiceUpdate(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.root = self.home / "venus-voice"
        self.unit = self.home / ".config/systemd/user" / v.UNIT
        (self.home / ".venus").mkdir()
        (self.home / ".venus/voice.env").write_text("VENUS_VOICE_TOKEN=x\n")
        self.old = self.home / "dev/handsfree.x"
        for name in ("warm", "voice/models/hey_venus.json", "voice/voice.local.yaml", "../build/whisper/model.bin"):
            path = self.old / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(name)
        self.restarts = []
        self.broken = False

        def restart():
            self.restarts.append((self.root / "current").resolve())
            if self.broken:
                self.broken = False
                raise RuntimeError("did not stay up")

        for target, name, new in ((v.Path, "home", lambda: self.home), (v, "restart", restart),
                                  (v, "download", self.download), (v.subprocess, "run", self.run_tool),
                                  (v, "systemctl", lambda *a: "")):
            p = patch.object(target, name, new)
            p.start()
            self.addCleanup(p.stop)

    def download(self, tag, tmp):
        return release.package_voice(tmp, tag, "a" * 40)

    def run_tool(self, command, **kwargs):
        self.assertIn(command[0] if command[0] == "uv" else Path(command[0]).name, ("uv", "python"))

    def version(self):
        return json.loads((self.root / "current/manifest.json").read_text())["version"]

    def test_install_update_and_rollback(self):
        with self.assertRaisesRegex(ValueError, "First time"):
            v.install(self.root, "venus-v0.1.1")
        v.install(self.root, "venus-v0.1.1", self.old)
        first = (self.root / "current").resolve()
        self.assertEqual(self.version(), "venus-v0.1.1")
        # Everything session.py opens by relative path.
        for name in ("warm", "voice/models/hey_venus.json", "voice/voice.local.yaml", "../build/whisper/model.bin"):
            self.assertEqual((first / name).read_text(), name)
        self.assertIn(f"WorkingDirectory={self.root}/current", self.unit.read_text())

        v.install(self.root, "venus-v0.1.1")
        self.assertEqual(len(self.restarts), 1)
        self.broken = True
        with self.assertRaisesRegex(RuntimeError, "stay up"):
            v.install(self.root, "venus-v0.1.2")
        self.assertEqual(((self.root / "current").resolve(), self.restarts[-1]), (first, first))
        v.install(self.root, "venus-v0.1.2")
        self.assertEqual(self.version(), "venus-v0.1.2")

    def test_smart_turn_is_shared_between_versions(self):
        v.install(self.root, "venus-v0.1.1", self.old)
        # What get-turn.sh adds, run from the first version.
        for name in ("../build/turn/venv/bin/python", "voice/models/smart-turn-v3.2-cpu.onnx"):
            path = self.root / "current" / name if name.startswith("voice") else (self.root / "current").resolve() / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("x")
        v.install(self.root, "venus-v0.1.2")
        voice = (self.root / "current").resolve() / "voice"
        spec = importlib.util.spec_from_file_location("pause", voice / "pause.py")
        pause = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(pause)
        self.assertEqual(pause.command()[-1], str(voice / "serve.py"))
        self.assertTrue((voice / "detect.py").exists() and (voice / "get-turn.sh").exists())

    def test_failed_first_install_restores_the_old_service(self):
        self.unit.parent.mkdir(parents=True)
        self.unit.write_text("old")
        self.broken = True
        with self.assertRaises(RuntimeError):
            v.install(self.root, "venus-v0.1.1", self.old)
        self.assertEqual(self.unit.read_text(), "old")
        self.assertFalse((self.root / "current").is_symlink())

    def test_refuses_unexpected_files(self):
        import io
        import tarfile
        for name in ("../evil", "voice/../evil", "/evil", "voice/.venv", "other/x"):
            archive = self.home / "bad.tar.gz"
            with tarfile.open(archive, "w:gz") as tar:
                member = tarfile.TarInfo(name)
                member.size = 1
                tar.addfile(member, io.BytesIO(b"x"))
            with tempfile.TemporaryDirectory() as tmp, self.assertRaises(ValueError):
                v.unpack(archive, Path(tmp), "venus-v0.1.1")


class VoiceBundle(unittest.TestCase):
    def test_bundle_has_every_module_voice_imports(self):
        """Run the packaged program, away from the checkout, in the test environment if there is one."""
        python = release.APP / "voice/.venv/bin/python"
        if not python.exists():
            self.skipTest("needs voice/.venv")
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            archive = release.package_voice(tmp, "venus-v0.1.1", "a" * 40)
            v.unpack(archive, tmp / "out", "venus-v0.1.1")
            for code in ("import session, benchmark.handsfree, ring, playback", "import update"):
                env = dict(os.environ, PYTHONPATH=str(release.APP / "deploy"))
                subprocess.run([python, "-B", "-c", code], cwd=tmp / "out/voice", env=env, check=True, timeout=30)


if __name__ == "__main__":
    unittest.main()
