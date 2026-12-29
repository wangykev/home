"""Check Voice and a temporary Core. Mac mic modes are opt-in."""

import argparse
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile


def run(args):
    pi, seconds, auto = args.pi, args.transcribe, args.auto
    voice = Path(__file__).resolve().parent
    model = voice.parent / "build/whisper/ggml-base.en.bin"
    if seconds or auto:
        if sys.platform != "darwin" or not shutil.which("ffmpeg"):
            raise SystemExit("Mac transcription needs ffmpeg installed.")
        if not shutil.which("whisper-cli"):
            raise SystemExit("Install whisper.cpp for local transcription.")
        if not model.exists():
            raise SystemExit("Run bash voice/get-whisper.sh first.")
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / "venus-core"
        subprocess.run(["go", "build", "-o", binary, "."], cwd=voice.parent / "core", check=True)
        token = secrets.token_hex(32)
        env = dict(os.environ, VENUS_VOICE_TOKEN=token, VENUS_LISTEN_ADDR="127.0.0.1:0")
        env.pop("VENUS_WHISPER_MODEL", None)
        if seconds or auto:
            env["VENUS_WHISPER_MODEL"] = str(model)
        with subprocess.Popen([binary], cwd=voice.parent / "core", env=env,
                              stdout=subprocess.PIPE, text=True) as core:
            try:
                # Core reports the actual port only after it owns the listener.
                addr = core.stdout.readline().strip()
                if not re.fullmatch(r"127\.0\.0\.1:[0-9]{1,5}", addr):
                    raise SystemExit("Development Core failed to start")
                if pi:
                    # The token goes over SSH stdin, never in argv or the archive.
                    subprocess.run(["bash", "stage-test.sh", *pi, "--check-link"], cwd=voice,
                                   env=dict(os.environ, VENUS_TEST_ADDR=addr),
                                   input=token + "\n", text=True, check=True)
                else:
                    env["VENUS_CORE_WS"] = f"ws://{addr}/ws/voice"
                    client = ["core_link.py", "--check", "--reconnect"]
                    if auto:
                        client = ["transcribe.py", "--auto"]
                        for name, value in (("--silence-ms", args.silence_ms), ("--min-dbfs", args.min_dbfs)):
                            if value is not None:
                                client.extend([name, str(value)])
                    elif seconds:
                        client = ["transcribe.py", "--seconds", str(seconds)]
                    subprocess.run(["uv", "run", "--locked", "python", *client],
                                   cwd=voice, env=env, check=True)
            finally:
                core.terminate()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--pi", nargs=3, metavar=("SSH_ALIAS", "MOUNT", "LABEL"))
    mode.add_argument("--transcribe", type=int, choices=range(1, 16), metavar="SECONDS",
                      help="open the Mac mic for 1–15 seconds and print one local transcript")
    mode.add_argument("--auto", action="store_true", help="press Enter, speak, pause to transcribe with Whisper")
    parser.add_argument("--silence-ms", type=int, help="temporary end-of-speech pause for --auto")
    parser.add_argument("--min-dbfs", type=int, help="temporary speech level floor for --auto")
    args = parser.parse_args()
    if not args.auto and (args.silence_ms is not None or args.min_dbfs is not None):
        parser.error("--silence-ms and --min-dbfs require --auto")
    try:
        run(args)
    except subprocess.CalledProcessError as error:
        raise SystemExit(error.returncode)
    except KeyboardInterrupt:
        raise SystemExit(130)
