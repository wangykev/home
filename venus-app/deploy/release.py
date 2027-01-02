"""Build a Venus directory and optionally package it for GitHub Releases."""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile

APP = Path(__file__).resolve().parents[1]
VOICE = ("voice/main.py", "voice/pyproject.toml", "voice/uv.lock")
FILES = ("venus-core", *VOICE)
# The working Voice is a separate download. Installed updaters refuse a Core
# archive with files they don't know.
LISTEN = (*VOICE, *(f"voice/{name}" for name in (
    "session.py", "core_link.py", "live.py", "meter.py", "pause.py", "playback.py", "ring.py", "get-turn.sh", "voice_config.py", "wake.py",
    "voice.example.yaml", "benchmark/handsfree.py", "benchmark/score.py", "benchmark/tune.py")))


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def build(directory, version, target):
    """Build only the runtime files. Never copy a developer's virtual environment."""
    directory.mkdir()
    env = dict(os.environ, CGO_ENABLED="0")
    if target == "linux-arm64":
        env.update(GOOS="linux", GOARCH="arm64")
    elif target != "native-test":
        raise ValueError("unknown build target")

    binary = directory.resolve() / "venus-core"
    subprocess.run(
        ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags",
         f"-X main.version={version}", "-o", binary, "."],
        cwd=APP / "core", env=env, check=True,
    )
    if target == "linux-arm64":
        with binary.open("rb") as stream:
            header = stream.read(20)
        if header[:6] != b"\x7fELF\x02\x01" or header[18:20] != b"\xb7\x00":
            raise ValueError("expected a little-endian ARM64 ELF executable")

    (directory / "voice").mkdir()
    for name in VOICE:
        source = APP / name
        if source.resolve() != source:
            raise ValueError(f"refusing symlink: {name}")
        shutil.copyfile(source, directory / name)


def manifest(directory, commit, version, target):
    return {
        "commit": commit,
        "version": version,
        "target": target,
        "voice_protocol": 1,  # Proposed wire version. Voice is still offline.
        "sha256": {name: digest(directory / name) for name in FILES},
    }


def seal(directory, commit, version, target):
    path = directory / "manifest.json"
    data = manifest(directory, commit, version, target)
    path.write_text(json.dumps(data, indent=2) + "\n")
    # Keep this pin separate from the candidate in the local rehearsal.
    return digest(path)


def verify(directory, pin, commit, version, target):
    path = directory / "manifest.json"
    expected = {*FILES, "manifest.json", "voice"}
    entries = list(directory.rglob("*"))
    if (directory.is_symlink() or any(p.is_symlink() for p in entries)
            or {p.relative_to(directory).as_posix() for p in entries} != expected
            or not all((directory / name).is_file() for name in (*FILES, "manifest.json"))):
        raise ValueError("unexpected bundle contents")
    if digest(path) != pin or json.loads(path.read_text()) != manifest(directory, commit, version, target):
        raise ValueError("release verification failed")


def package(directory, version):
    """Keep the archive portable and include only the verified runtime files."""
    archive = directory.parent / f"{version}-linux-arm64.tar.gz"
    with tarfile.open(archive, "x:gz", format=tarfile.USTAR_FORMAT) as tar:
        for name in ("manifest.json", *FILES):
            source = directory / name
            member = tarfile.TarInfo(name)
            member.size = source.stat().st_size
            member.mode = 0o755 if name == "venus-core" else 0o644
            with source.open("rb") as stream:
                tar.addfile(member, stream)
    return archive


def package_voice(directory, version, commit):
    archive = directory / f"{version}-voice.tar.gz"
    sources = {name: APP / name for name in LISTEN}
    sources["voice/update.py"] = APP / "deploy/voice_update.py"
    # Beside the others, because older updaters know only two folders.
    sources |= {f"voice/{name}": APP / "voice/turn" / name for name in ("serve.py", "hear.py", "detect.py", "get_models.py")}
    contents = {"manifest.json": json.dumps({"version": version, "commit": commit}).encode()}
    for name, source in sources.items():
        if source.resolve() != source:
            raise ValueError(f"refusing symlink: {name}")
        contents[name] = source.read_bytes()
    with tarfile.open(archive, "x:gz", format=tarfile.USTAR_FORMAT) as tar:
        for name, data in contents.items():
            member = tarfile.TarInfo(name)
            member.size, member.mode = len(data), 0o644
            tar.addfile(member, io.BytesIO(data))
    return archive


def release_version(value):
    if not re.fullmatch(r"venus-v[0-9]+\.[0-9]+\.[0-9]+", value):
        raise argparse.ArgumentTypeError("expected venus-vMAJOR.MINOR.PATCH")
    return value


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--version", type=release_version, help="also create a tagged archive")
    args = parser.parse_args()
    if subprocess.check_output(["git", "status", "--porcelain", "--", "core", "voice", "deploy"], cwd=APP):
        parser.error("Core, Voice or deploy has local changes. Use a clean revision for a versioned bundle.")
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=APP, text=True).strip()
    dest = args.directory
    version = args.version or commit
    build(dest, version, "linux-arm64")
    pin = seal(dest, commit, version, "linux-arm64")
    verify(dest, pin, commit, version, "linux-arm64")
    print(f"Verified {dest} at {commit}\nManifest SHA-256 {pin}")
    if args.version:
        for archive in (package(dest, version), package_voice(dest.parent, version, commit)):
            print(f"{digest(archive)}  {archive.name}")
