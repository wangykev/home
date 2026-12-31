"""Install or update Voice on the Pi from a Venus release. Run as your own user.

Voice runs from ~/venus-voice/current. The Whisper build, the wake model and your
settings stay in ~/venus-voice/shared, so an update never touches them.
"""

import argparse
import hashlib
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

# The administrator's installed updater. Never code from a downloaded archive.
LIB = Path("/usr/local/lib/venus")
sys.path.insert(0, str(LIB))
import updater as u

MEMBER = re.compile(r"(voice/(benchmark/)?\w[\w.-]*|manifest\.json)", re.ASCII)
UNIT = "venus-listen.service"
SERVICE = """[Unit]
Description=Venus Voice, always listening
StartLimitIntervalSec=0

[Service]
WorkingDirectory={root}/current
EnvironmentFile=%h/.venus/voice.env
Environment=PYTHONUNBUFFERED=1
ExecStart={root}/current/voice/.venv/bin/python -B voice/session.py --venus --always --ring
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
"""


def core_version():
    """Voice and Core speak the same protocol only when they come from one release."""
    settings = dict(line.split("=", 1) for line in Path("/etc/venus/venus.env").read_text().splitlines() if "=" in line)
    host, port = settings["VENUS_LISTEN_ADDR"].rsplit(":", 1)
    client = HTTPConnection(host, int(port), timeout=5)
    try:
        client.request("GET", "/health")
        return json.loads(client.getresponse().read(4096))["version"]
    finally:
        client.close()


def download(tag, tmp):
    u.version(tag)
    release = json.loads(u.fetch(f"{u.API}/releases/tags/{tag}"))
    commit = release["target_commitish"]
    u.require(re.fullmatch("[a-f0-9]{40}", commit), "expected a full source commit")
    name = f"{tag}-voice.tar.gz"
    u.require(name in [a["name"] for a in release["assets"]], f"{tag} has no Voice download. Update Core first.")
    data = u.fetch(f"https://github.com/{u.REPO}/releases/download/{tag}/{name}")
    archive = tmp / name
    archive.write_bytes(data)
    digest = hashlib.sha256(data).hexdigest()
    records = json.loads(u.fetch(f"{u.API}/attestations/sha256:{digest}"))["attestations"]
    u.require(records, "no provenance for Voice")
    bundle = tmp / "provenance.jsonl"
    bundle.write_text("".join(json.dumps(r["bundle"]) + "\n" for r in records))
    subprocess.run([
        "gh", "attestation", "verify", archive, "--bundle", bundle, "--repo", u.REPO,
        "--signer-workflow", f"{u.REPO}/.github/workflows/venus.yml",
        "--source-ref", "refs/heads/main", "--source-digest", commit, "--deny-self-hosted-runners",
    ], check=True, timeout=90, env={"HOME": str(tmp), "PATH": os.environ["PATH"], "GH_NO_UPDATE_NOTIFIER": "1"})
    return archive


def unpack(archive, directory, tag):
    (directory / "voice/benchmark").mkdir(parents=True)
    with tarfile.open(archive, "r|gz") as tar:
        for member in tar:
            u.require(member.isfile() and MEMBER.fullmatch(member.name) and member.size <= 2 * u.MIB,
                      "unexpected archive entry")
            with (directory / member.name).open("xb") as output:
                output.write(tar.extractfile(member).read())
    u.require(json.loads((directory / "manifest.json").read_text())["version"] == tag, "wrong Voice version")


def adopt(source, shared):
    """Copy the parts a release can't carry from a folder where Voice already works."""
    parts = {"warm": source / "warm", "build/whisper": source.parent / "build/whisper", "models": source / "voice/models"}
    for path in parts.values():
        u.require(path.exists(), f"missing {path}")
    u.require(not shared.exists(), f"{shared} already exists")
    shared.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=shared.parent) as tmp:
        work = Path(tmp) / "shared"
        for name, path in parts.items():
            dest = work / name
            dest.parent.mkdir(parents=True, exist_ok=True)
            (shutil.copytree if path.is_dir() else shutil.copy2)(path, dest)
        settings = source / "voice/voice.local.yaml"
        if settings.exists():
            shutil.copy2(settings, work)
        work.rename(shared)


