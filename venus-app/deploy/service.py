"""Unprivileged phases of venus-update.service. Only systemd restarts Core."""

from http.client import HTTPConnection, HTTPException
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

# Isolated Python ignores the script directory. Load only the administrator's
# installed updater beside this file, never code from a downloaded archive.
sys.path.insert(0, str(Path(__file__).resolve().parent))
import updater as u


def core_pid():
    return int(subprocess.check_output(
        ["systemctl", "show", "venus-core.service", "-p", "MainPID", "--value"],
        text=True, timeout=4,
    ))


def health(tag):
    """Check the actual service twice. Never start a substitute process."""
    host, port = os.environ["VENUS_LISTEN_ADDR"].rsplit(":", 1)
    u.require(host == "127.0.0.1", "Core must be on loopback")
    deadline = time.monotonic() + 10
    last_pid = 0
    while time.monotonic() < deadline:
        client = HTTPConnection(host, int(port), timeout=2)
        try:
            pid = core_pid()
            if pid:
                client.request("GET", "/health")
                response = client.getresponse()
                result = json.loads(response.read(4096))
                u.require(response.status == 200 and result["status"] == "ok"
                          and result["version"] == tag, "unexpected Core health or version")
                if pid == last_pid:
                    print(f"Healthy Core {tag}, PID {pid}")
                    return
            last_pid = pid
        except (OSError, HTTPException):
            last_pid = 0
        finally:
            client.close()
        time.sleep(0.5)
    raise RuntimeError(f"Core {tag} did not become healthy")


def stage(root, run):
    old = u.installed(root)
    release = u.latest()
    tag, commit = release["tag_name"], release["target_commitish"]
    if old:
        u.require(u.version(tag) >= u.version(old["version"]), "refusing downgrade")
        if tag == old["version"]:
            u.require(commit == old["commit"], "installed tag changed commit")
            print("Already current. Checking the running service without a restart.")
            return
        health(old["version"])

    u.require(shutil.disk_usage(root).free > 256 * u.MIB, "insufficient release space")
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        archive = u.verify_download(release, Path(tmp))
        candidate = Path(tempfile.mkdtemp(dir=root / "releases", prefix=commit + "-"))
        u.unpack(archive, candidate, release)
    # Prepare the venv at its final path. Only the runtime group can read it.
    u.prepare_voice(candidate)
    u.validate(candidate, tag, commit)
    for name in u.FILES | {"manifest.json"}:
        (candidate / name).chmod(0o750 if name == "venus-core" else 0o640)
    candidate.chmod(0o750)
    print(f"Trying {tag} from {commit}")
    (run / "candidate").symlink_to(candidate)


def confirm(root, run):
    link = run / "candidate"
    if not link.is_symlink():
        health(u.installed(root)["version"])
        return
    path = link.readlink()
    u.require(path.parent == root / "releases" and path.resolve(strict=True) == path,
              "invalid candidate path")
    manifest = json.loads((path / "manifest.json").read_bytes())
    u.validate(path, manifest["version"], manifest["commit"])
    health(manifest["version"])
    # Only the confirmed release survives a reboot. The trial link is in /run.
    u.switch(root / "current", path)
    link.unlink()
    print("Committed", manifest["version"])


def recover(root, run):
    # ExecStopPost also runs on success. No trial means no service action.
    link = run / "candidate"
    if not link.is_symlink():
        return
    current = root / "current"
    committed = current.is_symlink() and current.readlink() == link.readlink()
    link.unlink()
    if not committed:
        (run / ("restore" if current.is_symlink() else "stop")).touch()
        print("Trial failed. Discarded the temporary selection.")


def verify_recovery(root, run):
    if (run / "restore").exists():
        health(u.installed(root)["version"])
        print("Previous Core release restored")


if __name__ == "__main__":
    u.require(os.geteuid() != 0, "the updater must never run as root")
    root = Path(os.environ["VENUS_ROOT"])
    u.require(root.resolve(strict=True) == root and (root / "releases").resolve(strict=True)
              == root / "releases", "invalid installation root")
    phases = {"stage": stage, "confirm": confirm, "recover": recover, "verify": verify_recovery}
    phases[sys.argv[1]](root, Path("/run/venus-update"))
