"""Score Whisper on synthetic commands without saving any audio."""

import base64
import hashlib
import io
import json
from pathlib import Path
import platform
import re
import resource
import statistics
import subprocess
import sys
import time
import wave

ROOT = Path(__file__).resolve().parents[2]
RATE = 32000  # bytes per second, 16 kHz mono S16_LE


def words(text):
    # Treat numeric and percentage spellings in the prompts consistently.
    text = text.casefold().replace("'", "").replace("%", " percent ")
    text = re.sub(r"\bper cent\b", "percent", text)
    numbers = {"7": "seven", "50": "fifty"}
    return [numbers.get(token, token) for token in re.findall(r"[a-z0-9]+", text)]


def edits(reference, actual):
    """Word substitutions, insertions and deletions."""
    prev = list(range(len(actual) + 1))
    for i, expected in enumerate(reference, 1):
        row = [i]
        for j, got in enumerate(actual, 1):
            row.append(min(prev[j] + 1, row[-1] + 1, prev[j-1] + (got != expected)))
        prev = row
    return prev[-1]


def whisper(pcm):
    wav = io.BytesIO()
    with wave.open(wav, "wb") as out:
        out.setparams((1, 2, RATE // 2, 0, "NONE", ""))
        out.writeframes(pcm)
    cmd = ["whisper-cli", "-m", ROOT / "build/whisper/ggml-base.en.bin", "-l", "en",
           "-np", "-nt", "-of", "/dev/null", "-f", "-"]
    if sys.platform != "darwin":
        cmd.append("-ng")
    return subprocess.check_output(cmd, input=wav.getvalue(), timeout=25,
                                   stderr=subprocess.DEVNULL).decode()


def measure(clips):
    before = resource.getrusage(resource.RUSAGE_CHILDREN)
    delays = []
    exact = errors = count = 0
    for i, (reference, pcm) in enumerate(clips, 1):
        start = time.monotonic()
        text = whisper(pcm)
        delays.append((time.monotonic() - start) * 1000)
        expected = words(reference)
        diff = edits(expected, words(text))
        count += len(expected)
        errors += diff
        exact += diff == 0
        label = "match" if not diff else f"{diff} word edit{'s' if diff > 1 else ''}"
        print(f"  {i:2}   {label:14} {delays[-1]:6.0f} ms", flush=True)

    usage = resource.getrusage(resource.RUSAGE_CHILDREN)
    rss = usage.ru_maxrss / (1024**2 if sys.platform == "darwin" else 1024)
    seconds = sum(len(pcm) for _, pcm in clips) / RATE
    cpu = usage.ru_utime + usage.ru_stime - before.ru_utime - before.ru_stime
    print(f"  Exact {exact}/{len(clips)}  ·  WER {errors/count:.1%} ({errors}/{count})")
    print(f"  Final median {statistics.median(delays):.0f} ms  ·  worst {max(delays):.0f} ms")
    print(f"  CPU {cpu:.2f}s over {sum(delays)/1000:.2f}s wall ({cpu/seconds:.2f} core-s/audio s)  ·  peak RSS {rss:.0f} MiB")


def read_clips():
    data = sys.stdin.buffer.read(8 * 1024 * 1024 + 1)
    if len(data) > 8 * 1024 * 1024:
        raise SystemExit("Unexpected fixture size")
    clips = [(text, base64.b64decode(pcm, validate=True)) for text, pcm in json.loads(data)]
    if not clips or any(not words(text) or not 0 < len(pcm) <= 20 * RATE or len(pcm) % 2 for text, pcm in clips):
        raise SystemExit("Expected labeled mono PCM clips of at most 20 seconds")
    print(f"Whisper base.en  ·  {platform.system()} {platform.machine()}  ·  {len(clips)} clips  ·  "
          f"{sum(len(p) for _, p in clips)/RATE:.1f}s  ·  set {hashlib.sha256(data).hexdigest()[:12]}", flush=True)
    return clips


if __name__ == "__main__":
    measure(read_clips())
