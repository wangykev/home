"""One-shot Venus updater for a private Pi test directory. No service management."""

import argparse
import fcntl
import hashlib
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import platform
import re
import socket
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.request import urlopen

REPO = "wangykev/home"
API = f"https://api.github.com/repos/{REPO}"
TAG = re.compile(r"venus-v(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})", re.ASCII)
FILES = {"venus-core", "voice/main.py", "voice/pyproject.toml", "voice/uv.lock"}
MIB = 1024 * 1024


def require(condition, message):
    if not condition:
        raise ValueError(message)


def version(tag):
    match = TAG.fullmatch(tag)
    require(match, "invalid Venus tag")
    return tuple(map(int, match.groups()))


def fetch(url, limit=4 * MIB):
    with urlopen(url, timeout=30) as response:
        require(response.url.startswith("https://"), "insecure redirect")
        data = response.read(limit + 1)
    require(len(data) <= limit, "download too large")
    return data


def latest():
    # The repository's global Latest pointer can belong to another project.
    candidates = []
    for page in range(1, 11):
        releases = json.loads(fetch(f"{API}/releases?per_page=100&page={page}", 16 * MIB))
        candidates.extend(r for r in releases if not r["draft"] and not r["prerelease"]
                          and TAG.fullmatch(r["tag_name"]))
        if len(releases) < 100:
            break
    else:
        raise ValueError("release list truncated")
    require(candidates, "no stable Venus release")
    return max(candidates, key=lambda r: version(r["tag_name"]))


def verify_download(release, tmp):
    tag, commit = release["tag_name"], release["target_commitish"]
    version(tag)
    require(re.fullmatch("[a-f0-9]{40}", commit), "expected a full source commit")
    base = f"https://github.com/{REPO}/releases/download/{tag}"
    name = f"{tag}-linux-arm64.tar.gz"
    archive = tmp / name
    data = fetch(f"{base}/{name}", 32 * MIB)
    digest = hashlib.sha256(data).hexdigest()
    require(fetch(f"{base}/SHA256SUMS", 1024).strip() == f"{digest}  {name}".encode(),
            "SHA256SUMS mismatch")
    archive.write_bytes(data)

    # A checksum cannot authenticate its own publisher. Verify GitHub's signed
    # provenance separately, without a personal token on the Pi.
    records = json.loads(fetch(f"{API}/attestations/sha256:{digest}"))["attestations"]
    require(records, "no provenance for archive")
    bundle = tmp / "provenance.jsonl"
    bundle.write_text("".join(json.dumps(r["bundle"]) + "\n" for r in records))
    subprocess.run([
        "gh", "attestation", "verify", archive, "--bundle", bundle, "--repo", REPO,
        "--signer-workflow", f"{REPO}/.github/workflows/venus.yml",
        "--source-ref", "refs/heads/main", "--source-digest", commit,
        "--deny-self-hosted-runners",
    ], check=True, timeout=90, env={"HOME": str(tmp), "PATH": os.environ["PATH"],
                                    "GH_NO_UPDATE_NOTIFIER": "1"})
    return archive


def validate(directory, tag, commit):
    manifest = json.loads((directory / "manifest.json").read_bytes())
    require(manifest["version"] == tag and manifest["commit"] == commit
            and manifest["target"] == "linux-arm64" and manifest["voice_protocol"] == 1,
            "unexpected release metadata")
    require(set(manifest["sha256"]) == FILES, "wrong manifest file set")
    for name in FILES:
        path = directory / name
        require(path.resolve() == path and path.is_file(), "invalid runtime file")
        with path.open("rb") as stream:
            require(hashlib.file_digest(stream, "sha256").hexdigest() == manifest["sha256"][name],
                    f"hash mismatch for {name}")
    with (directory / "venus-core").open("rb") as binary:
        header = binary.read(20)
    require(header[:6] == b"\x7fELF\x02\x01" and header[18:20] == b"\xb7\x00",
            "expected Linux ARM64 Core")


def unpack(archive, directory, release):
    # Only create ordinary files by known name. Ignore archive paths, modes,
    # ownership and timestamps as filesystem instructions.
    remaining = FILES | {"manifest.json"}
    (directory / "voice").mkdir()
    with tarfile.open(archive, "r|gz") as tar:
        for member in tar:
            require(member.name in remaining and member.isfile() and not member.issparse(),
                    "unexpected archive entry")
            remaining.remove(member.name)
            limit = 64 * MIB if member.name == "venus-core" else 2 * MIB
            require(0 <= member.size <= limit, "archive member too large")
            path = directory / member.name
            with path.open("xb") as output:
                output.write(tar.extractfile(member).read())
            path.chmod(0o700 if member.name == "venus-core" else 0o600)
    require(not remaining, "incomplete release")
    validate(directory, release["tag_name"], release["target_commitish"])


def check_release():
    release = latest()
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp).resolve()
        archive = verify_download(release, work)
        unpack(archive, work, release)
    print("Verified", release["tag_name"], release["target_commitish"])


def prepare_voice(directory):
    # Install at the final path. Never copy a Mac venv or run a capture loop.
    voice = directory / "voice"
    subprocess.run([
        "uv", "sync", "--locked", "--no-dev", "--no-install-project", "--offline",
        "--no-config", "--no-python-downloads", "--no-cache",
    ], cwd=voice, env={"PATH": os.environ["PATH"], "HOME": os.environ["HOME"],
                        "UV_PROJECT_ENVIRONMENT": str(voice / ".venv")},
        check=True, timeout=60)


