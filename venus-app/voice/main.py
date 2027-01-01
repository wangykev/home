"""Venus Voice. Microphone capture is opt-in and runs only in the foreground."""

import argparse
from collections import deque
from collections.abc import Callable, Iterator
from contextlib import closing
from math import inf
import os
from select import select
from struct import Struct
import subprocess
import sys
import time

SAMPLE_RATE = 16_000
WINDOW_MS = 10
FRAMES_PER_SECOND = 1000 // WINDOW_MS
SAMPLES = SAMPLE_RATE // FRAMES_PER_SECOND
WINDOW = Struct(f"<{SAMPLES}h")
STEREO = Struct(f"<{2 * SAMPLES}h")
HISTORY_FRAMES = 3 * FRAMES_PER_SECOND
PERIOD_MS = 20  # By itself, arecord hands over 125 ms at a time, and Voice only acts when sound arrives.
DEFAULT_DEVICE = "hw:CARD=Array,DEV=0"


class CaptureBuffer:
    """One producer. Consume feed() fully before taking a history snapshot."""

    def __init__(self, channel: str = "left"):
        self._index = ("left", "right").index(channel)
        self._partial = bytearray()
        self._history: deque[bytes] = deque(maxlen=HISTORY_FRAMES)

    def reset(self) -> None:
        # Never stitch samples across a device restart or a capture gap.
        self._partial.clear()
        self._history.clear()

    def snapshot(self) -> bytes:
        """Return complete mono frames, oldest first, without silence padding."""
        return b"".join(self._history)

    def __len__(self) -> int:
        return len(self._history)

    def feed(self, chunk: bytes) -> Iterator[bytes]:
        """Accept any read boundary, including splits inside a 16-bit sample."""
        data = memoryview(chunk)
        while data:
            needed = STEREO.size - len(self._partial)
            self._partial.extend(data[:needed])
            data = data[needed:]
            if len(self._partial) == STEREO.size:
                samples = STEREO.unpack(self._partial)
                self._partial.clear()
                mono = WINDOW.pack(*samples[self._index::2])
                self._history.append(mono)
                yield mono


def read_pcm(device: str, samples: int, deadline: float) -> Iterator[bytes]:
    """Read one ALSA stream. Raw PCM goes only to a bounded OS pipe."""
    bytes_left = samples * 4  # Two 16-bit channels per sample time.
    command = [
        "arecord", "-q", "--fatal-errors", "-D", device, "-t", "raw",
        "-f", "S16_LE", "-r", str(SAMPLE_RATE), "-c", "2",
        f"--period-time={PERIOD_MS}000", "--buffer-time=500000",
    ]
    if samples != inf:
        command += ["-s", str(samples)]
    with subprocess.Popen(command, stdout=subprocess.PIPE, bufsize=0) as child:
        try:
            fd = child.stdout.fileno()
            while bytes_left:
                timeout = min(2.0, deadline - time.monotonic())
                if timeout <= 0 or not select([fd], [], [], timeout)[0]:
                    raise TimeoutError("ALSA capture stalled or timed out")
                chunk = os.read(fd, min(4096, bytes_left))
                if not chunk:
                    return
                bytes_left -= len(chunk)
                yield chunk
        finally:
            # On a complete read, let arecord exit normally at its sample limit.
            if not bytes_left:
                try:
                    child.wait(timeout=0.25)
                except subprocess.TimeoutExpired:
                    pass
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=1)
                except subprocess.TimeoutExpired:
                    child.kill()


def capture(buffer: CaptureBuffer, device: str, seconds: int, *,
            on_gap: Callable[[], None] | None = None) -> Iterator[bytes]:
    """Yield frames for this long, or until closed if seconds is inf.

    Reopen a lost device at most twice. Without an end, audio resets that count.
    """
    remaining = seconds * FRAMES_PER_SECOND
    deadline = time.monotonic() + seconds + 3
    attempt = 0
    while True:
        buffer.reset()
        try:
            with closing(read_pcm(device, remaining * SAMPLES, deadline)) as stream:
                for chunk in stream:
                    for frame in buffer.feed(chunk):
                        remaining -= 1
                        if remaining == inf:
                            attempt = 0
                        yield frame
                        if not remaining:
                            return
        except FileNotFoundError:
            raise RuntimeError("arecord is missing. Install alsa-utils on the Pi.") from None
        except TimeoutError:
            buffer.reset()
            raise
        buffer.reset()
        if attempt == 2 or time.monotonic() >= deadline:
            raise RuntimeError("ALSA stream ended early. Check the device and permissions.")
        if on_gap is not None:
            on_gap()
        print("Capture interrupted. History cleared. Reopening ALSA...", file=sys.stderr)
        attempt += 1
        time.sleep(0.25 * attempt)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--capture", type=int, metavar="SECONDS", help="capture for 1–60 seconds")
    parser.add_argument("--device", default=DEFAULT_DEVICE, help="ALSA capture PCM")
    parser.add_argument("--channel", choices=("left", "right"), default="left")
    args = parser.parse_args()
    if args.capture is None:
        print(f"Venus Voice offline | {WINDOW_MS} ms = {WINDOW.size} bytes | mic disabled")
        return 0
    if not 1 <= args.capture <= 60:
        parser.error("--capture requires 1–60 seconds")

    buffer = CaptureBuffer(args.channel)
    peak = 0
    print(f"Starting mic | {args.device} | {args.channel} | {args.capture} s | Ctrl+C to stop",
          flush=True)
    try:
        with closing(capture(buffer, args.device, args.capture)) as frames:
            for count, frame in enumerate(frames, 1):
                peak = max(peak, max(map(abs, WINDOW.unpack(frame))))
                if count % FRAMES_PER_SECOND == 0:
                    print(f"frames={count} history={len(buffer)}/{HISTORY_FRAMES} "
                          f"peak={peak} / 32768", flush=True)
                    peak = 0
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError) as error:
        print(f"Capture failed: {error}", file=sys.stderr)
        return 1
    finally:
        buffer.reset()
        print("Mic off | history cleared")
    return 0


if __name__ == "__main__":
    sys.exit(main())
