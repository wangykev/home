"""Run the updater's real activation path on disposable host-native builds."""

from pathlib import Path
import tempfile
import unittest

from release import build, seal, verify
from updater import activate, prepare_voice, VersionMismatch


class UpdateTest(unittest.TestCase):
    def test_upgrade_and_rollback(self):
        with tempfile.TemporaryDirectory(prefix="venus-") as tmp:
            root = Path(tmp).resolve()
            current = root / "current"

            def stage(name, reported):
                dest = root / name
                build(dest, reported, "native-test")
                pin = seal(dest, "0" * 40, name, "native-test")
                verify(dest, pin, "0" * 40, name, "native-test")
                prepare_voice(dest)
                return dest

            first = stage("v1", "v1")
            activate(current, first, "v1")
            second = stage("v2", "v2")
            activate(current, second, "v2")
            self.assertEqual(current.readlink(), second)
            bad = stage("v3", "wrong")
            with self.assertRaises(VersionMismatch):
                activate(current, bad, "v3")
            self.assertEqual(current.readlink(), second)


if __name__ == "__main__":
    unittest.main()
