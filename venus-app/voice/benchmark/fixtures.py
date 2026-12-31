"""Build a small in-memory corpus on the Mac. Only synthetic PCM goes to stdout."""
import base64
import json
from pathlib import Path
import subprocess
import sys

if __name__ == "__main__":
    flags = sys.argv[1:] if sys.argv[1:] in (["--handsfree"], ["--gemini"]) else []
    rendered = subprocess.check_output(["swift", Path(__file__).with_name("phrases.swift"), *flags], timeout=120)
    clips = []
    for line in rendered.decode().splitlines():
        text, rate, audio = line.split("\t")
        pcm = subprocess.check_output([
            "ffmpeg", "-v", "error", "-f", "f32le", "-ar", rate, "-ac", "1", "-i", "pipe:0",
            "-ar", "16000", "-ac", "1", "-f", "s16le", "pipe:1",
        ], input=base64.b64decode(audio), timeout=10)
        if not pcm or not any(pcm):
            raise SystemExit("No synthesized audio available.")
        clips.append([text, base64.b64encode(pcm).decode()])
    print(json.dumps(clips))
