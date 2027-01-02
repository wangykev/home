"""Play one spoken reply through ALSA. Audio stays in RAM. Try --test for a short tone."""

import argparse
from functools import cache
from math import exp, pi, sin
from queue import SimpleQueue
from struct import pack
import subprocess
import sys
from threading import Thread

from main import SAMPLE_RATE

# The ReSpeaker can cancel echo only from sound that it plays itself.
DEFAULT_SPEAKER = "plughw:CARD=Array,DEV=0"
# In microseconds. By itself, aplay waits for half a second of sound. Eve needs some in
# reserve, because she can fall up to 0.06 seconds behind at the start.
RESERVE_MS = 120
PROMPT = ["--buffer-time=500000", "--period-time=20000", f"--start-delay={RESERVE_MS}000"]
LOUD = 600  # A word, not breath.


class Heard:
    """Work out when the speaker makes each sound, because aplay doesn't say.

    Follows aplay's rule: it starts once the reserve is full, and after running dry
    it waits for a full reserve again. Leaves out the speaker's own few milliseconds.
    """

    def __init__(self):
        self.started = self.word = None  # Seconds, on the caller's clock.
        self.gaps = []
        self.playing = False
        self.until = 0  # When it runs dry.
        self.waiting = 0  # Seconds of sound held back.
        self.early = None  # Where the first word is in the held sound.

    def feed(self, pcm, now):
        if self.playing and now > self.until:
            self.playing = False
        before = self.until if self.playing else self.waiting
        if self.word is None and self.early is None:
            loud = next((i for i, s in enumerate(memoryview(pcm).cast("h")) if abs(s) > LOUD), None)
            if loud is not None:
                self.early = before + loud / SAMPLE_RATE
                if self.playing:
                    self.word = self.early
        length = len(pcm) / 2 / SAMPLE_RATE
        if self.playing:
            self.until += length
            return
        self.waiting += length
        if self.waiting >= RESERVE_MS / 1000:
            self.start(now)

    def start(self, now):
        if self.started is None:
            self.started = now
        else:
            self.gaps.append(now - self.until)
        if self.word is None and self.early is not None:
            self.word = now + self.early
        self.until = now + self.waiting
        self.waiting = 0
        self.playing = True

    def finish(self, now):
        """No more sound is coming, so aplay plays whatever it holds."""
        if self.waiting:
            self.start(now)


class Playback:
    """Never blocks the caller, which keeps draining the microphone."""

    def __init__(self, device):
        self.queue = SimpleQueue()
        self.failed = False
        # Raises FileNotFoundError without alsa-utils.
        self.child = subprocess.Popen(
            ["aplay", "-q", "-D", device, "-t", "raw", "-f", "S16_LE", "-r", str(SAMPLE_RATE), "-c", "1", *PROMPT],
            stdin=subprocess.PIPE)
        self.thread = Thread(target=self._write, name="venus-speaker", daemon=True)
        self.thread.start()

    def _write(self):
        try:
            while (pcm := self.queue.get()) is not None:
                self.child.stdin.write(pcm)
            self.child.stdin.close()  # aplay exits after the last sample.
        except OSError:
            self.failed = True
        if self.child.wait() != 0:
            self.failed = True

    def feed(self, pcm):
        self.queue.put(pcm)

    def finish(self):
        self.queue.put(None)

    def done(self):
        return not self.thread.is_alive()

    def stop(self):
        self.child.terminate()
        self.queue.put(None)
        self.thread.join(timeout=1)


@cache
def chime():
    """Three rising notes, like the page's timer sound."""
    samples = [0.0] * int(0.96 * SAMPLE_RATE)
    for i, hz in enumerate((880, 1175, 1568)):
        start = int(0.18 * i * SAMPLE_RATE)
        for n in range(int(0.55 * SAMPLE_RATE)):
            t = n / SAMPLE_RATE
            # A 20 ms rise avoids a click.
            samples[start + n] += 8000 * min(t / 0.02, 1) * exp(-9 * t) * sin(2 * pi * hz * t)
    return pack(f"<{len(samples)}h", *map(int, samples))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--test", action="store_true", help="a one-second tone")
    action.add_argument("--chime", action="store_true", help="the sound of a finished timer")
    parser.add_argument("--speaker", default=DEFAULT_SPEAKER)
    args = parser.parse_args()
    try:
        sound = Playback(args.speaker)
    except FileNotFoundError:
        parser.error("aplay is missing. Install alsa-utils on the Pi.")
    sound.feed(chime() if args.chime else b"".join(pack("<h", int(3000 * sin(2 * pi * 440 * n / SAMPLE_RATE))) for n in range(SAMPLE_RATE)))
    sound.finish()
    sound.thread.join(timeout=5)
    if sound.failed or not sound.done():
        sound.stop()
        print(f"Could not play on {args.speaker}. List outputs with: aplay -L", file=sys.stderr)
        return 1
    print(f"Played {'the timer chime' if args.chime else 'a one-second tone'} on {args.speaker}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