class VersionMismatch(RuntimeError):
    pass


def probe(directory, expected):
    # Voice has no service handshake yet. Check the installed interpreter and
    # syntax without importing the entry point or opening any audio device.
    subprocess.run([directory / "voice/.venv/bin/python", "-I", "-B", "-c",
                    "compile(open('main.py', 'rb').read(), 'main.py', 'exec')"],
                   cwd=directory / "voice", check=True, timeout=5)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    env = {"VENUS_LISTEN_ADDR": f"127.0.0.1:{port}"}
    with subprocess.Popen([directory / "venus-core"], cwd=directory, env=env) as core:
        try:
            deadline = time.monotonic() + 8
            while core.poll() is None and time.monotonic() < deadline:
                client = HTTPConnection("127.0.0.1", port, timeout=2)
                try:
                    client.request("GET", "/health")
                    response = client.getresponse()
                    health = json.loads(response.read(4096))
                except ConnectionRefusedError:
                    time.sleep(0.05)
                    continue
                finally:
                    client.close()
                require(core.poll() is None and response.status == 200
                        and health.get("status") == "ok", "Core unhealthy")
                if health.get("version") != expected:
                    raise VersionMismatch("unexpected Core health version")
                return
            raise RuntimeError("Core failed to start")
        finally:
            core.terminate()
            try:
                core.wait(timeout=3)
            except subprocess.TimeoutExpired:
                core.kill()


def switch(current, destination):
    # Create the link on the same filesystem for an atomic rename.
    with tempfile.TemporaryDirectory(dir=current.parent) as tmp:
        pending = Path(tmp) / "link"
        pending.symlink_to(destination)
        pending.replace(current)


def activate(current, candidate, expected):
    previous = current.readlink() if current.is_symlink() else None
    require(previous or not current.exists(), "current must be a symlink")
    switch(current, candidate)
    try:
        probe(current, expected)
    except BaseException:
        if previous is None:
            current.unlink()
        else:
            switch(current, previous)
            restored = json.loads((previous / "manifest.json").read_text())["version"]
            probe(current, restored)
            print("Restored and verified", restored)
        raise


def installed(root):
    current = root / "current"
    if not current.is_symlink():
        require(not current.exists(), "refusing to replace current")
        return None
    path = current.readlink()
    require(path.parent == root / "releases" and path == path.resolve(strict=True),
            "current points outside the test releases")
    manifest = json.loads((path / "manifest.json").read_bytes())
    version(manifest["version"])
    validate(path, manifest["version"], manifest["commit"])
    return manifest


def update(root, drill):
    current = root / "current"
    old = installed(root)
    release = latest()
    tag, commit = release["tag_name"], release["target_commitish"]
    if old:
        require(version(tag) >= version(old["version"]), "refusing downgrade")
        if old["version"] == tag:
            require(commit == old["commit"], "refusing changed commit for installed tag")
            if not drill:
                probe(current, tag)
                print("Already current and healthy:", tag)
                return
    if drill:
        require(old and tag == old["version"], "apply the current release before the drill")
        original = current.readlink()
        probe(current, tag)

    with tempfile.TemporaryDirectory(dir=root) as tmp:
        archive = verify_download(release, Path(tmp))
        candidate = Path(tempfile.mkdtemp(dir=root / "releases", prefix=commit + "-"))
        unpack(archive, candidate, release)
    prepare_voice(candidate)
    if drill:
        # Force a real health mismatch on a separate verified copy. Never
        # weaken the signature checks or alter the original release.
        try:
            activate(current, candidate, "deliberate-version-mismatch")
        except VersionMismatch:
            require(current.readlink() == original, "rollback did not restore original")
            probe(current, tag)
            print("Rollback drill passed:", tag)
            return
        raise RuntimeError("expected the rollback drill to fail its health check")
    activate(current, candidate, tag)
    print("Activated and verified", tag, "in", root)


def isolated_update(root, drill):
    require(os.geteuid() != 0, "run as an unprivileged user")
    require(sys.platform == "linux" and platform.machine() == "aarch64",
            "activation requires Linux ARM64")
    require(root.is_absolute() and root == root.resolve(strict=True)
            and re.fullmatch(r"update\.[a-zA-Z0-9]{8}", root.name),
            "use the absolute path of a fresh update.XXXXXXXX test directory")
    stat = root.stat()
    require(stat.st_uid == os.getuid() and stat.st_mode & 0o077 == 0,
            "test directory must be private and owned by this user")
    label = subprocess.check_output(["findmnt", "-nro", "LABEL", "-T", root],
                                    text=True, timeout=5).strip()
    require(label and label == os.environ.get("VENUS_STORAGE_LABEL"),
            "unexpected storage volume (check VENUS_STORAGE_LABEL)")
    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        marker = root / ".venus-update-test"
        if not any(root.iterdir()):
            (root / "releases").mkdir()
            marker.touch(exist_ok=False)
        require(marker.is_file() and not marker.is_symlink()
                and (root / "releases").is_dir() and not (root / "releases").is_symlink(),
                "refusing to use an unrelated directory")
        update(root, drill)
    finally:
        os.close(fd)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("check", help="download and verify only")
    for name in ("apply", "test-rollback"):
        commands.add_parser(name).add_argument("root", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    if args.command == "check":
        check_release()
    else:
        isolated_update(args.root, args.command == "test-rollback")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.SubprocessError,
            tarfile.TarError) as error:
        sys.exit(f"Venus update failed: {error}")
