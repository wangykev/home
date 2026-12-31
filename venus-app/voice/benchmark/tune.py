"""Isolated Pi trials with one resident Whisper process. No service or network."""

import argparse
from contextlib import closing, contextmanager
from dataclasses import dataclass
from pathlib import Path
import signal
from statistics import median
import subprocess
from time import monotonic

from .score import RATE, edits, read_clips, words

# Audio context in 20 ms steps, then number of beam candidates.
MODES = {"reference": (0, 5), "greedy": (0, 1), "medium": (512, 1), "short": (256, 1)}


def recognize(worker, pcm, mode, threads, *, alarm=True):
    if not 0 < len(pcm) <= 20 * RATE or len(pcm) % 2:
        raise ValueError("Expected a complete mono PCM turn of up to 20 seconds")
    window, beam = MODES[mode]
    # Leave a second of padding. Never squeeze a long turn into a short window.
    if window and len(pcm) + RATE > window * RATE // 50:
        window = 0
    header = f"{len(pcm)//2} {threads} {window} {beam}\n".encode()
    if alarm:
        signal.alarm(45)
    start = monotonic()
    try:
        worker.stdin.write(header + pcm)
        worker.stdin.flush()
        reply = worker.stdout.readline(8192)
    finally:
        if alarm:
            signal.alarm(0)
    elapsed = (monotonic() - start) * 1000
    if not reply.endswith(b"\n"):
        raise RuntimeError("Whisper stopped or returned an incomplete result")
    cpu, rss, text = reply.decode().split("\t", 2)
    return text.strip(), elapsed, float(cpu), int(rss) / 1024


@dataclass
class Trial:
    mode: str
    threads: int
    errors: int
    delay: float


def trial(worker, clips, mode, threads):
    print(f"{mode:10} {threads}t  ", end="", flush=True)
    delays = []
    cpu = errors = exact = count = 0
    for reference, pcm in clips:
        text, delay, used, rss = recognize(worker, pcm, mode, threads)
        delays.append(delay)
        cpu += used
        expected = words(reference)
        diff = edits(expected, words(text))
        errors += diff
        count += len(expected)
        exact += diff == 0
        print("." if not diff else "x", end="", flush=True)
    print(f"  {exact}/{len(clips)}  {errors/count:5.1%}  {median(delays):5.0f} ms  "
          f"{max(delays):5.0f} ms  {cpu/sum(delays):4.2f} cores  {rss:4.0f} MiB", flush=True)
    return Trial(mode, threads, errors, median(delays))


def best(results):
    # Every candidate sees the same words, so fewer edits means lower WER.
    return min(results, key=lambda r: (r.errors, r.delay))


def padded_clips(clips):
    """Simulate the fixed four-second mic turn without cutting off longer clips."""
    for reference, pcm in clips:
        if len(pcm) <= 4 * RATE - RATE // 2:
            yield reference, (bytes(RATE // 2) + pcm).ljust(4 * RATE, b"\0")


def sweep(worker, clips):
    _, first, _, _ = recognize(worker, clips[0][1], "reference", 4)
    print(f"First decode {first:.0f} ms (excluded)  ·  x means word errors", flush=True)
    padded = list(padded_clips(clips))
    print(f"Scoring {len(clips)} originals followed by {len(padded)} padded turns")
    clips = clips + padded
    print("Mode        CPU  Clips         Exact  WER    Median    Worst     CPU used    Peak")
    results = [trial(worker, clips, mode, 4) for mode in MODES]
    candidate = best(results).mode
    for threads in (3, 2, 1):
        results.append(trial(worker, clips, candidate, threads))
    winner = best(results)
    print(f"Lowest WER, then fastest median  ·  {winner.mode} {winner.threads}t  ·  "
          f"{results[0].delay / winner.delay:.2f}x vs warm reference")
    print(f"Optional mic test from {Path.cwd()}\n"
          f"python3 -B -m voice.benchmark.tune --mic --mode {winner.mode} --threads {winner.threads}")


def microphone(args, worker):
    from voice.main import CaptureBuffer, capture

    def gap():
        raise RuntimeError("Capture interrupted. Discarding this turn.")

    print(f"ReSpeaker {args.channel}  ·  {args.seconds}s per turn  ·  RAM only  ·  text in this terminal")
    while True:
        choice = input("Mic off  ·  Enter to speak  ·  q to quit  › ").strip().lower()
        if choice == "q":
            return
        if choice:
            continue
        print("● Speak now  ·  Ctrl+C to cancel", flush=True)
        try:
            with closing(capture(CaptureBuffer(args.channel), args.device, args.seconds, on_gap=gap)) as frames:
                pcm = b"".join(frames)
        finally:
            print("Mic off", flush=True)
        if len(pcm) != args.seconds * RATE:
            raise RuntimeError("Incomplete capture")
        text, delay, _, _ = recognize(worker, pcm, args.mode, args.threads)
        del pcm
        print(f"{delay:.0f} ms  ·  {text or '[no text]'}")


def timeout(*_):
    raise TimeoutError("Whisper timed out")


@contextmanager
def resident():
    """Load once for a foreground session and stop the worker on every exit."""
    signal.signal(signal.SIGALRM, timeout)
    with subprocess.Popen(["./warm", "../build/whisper/ggml-base.en.bin"],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as worker:
        try:
            signal.alarm(45)
            ready = worker.stdout.readline(128)
            signal.alarm(0)
            if not ready:
                raise RuntimeError("Cannot load Whisper. Check the benchmark build and model.")
            print(f"Model loaded once in {float(ready):.0f} ms  ·  mic off", flush=True)
            yield worker
        finally:
            signal.alarm(0)
            worker.terminate()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mic", action="store_true")
    parser.add_argument("--seconds", type=int, choices=range(1, 11), default=4)
    parser.add_argument("--channel", choices=("left", "right"), default="right")
    parser.add_argument("--device", default="hw:CARD=Array,DEV=0")
    parser.add_argument("--threads", type=int, choices=range(1, 5), default=4)
    parser.add_argument("--mode", choices=MODES, default="reference")
    args = parser.parse_args()
    clips = None if args.mic else read_clips()
    with resident() as worker:
        if args.mic:
            microphone(args, worker)
        else:
            sweep(worker, clips)


if __name__ == "__main__":
    try:
        main()
    except (KeyboardInterrupt, EOFError):
        print("\nStopped")
    except (RuntimeError, OSError, ValueError) as exc:
        raise SystemExit(str(exc))