def prepare(directory, shared):
    (directory / "warm").symlink_to(shared / "warm")
    (directory / "voice/models").symlink_to(shared / "models")
    if (shared / "voice.local.yaml").exists():
        (directory / "voice/voice.local.yaml").symlink_to(shared / "voice.local.yaml")
    build = directory.parent / "build"  # Voice looks for Whisper's model beside its folder.
    if not build.is_symlink():
        build.symlink_to(shared / "build")
    subprocess.run(["uv", "sync", "--locked", "--no-default-groups", "--group", "meter", "--no-install-project",
                    "--no-python-downloads", "--no-config"], cwd=directory / "voice", check=True, timeout=300)
    # Loads the settings and the wake model. Never opens the microphone.
    subprocess.run([directory / "voice/.venv/bin/python", "-B", "voice/session.py", "--check-config"],
                   cwd=directory, check=True, timeout=60)


def systemctl(*args):
    return subprocess.run(["systemctl", "--user", *args], check=True, capture_output=True, text=True, timeout=30).stdout.strip()


def restart(wait=20):
    """Whisper takes seconds to load, so a broken start shows up as a restart."""
    systemctl("daemon-reload")
    systemctl("enable", UNIT)
    systemctl("reset-failed", UNIT)
    systemctl("restart", UNIT)
    pid = systemctl("show", UNIT, "-p", "MainPID", "--value")
    time.sleep(wait)
    if pid == "0" or systemctl("show", UNIT, "-p", "MainPID", "--value") != pid:
        raise RuntimeError(f"Voice did not stay up. See: journalctl --user -u {UNIT}")


def install(root, tag, source=None):
    shared, current = root / "shared", root / "current"
    if source:
        adopt(source, shared)
    u.require(shared.is_dir(), "First time? Add --from with the folder where Voice already works.")
    u.require((Path.home() / ".venus/voice.env").is_file(), "missing ~/.venus/voice.env")
    previous = current.readlink() if current.is_symlink() else None
    if previous and json.loads((previous / "manifest.json").read_text())["version"] == tag:
        print("Already current:", tag)
        return
    (root / "releases").mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        archive = download(tag, Path(tmp))
        candidate = Path(tempfile.mkdtemp(dir=root / "releases", prefix=tag + "-"))
        unpack(archive, candidate, tag)
    prepare(candidate, shared)

    unit = Path.home() / ".config/systemd/user" / UNIT
    before = unit.read_text() if unit.exists() else None
    unit.parent.mkdir(parents=True, exist_ok=True)
    unit.write_text(SERVICE.format(root=root))
    u.switch(current, candidate)
    try:
        restart()
    except BaseException:
        if previous:
            u.switch(current, previous)
        else:
            current.unlink()
        if before is None:
            systemctl("disable", "--now", UNIT)
            unit.unlink()
        else:
            unit.write_text(before)
            restart()
            print("The previous Voice is running again.")
        raise
    print("Voice is running", tag)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--from", dest="source", type=Path, help="first time only: the folder where Voice already works")
    parser.add_argument("--version", help="a release tag, instead of the one Core is running")
    args = parser.parse_args()
    u.require(os.geteuid() != 0, "run as your own user, without sudo")
    os.umask(0o077)
    os.environ["PATH"] = f"{LIB}:{os.environ['PATH']}"  # For gh and uv.
    install(Path.home() / "venus-voice", args.version or core_version(), args.source and args.source.resolve(strict=True))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.SubprocessError, tarfile.TarError) as error:
        sys.exit(f"Voice update failed: {error}")
