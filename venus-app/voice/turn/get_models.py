"""Download the two pinned models once. Refuse anything with a different checksum."""

import hashlib
from pathlib import Path
import urllib.request

MODELS = Path(__file__).resolve().parent / "models"
FILES = {
    "silero_vad.onnx": (
        "https://raw.githubusercontent.com/snakers4/silero-vad/v6.3/src/silero_vad/data/silero_vad.onnx",
        "f6f4407b41e05e277e7f5cfd9b9ae957b1dfe763c6076a934734c0b448e09b31"),
    "smart-turn-v3.2-cpu.onnx": (
        "https://huggingface.co/pipecat-ai/smart-turn-v3/resolve/"
        "f766f81d3cfdf7737ac64aad813d91bbfd56bf93/smart-turn-v3.2-cpu.onnx",
        "2bb026316b14a660486a75b1733cd3fbab8c2fd0314dc9af7be49f8cca967e4f"),
}


def main():
    MODELS.mkdir(exist_ok=True)
    for name, (url, sha) in FILES.items():
        path = MODELS / name
        if not path.exists():
            print(f"Downloading {name}", flush=True)
            with urllib.request.urlopen(url, timeout=60) as response:
                data = response.read()
            if hashlib.sha256(data).hexdigest() != sha:
                raise SystemExit(f"{name}: checksum mismatch. Nothing saved.")
            path.write_bytes(data)
        elif hashlib.sha256(path.read_bytes()).hexdigest() != sha:
            raise SystemExit(f"{name}: checksum mismatch. Delete it and run this again.")
        print(f"{name} OK")


if __name__ == "__main__":
    main()
