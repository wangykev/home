"""Exercise local updates on disposable native builds, never installed services."""

from http.client import HTTPConnection
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import unittest

from release import build, seal, verify

COMMIT = "0" * 40  # Synthetic revision for the rehearsal.
TARGET = "native-test"


def probe(current, version):
    # Voice has no handshake yet. Only run the offline entry point.
    subprocess.run([sys.executable, "-I", "-B", current / "voice/main.py"],
                   check=True, timeout=5, stdout=subprocess.DEVNULL)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    env = dict(os.environ, VENUS_LISTEN_ADDR=f"127.0.0.1:{port}")
    with subprocess.Popen([current / "venus-core"], cwd=current, env=env) as core:
        try:
            deadline = time.monotonic() + 5
            while core.poll() is None and time.monotonic() < deadline:
                client = HTTPConnection("127.0.0.1", port, timeout=2)
                try:
                    client.request("GET", "/health")
                    response = client.getresponse()
                    health = json.load(response)
                except ConnectionRefusedError:
                    time.sleep(0.05)
                    continue
                finally:
                    client.close()
                if response.status != 200 or health != {"status": "ok", "version": version}:
                    raise RuntimeError("unexpected Core health or version")
                return
            raise RuntimeError("Core failed to start")
        finally:
            core.terminate()


def switch(current, destination):
    # Both links live on the same filesystem, so the rename is atomic.
    pending = current.with_name("pending")
    pending.symlink_to(destination)
    pending.replace(current)


def update(current, candidate, pin):
    verify(candidate, pin, COMMIT, candidate.name, TARGET)
    previous = current.readlink()
    switch(current, candidate)
    try:
        probe(current, candidate.name)
    except Exception:
        switch(current, previous)
        probe(current, previous.name)
        raise


class UpdateTest(unittest.TestCase):
    def test_upgrade_and_rollback(self):
        with tempfile.TemporaryDirectory(prefix="venus-") as tmp:
            root = Path(tmp)
            current = root / "current"
            first, second, bad = (root / name for name in ("v1", "v2", "v3"))

            # Stage the baseline by hand, then let the update checks switch to v2.
            build(first, "v1", TARGET)
            first_pin = seal(first, COMMIT, "v1", TARGET)
            verify(first, first_pin, COMMIT, "v1", TARGET)
            switch(current, first)
            probe(current, "v1")

            build(second, "v2", TARGET)
            pin = seal(second, COMMIT, "v2", TARGET)
            update(current, second, pin)
            self.assertEqual(current.readlink(), second)

            # All bytes match the sealed bundle, but Core reports the wrong version.
            build(bad, "wrong", TARGET)
            bad_pin = seal(bad, COMMIT, "v3", TARGET)
            with self.assertRaisesRegex(RuntimeError, "unexpected Core health"):
                update(current, bad, bad_pin)
            self.assertEqual(current.readlink(), second)
            verify(second, pin, COMMIT, "v2", TARGET)

            # A modified bundle must fail before switching or starting any process.
            (bad / "voice/main.py").write_text("raise SystemExit(1)")
            with self.assertRaisesRegex(ValueError, "verification failed"):
                update(current, bad, bad_pin)
            self.assertEqual(current.readlink(), second)


if __name__ == "__main__":
    unittest.main()
